package web

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/datey/datey/ent"
	"github.com/datey/datey/ent/person"
	"github.com/datey/datey/internal/recurring"
	"github.com/datey/datey/internal/repository"
)

const (
	mcpServerName       = "datey-mcp"
	mcpServerVersion    = "1.0.0"
	mcpLatestProtocol   = "2025-11-25"
	mcpMaxRequestBody   = 4 << 20
	mcpDefaultListLimit = 100
	mcpMaxListLimit     = 500
)

// mcpSupportedProtocols lists the MCP protocol revisions this server's
// initialize handshake understands. The newest one is the fallback both for
// header advertisement and for clients that ask for something unknown.
var mcpSupportedProtocols = []string{
	"2024-11-05",
	"2025-03-26",
	"2025-06-18",
	"2025-11-25",
}

// mcpHTTPError is a JSON-RPC error carried on a non-200 HTTP response.
type mcpRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type mcpRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpRPCError    `json:"error,omitempty"`
}

var mcpNullID = json.RawMessage("null")

// MCP serves the read-only personal Model Context Protocol server at POST
// /api/mcp. It authenticates with its own static bearer token (MCP_TOKEN),
// independent of the session cookie and API-token auth used by the web app, and
// is registered on the top-level router so no session/CSRF middleware touches
// it. Data comes from the shared address book; the resolved primary user
// (MCP_USER_ID, or the oldest account) is reported as the acting user.
func (h *Handler) MCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		mcpWriteJSON(w, http.StatusMethodNotAllowed, mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      mcpNullID,
			Error:   &mcpRPCError{Code: -32600, Message: "method not allowed; use POST"},
		})
		return
	}

	if !mcpAuthorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="datey"`)
		mcpWriteJSON(w, http.StatusUnauthorized, mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      mcpNullID,
			Error:   &mcpRPCError{Code: -32001, Message: "unauthorized"},
		})
		return
	}

	w.Header().Set("Cache-Control", "no-store")

	body, err := io.ReadAll(io.LimitReader(r.Body, mcpMaxRequestBody+1))
	if err != nil {
		mcpWriteJSON(w, http.StatusBadRequest, mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      mcpNullID,
			Error:   &mcpRPCError{Code: -32700, Message: "failed to read request body"},
		})
		return
	}
	if len(body) > mcpMaxRequestBody {
		mcpWriteJSON(w, http.StatusRequestEntityTooLarge, mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      mcpNullID,
			Error:   &mcpRPCError{Code: -32600, Message: "request body too large"},
		})
		return
	}

	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "[") {
		mcpWriteJSON(w, http.StatusBadRequest, mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      mcpNullID,
			Error:   &mcpRPCError{Code: -32600, Message: "JSON-RPC batch requests are not supported"},
		})
		return
	}

	var req mcpRPCRequest
	if err := json.Unmarshal(body, &req); err != nil {
		mcpWriteJSON(w, http.StatusBadRequest, mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      mcpNullID,
			Error:   &mcpRPCError{Code: -32700, Message: "parse error"},
		})
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		id := req.ID
		if len(id) == 0 {
			id = mcpNullID
		}
		mcpWriteJSON(w, http.StatusBadRequest, mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      id,
			Error:   &mcpRPCError{Code: -32600, Message: "invalid JSON-RPC request"},
		})
		return
	}

	w.Header().Set("MCP-Protocol-Version", mcpNegotiateProtocol(req))

	// JSON-RPC notifications carry no id and expect no response body.
	if len(req.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	result, rpcErr := h.mcpDispatch(r, req)
	if rpcErr != nil {
		mcpWriteJSON(w, http.StatusOK, mcpRPCResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr})
		return
	}
	mcpWriteJSON(w, http.StatusOK, mcpRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: result})
}

func mcpWriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Warn("mcp: write response", "error", err)
	}
}

// mcpAuthorized enforces the static MCP_TOKEN bearer credential. An unset or
// empty MCP_TOKEN disables the endpoint entirely so a misconfigured deployment
// never exposes the address book without a credential.
func mcpAuthorized(r *http.Request) bool {
	expected := os.Getenv("MCP_TOKEN")
	if expected == "" {
		return false
	}
	authz := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(authz) <= len(prefix) || !strings.EqualFold(authz[:len(prefix)], prefix) {
		return false
	}
	provided := strings.TrimSpace(authz[len(prefix):])
	if provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}

func mcpSupportedProtocol(version string) bool {
	for _, v := range mcpSupportedProtocols {
		if version == v {
			return true
		}
	}
	return false
}

func mcpNegotiateProtocol(req mcpRPCRequest) string {
	if len(req.ID) != 0 && req.Method == "initialize" && len(req.Params) > 0 {
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(req.Params, &params) == nil && mcpSupportedProtocol(params.ProtocolVersion) {
			return params.ProtocolVersion
		}
	}
	return mcpLatestProtocol
}

func (h *Handler) mcpDispatch(r *http.Request, req mcpRPCRequest) (any, *mcpRPCError) {
	switch req.Method {
	case "initialize":
		version := mcpLatestProtocol
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &params) == nil && mcpSupportedProtocol(params.ProtocolVersion) {
			version = params.ProtocolVersion
		}
		instructions := "Read-only access to the Datey shared address book: upcoming events and occurrences, people and their birthdays, gift ideas, groups and recurring rules. Dates are reported as YYYY-MM-DD with a days_until offset relative to today. Use list_upcoming_events for what is coming up, list_events_in_range for a specific window, list_upcoming_birthdays for birthdays, search_people or get_person for people, list_gift_ideas for gift ideas, list_groups for groups and list_recurring_rules for recurring rules."
		if mcpWritesEnabled() {
			instructions += " Write tools are enabled for this server: they create, update and delete address-book records as the resolved user; group management tools require the admin role. Tool results report success or a clear validation/authorization error."
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    mcpServerName,
				"version": mcpServerVersion,
			},
			"instructions": instructions,
		}, nil

	case "ping":
		return map[string]any{}, nil

	case "tools/list":
		return map[string]any{"tools": mcpToolDefinitions()}, nil

	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
			return nil, &mcpRPCError{Code: -32602, Message: "tools/call requires a tool name"}
		}
		if !mcpToolExists(params.Name) {
			if mcpIsWriteTool(params.Name) && !mcpWritesEnabled() {
				return mcpToolErrorResult(fmt.Sprintf("tool %s is disabled: write tools require MCP_WRITES=enabled", params.Name)), nil
			}
			return nil, &mcpRPCError{Code: -32602, Message: fmt.Sprintf("unknown tool: %s", params.Name)}
		}
		result, err := h.mcpCallTool(r, params.Name, params.Arguments)
		if err != nil {
			return mcpToolErrorResult(err.Error()), nil
		}
		return mcpToolResult(result), nil

	default:
		if strings.HasPrefix(req.Method, "notifications/") {
			return map[string]any{}, nil
		}
		return nil, &mcpRPCError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)}
	}
}

func mcpToolErrorResult(message string) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": message}},
		"isError": true,
	}
}

func mcpToolResult(v any) map[string]any {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return mcpToolErrorResult("failed to encode tool result")
	}
	return map[string]any{
		"content":           []map[string]any{{"type": "text", "text": string(b)}},
		"structuredContent": v,
	}
}

func mcpInputSchema(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	s := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func mcpLimitSchema() map[string]any {
	return map[string]any{
		"type":        "integer",
		"minimum":     1,
		"maximum":     mcpMaxListLimit,
		"description": "Maximum number of items to return (default 100, max 500).",
	}
}

func mcpToolDefinitions() []map[string]any {
	defs := mcpReadToolDefinitions()
	if mcpWritesEnabled() {
		defs = append(defs, mcpWriteToolDefinitions()...)
	}
	return defs
}

func mcpReadToolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "list_upcoming_events",
			"description": "List event occurrences (birthdays, anniversaries and any other event) that fall between today and the next N days. Annual recurrence and lunar calendar conversion are applied, and each occurrence carries its date, days_until and owner (person or group).",
			"inputSchema": mcpInputSchema(map[string]any{
				"days": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"maximum":     366,
					"description": "How many days ahead to look (default 30, max 366).",
				},
				"limit": mcpLimitSchema(),
			}),
		},
		{
			"name":        "list_events_in_range",
			"description": "List event occurrences that fall inside an explicit date range [start, end] (inclusive). Use this for 'what happens in March' or a specific week instead of a days offset.",
			"inputSchema": mcpInputSchema(map[string]any{
				"start": map[string]any{"type": "string", "description": "Range start as YYYY-MM-DD (default today)."},
				"end":   map[string]any{"type": "string", "description": "Range end as YYYY-MM-DD, inclusive (default start + 30 days, at most 3660 days after start)."},
				"limit": mcpLimitSchema(),
			}),
		},
		{
			"name":        "get_person",
			"description": "Get one person with their events, groups, tags, open gift-idea count and next birthday. Identify the person by id or by exact name.",
			"inputSchema": mcpInputSchema(map[string]any{
				"id":   map[string]any{"type": "integer", "minimum": 1, "description": "Person ID (alternative to name)."},
				"name": map[string]any{"type": "string", "description": "Exact person name (alternative to id)."},
			}),
		},
		{
			"name":        "search_people",
			"description": "Search the address book for people by partial name (case-insensitive), optionally restricted to members of one group. Returns each person's groups, tags, event count, open gift-idea count and next birthday.",
			"inputSchema": mcpInputSchema(map[string]any{
				"query":    map[string]any{"type": "string", "description": "Case-insensitive text to match in the person's name. Omit to list everyone."},
				"group_id": map[string]any{"type": "integer", "minimum": 1, "description": "Only return members of this group."},
				"limit":    mcpLimitSchema(),
			}),
		},
		{
			"name":        "list_upcoming_birthdays",
			"description": "List upcoming birthdays within the next N days plus the single next birthday overall (however far away). Each birthday includes the occurrence date, days_until and the age the person turns.",
			"inputSchema": mcpInputSchema(map[string]any{
				"days": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"maximum":     730,
					"description": "How many days ahead to look (default 365, max 730).",
				},
				"limit": mcpLimitSchema(),
			}),
		},
		{
			"name":        "list_gift_ideas",
			"description": "List gift ideas, optionally for one person and/or one status (idea, purchased, given, archived). Includes price in cents and the person the idea is for.",
			"inputSchema": mcpInputSchema(map[string]any{
				"person_id": map[string]any{"type": "integer", "minimum": 1, "description": "Only return gift ideas for this person."},
				"status": map[string]any{
					"type":        "string",
					"enum":        []string{"idea", "purchased", "given", "archived", "all"},
					"description": "Filter by status (default all).",
				},
				"limit": mcpLimitSchema(),
			}),
		},
		{
			"name":        "list_groups",
			"description": "List groups with their description, member count and member names.",
			"inputSchema": mcpInputSchema(map[string]any{
				"limit": mcpLimitSchema(),
			}),
		},
		{
			"name":        "list_recurring_rules",
			"description": "List recurring calendar rules (nth weekday, last weekday, fixed date, Easter-based) with their pattern fields and the next occurrence date.",
			"inputSchema": mcpInputSchema(map[string]any{
				"include_disabled": map[string]any{"type": "boolean", "description": "Include disabled rules (default false)."},
				"limit":            mcpLimitSchema(),
			}),
		},
	}
}

func mcpToolExists(name string) bool {
	for _, t := range mcpToolDefinitions() {
		if t["name"] == name {
			return true
		}
	}
	return false
}

func decodeMCPArgs(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("invalid tool arguments: %v", err)
	}
	return nil
}

func clampMCPLimit(limit int) int {
	if limit <= 0 {
		return mcpDefaultListLimit
	}
	if limit > mcpMaxListLimit {
		return mcpMaxListLimit
	}
	return limit
}

func mcpNow() time.Time { return time.Now() }

// mcpTodayStart returns midnight UTC of today, matching how events and annual
// occurrences are stored and compared.
func mcpTodayStart(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

func mcpDay(now, day time.Time) string { return day.UTC().Format("2006-01-02") }

func mcpDaysUntil(today, day time.Time) int {
	return int(day.UTC().Sub(today).Hours() / 24)
}

func mcpTimeString(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// mcpPrimaryUser resolves the user context for MCP calls: MCP_USER_ID when set
// (it must name an existing user), otherwise the oldest account.
func (h *Handler) mcpPrimaryUser(ctx context.Context) (*ent.User, error) {
	if raw := strings.TrimSpace(os.Getenv("MCP_USER_ID")); raw != "" {
		id, err := strconv.Atoi(raw)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("MCP_USER_ID %q is not a valid user id", raw)
		}
		u, err := h.users.GetByID(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("MCP_USER_ID %d: user not found", id)
		}
		return u, nil
	}
	users, err := h.users.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to load users: %v", err)
	}
	if len(users) == 0 {
		return nil, errors.New("no user accounts exist")
	}
	best := users[0]
	for _, u := range users[1:] {
		if u.CreatedAt.Before(best.CreatedAt) || (u.CreatedAt.Equal(best.CreatedAt) && u.ID < best.ID) {
			best = u
		}
	}
	return best, nil
}

func mcpUserSummary(u *ent.User) map[string]any {
	return map[string]any{
		"id":       u.ID,
		"username": u.Username,
		"role":     string(u.Role),
	}
}

// mcpOwner describes who an event belongs to.
func mcpOwnerSummary(e *ent.Event) map[string]any {
	if e.Edges.Person != nil {
		return map[string]any{"type": "person", "id": e.Edges.Person.ID, "name": e.Edges.Person.Name}
	}
	if e.Edges.Group != nil {
		return map[string]any{"type": "group", "id": e.Edges.Group.ID, "name": e.Edges.Group.Name}
	}
	if e.Edges.Contact != nil {
		return map[string]any{"type": "contact", "id": e.Edges.Contact.ID, "name": e.Edges.Contact.Name}
	}
	return nil
}

type mcpOccurrence struct {
	EventID     int            `json:"event_id"`
	Type        string         `json:"type"`
	Date        string         `json:"date"`
	DaysUntil   int            `json:"days_until"`
	Description string         `json:"description,omitempty"`
	Notes       string         `json:"notes,omitempty"`
	Frequency   string         `json:"frequency"`
	Interval    int            `json:"interval"`
	Owner       map[string]any `json:"owner,omitempty"`
}

func mcpOccurrenceSummary(occ repository.EventOccurrence, today time.Time) mcpOccurrence {
	e := occ.Event
	out := mcpOccurrence{
		EventID:     e.ID,
		Type:        e.Type,
		Date:        mcpDay(today, occ.Date),
		DaysUntil:   mcpDaysUntil(today, occ.Date),
		Description: e.Description,
		Notes:       e.Notes,
		Frequency:   e.Frequency,
		Interval:    e.Interval,
		Owner:       mcpOwnerSummary(e),
	}
	return out
}

func mcpPersonBirthday(p *ent.Person, today time.Time) map[string]any {
	for _, e := range p.Edges.Events {
		if e.Type != "birthday" {
			continue
		}
		occs := recurring.OccurrencesInForEvent(e, today, today.AddDate(0, 0, 366))
		if len(occs) == 0 {
			continue
		}
		occ := occs[0]
		out := map[string]any{
			"event_id":   e.ID,
			"date":       mcpDay(today, occ),
			"days_until": mcpDaysUntil(today, occ),
		}
		if e.Date.Year() > 1 {
			if age := occ.Year() - e.Date.Year(); age >= 0 {
				out["turns_age"] = age
			}
		}
		return out
	}
	return nil
}

func mcpNameList(items []string) []string {
	if items == nil {
		return []string{}
	}
	return items
}

func mcpPersonSummary(p *ent.Person, today time.Time, openGifts int) map[string]any {
	groups := make([]string, 0, len(p.Edges.Groups))
	for _, g := range p.Edges.Groups {
		groups = append(groups, g.Name)
	}
	tags := make([]string, 0, len(p.Edges.Tags))
	for _, t := range p.Edges.Tags {
		tags = append(tags, t.Name)
	}
	out := map[string]any{
		"id":               p.ID,
		"name":             p.Name,
		"groups":           mcpNameList(groups),
		"tags":             mcpNameList(tags),
		"event_count":      len(p.Edges.Events),
		"open_gift_ideas":  openGifts,
		"notify_birthdays": p.NotifyBirthdays,
		"next_birthday":    mcpPersonBirthday(p, today),
		"timezone":         p.Timezone,
	}
	if p.Notes != "" {
		out["notes"] = p.Notes
	}
	return out
}

func (h *Handler) mcpCallTool(r *http.Request, name string, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	user, err := h.mcpPrimaryUser(ctx)
	if err != nil {
		return nil, err
	}
	switch name {
	case "list_upcoming_events":
		return h.mcpToolListUpcomingEvents(ctx, user, rawArgs)
	case "list_events_in_range":
		return h.mcpToolListEventsInRange(ctx, user, rawArgs)
	case "get_person":
		return h.mcpToolGetPerson(ctx, user, rawArgs)
	case "search_people":
		return h.mcpToolSearchPeople(ctx, user, rawArgs)
	case "list_upcoming_birthdays":
		return h.mcpToolListUpcomingBirthdays(ctx, user, rawArgs)
	case "list_gift_ideas":
		return h.mcpToolListGiftIdeas(ctx, user, rawArgs)
	case "list_groups":
		return h.mcpToolListGroups(ctx, user, rawArgs)
	case "list_recurring_rules":
		return h.mcpToolListRecurringRules(ctx, user, rawArgs)
	default:
		if mcpIsWriteTool(name) {
			if !mcpWritesEnabled() {
				return nil, fmt.Errorf("tool %s is disabled: write tools require MCP_WRITES=enabled", name)
			}
			return h.mcpCallWriteTool(r, user, name, rawArgs)
		}
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}

func (h *Handler) mcpToolListUpcomingEvents(ctx context.Context, user *ent.User, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Days  int `json:"days"`
		Limit int `json:"limit"`
	}
	if err := decodeMCPArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if args.Days <= 0 {
		args.Days = 30
	}
	if args.Days > 366 {
		args.Days = 366
	}
	limit := clampMCPLimit(args.Limit)
	today := mcpTodayStart(mcpNow())
	to := today.AddDate(0, 0, args.Days)

	occs, err := h.events.ListUpcomingOccurrences(ctx, today, to)
	if err != nil {
		return nil, fmt.Errorf("failed to list upcoming events: %v", err)
	}
	items := make([]mcpOccurrence, 0, len(occs))
	for _, occ := range occs {
		items = append(items, mcpOccurrenceSummary(occ, today))
	}
	total := len(items)
	if len(items) > limit {
		items = items[:limit]
	}
	return map[string]any{
		"user":          mcpUserSummary(user),
		"from":          mcpDay(today, today),
		"to":            mcpDay(today, to),
		"count":         len(items),
		"total_matched": total,
		"events":        items,
	}, nil
}

// mcpParseDate parses a YYYY-MM-DD date into midnight UTC.
func mcpParseDate(field, value string) (time.Time, error) {
	t, err := time.Parse("2006-01-02", strings.TrimSpace(value))
	if err != nil {
		return time.Time{}, fmt.Errorf("%s must be a date in YYYY-MM-DD format", field)
	}
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), nil
}

func (h *Handler) mcpToolListEventsInRange(ctx context.Context, user *ent.User, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Start string `json:"start"`
		End   string `json:"end"`
		Limit int    `json:"limit"`
	}
	if err := decodeMCPArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	today := mcpTodayStart(mcpNow())
	start := today
	var err error
	if strings.TrimSpace(args.Start) != "" {
		if start, err = mcpParseDate("start", args.Start); err != nil {
			return nil, err
		}
	}
	end := start.AddDate(0, 0, 30)
	if strings.TrimSpace(args.End) != "" {
		if end, err = mcpParseDate("end", args.End); err != nil {
			return nil, err
		}
	}
	if end.Before(start) {
		return nil, errors.New("end must not be before start")
	}
	if end.After(start.AddDate(0, 0, 3660)) {
		return nil, errors.New("date range must not exceed 3660 days")
	}
	limit := clampMCPLimit(args.Limit)

	occs, err := h.events.ListUpcomingOccurrences(ctx, start, end)
	if err != nil {
		return nil, fmt.Errorf("failed to list events in range: %v", err)
	}
	items := make([]mcpOccurrence, 0, len(occs))
	for _, occ := range occs {
		items = append(items, mcpOccurrenceSummary(occ, today))
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Date != items[j].Date {
			return items[i].Date < items[j].Date
		}
		return items[i].EventID < items[j].EventID
	})
	total := len(items)
	if len(items) > limit {
		items = items[:limit]
	}
	return map[string]any{
		"user":          mcpUserSummary(user),
		"start":         mcpDay(today, start),
		"end":           mcpDay(today, end),
		"count":         len(items),
		"total_matched": total,
		"events":        items,
	}, nil
}

func (h *Handler) mcpToolGetPerson(ctx context.Context, user *ent.User, rawArgs json.RawMessage) (any, error) {
	var args struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	if err := decodeMCPArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if args.ID <= 0 && strings.TrimSpace(args.Name) == "" {
		return nil, errors.New("provide either id or name")
	}
	var p *ent.Person
	var err error
	if args.ID > 0 {
		p, err = h.client.Person.Query().
			Where(person.IDEQ(args.ID)).
			WithEvents().
			WithGroups().
			WithTags().
			Only(ctx)
	} else {
		p, err = h.client.Person.Query().
			Where(person.NameEQ(strings.TrimSpace(args.Name))).
			WithEvents().
			WithGroups().
			WithTags().
			Only(ctx)
	}
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, errors.New("person not found")
		}
		return nil, fmt.Errorf("failed to load person: %v", err)
	}

	today := mcpTodayStart(mcpNow())
	openGifts, err := h.giftIdeas.CountOpenByPerson(ctx, p.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to count gift ideas: %v", err)
	}
	personEvents, err := h.events.ListByPerson(ctx, p.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to list person events: %v", err)
	}
	events := make([]map[string]any, 0, len(personEvents))
	for _, e := range personEvents {
		events = append(events, map[string]any{
			"id":          e.ID,
			"type":        e.Type,
			"date":        e.Date.UTC().Format("2006-01-02"),
			"description": e.Description,
			"notes":       e.Notes,
			"frequency":   e.Frequency,
			"interval":    e.Interval,
		})
	}
	summary := mcpPersonSummary(p, today, openGifts)
	return map[string]any{
		"user":   mcpUserSummary(user),
		"person": summary,
		"events": events,
	}, nil
}

func (h *Handler) mcpToolSearchPeople(ctx context.Context, user *ent.User, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Query   string `json:"query"`
		GroupID int    `json:"group_id"`
		Limit   int    `json:"limit"`
	}
	if err := decodeMCPArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	limit := clampMCPLimit(args.Limit)
	q := strings.TrimSpace(args.Query)

	var people []*ent.Person
	var err error
	switch {
	case args.GroupID > 0:
		people, err = h.people.ListByGroupIDs(ctx, []int{args.GroupID})
		if err == nil && q != "" {
			needle := strings.ToLower(q)
			filtered := people[:0]
			for _, p := range people {
				if strings.Contains(strings.ToLower(p.Name), needle) {
					filtered = append(filtered, p)
				}
			}
			people = filtered
		}
	case q != "":
		people, err = h.people.Search(ctx, q)
	default:
		people, err = h.people.List(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to search people: %v", err)
	}
	total := len(people)
	if len(people) > limit {
		people = people[:limit]
	}
	ids := make([]int, 0, len(people))
	for _, p := range people {
		ids = append(ids, p.ID)
	}
	openGifts, err := h.giftIdeas.CountOpenByPersonIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("failed to count gift ideas: %v", err)
	}
	today := mcpTodayStart(mcpNow())
	items := make([]map[string]any, 0, len(people))
	for _, p := range people {
		items = append(items, mcpPersonSummary(p, today, openGifts[p.ID]))
	}
	return map[string]any{
		"user":          mcpUserSummary(user),
		"query":         q,
		"count":         len(items),
		"total_matched": total,
		"people":        items,
	}, nil
}

type mcpBirthday struct {
	EventID     int            `json:"event_id"`
	Date        string         `json:"date"`
	DaysUntil   int            `json:"days_until"`
	TurnsAge    *int           `json:"turns_age,omitempty"`
	Description string         `json:"description,omitempty"`
	Owner       map[string]any `json:"owner,omitempty"`
}

func mcpBirthdaySummary(occ repository.EventOccurrence, today time.Time) mcpBirthday {
	e := occ.Event
	out := mcpBirthday{
		EventID:     e.ID,
		Date:        mcpDay(today, occ.Date),
		DaysUntil:   mcpDaysUntil(today, occ.Date),
		Description: e.Description,
		Owner:       mcpOwnerSummary(e),
	}
	if e.Date.Year() > 1 {
		if age := occ.Date.Year() - e.Date.Year(); age >= 0 {
			out.TurnsAge = &age
		}
	}
	return out
}

func (h *Handler) mcpToolListUpcomingBirthdays(ctx context.Context, user *ent.User, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Days  int `json:"days"`
		Limit int `json:"limit"`
	}
	if err := decodeMCPArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if args.Days <= 0 {
		args.Days = 365
	}
	if args.Days > 730 {
		args.Days = 730
	}
	limit := clampMCPLimit(args.Limit)
	today := mcpTodayStart(mcpNow())
	to := today.AddDate(0, 0, args.Days)

	var next map[string]any
	if nextOcc, err := h.events.NextBirthdayOccurrence(ctx, today); err != nil {
		return nil, fmt.Errorf("failed to find next birthday: %v", err)
	} else if nextOcc != nil {
		next = map[string]any{
			"event_id":    nextOcc.Event.ID,
			"date":        mcpDay(today, nextOcc.Date),
			"days_until":  mcpDaysUntil(today, nextOcc.Date),
			"description": nextOcc.Event.Description,
			"owner":       mcpOwnerSummary(nextOcc.Event),
		}
		if nextOcc.Event.Date.Year() > 1 {
			if age := nextOcc.Date.Year() - nextOcc.Event.Date.Year(); age >= 0 {
				next["turns_age"] = age
			}
		}
	}

	occs, err := h.events.ListUpcomingOccurrences(ctx, today, to)
	if err != nil {
		return nil, fmt.Errorf("failed to list birthdays: %v", err)
	}
	items := make([]mcpBirthday, 0)
	for _, occ := range occs {
		if occ.Event.Type != "birthday" {
			continue
		}
		items = append(items, mcpBirthdaySummary(occ, today))
	}
	total := len(items)
	if len(items) > limit {
		items = items[:limit]
	}
	var nextValue any
	if next != nil {
		nextValue = next
	}
	return map[string]any{
		"user":          mcpUserSummary(user),
		"from":          mcpDay(today, today),
		"to":            mcpDay(today, to),
		"next_birthday": nextValue,
		"count":         len(items),
		"total_matched": total,
		"birthdays":     items,
	}, nil
}

func (h *Handler) mcpToolListGiftIdeas(ctx context.Context, user *ent.User, rawArgs json.RawMessage) (any, error) {
	var args struct {
		PersonID int    `json:"person_id"`
		Status   string `json:"status"`
		Limit    int    `json:"limit"`
	}
	if err := decodeMCPArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	limit := clampMCPLimit(args.Limit)
	status := strings.ToLower(strings.TrimSpace(args.Status))
	switch status {
	case "", "all", "idea", "purchased", "given", "archived":
	default:
		return nil, fmt.Errorf("invalid status %q; use idea, purchased, given, archived or all", args.Status)
	}

	all, err := h.giftIdeas.ListAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list gift ideas: %v", err)
	}
	items := make([]map[string]any, 0)
	for _, g := range all {
		if args.PersonID > 0 && (g.Edges.Person == nil || g.Edges.Person.ID != args.PersonID) {
			continue
		}
		if status != "" && status != "all" && string(g.Status) != status {
			continue
		}
		item := map[string]any{
			"id":          g.ID,
			"title":       g.Title,
			"status":      string(g.Status),
			"url":         g.URL,
			"price_cents": g.PriceCents,
			"created_at":  mcpTimeString(g.CreatedAt),
		}
		if g.Notes != "" {
			item["notes"] = g.Notes
		}
		if g.Edges.Person != nil {
			item["person_id"] = g.Edges.Person.ID
			item["person_name"] = g.Edges.Person.Name
		}
		items = append(items, item)
	}
	total := len(items)
	if len(items) > limit {
		items = items[:limit]
	}
	return map[string]any{
		"user":          mcpUserSummary(user),
		"status":        status,
		"count":         len(items),
		"total_matched": total,
		"gift_ideas":    items,
	}, nil
}

func (h *Handler) mcpToolListGroups(ctx context.Context, user *ent.User, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Limit int `json:"limit"`
	}
	if err := decodeMCPArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	limit := clampMCPLimit(args.Limit)
	groups, err := h.groups.ListWithCounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list groups: %v", err)
	}
	total := len(groups)
	if len(groups) > limit {
		groups = groups[:limit]
	}
	items := make([]map[string]any, 0, len(groups))
	for _, g := range groups {
		members := make([]string, 0, len(g.Edges.People))
		for _, p := range g.Edges.People {
			members = append(members, p.Name)
		}
		sort.Strings(members)
		items = append(items, map[string]any{
			"id":           g.ID,
			"name":         g.Name,
			"description":  g.Description,
			"member_count": len(members),
			"members":      members,
		})
	}
	return map[string]any{
		"user":          mcpUserSummary(user),
		"count":         len(items),
		"total_matched": total,
		"groups":        items,
	}, nil
}

func (h *Handler) mcpToolListRecurringRules(ctx context.Context, user *ent.User, rawArgs json.RawMessage) (any, error) {
	var args struct {
		IncludeDisabled bool `json:"include_disabled"`
		Limit           int  `json:"limit"`
	}
	if err := decodeMCPArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	limit := clampMCPLimit(args.Limit)
	var rules []*ent.RecurringRule
	var err error
	if args.IncludeDisabled {
		rules, err = h.recurringRules.ListAll(ctx)
	} else {
		rules, err = h.recurringRules.List(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to list recurring rules: %v", err)
	}
	total := len(rules)
	if len(rules) > limit {
		rules = rules[:limit]
	}
	today := mcpTodayStart(mcpNow())
	items := make([]map[string]any, 0, len(rules))
	for _, rule := range rules {
		next := ""
		for _, year := range []int{today.Year(), today.Year() + 1} {
			if d := h.recurringRules.CalculateDate(rule, year); !d.IsZero() && !d.Before(today) {
				next = d.UTC().Format("2006-01-02")
				break
			}
		}
		item := map[string]any{
			"id":              rule.ID,
			"name":            rule.Name,
			"pattern_type":    rule.PatternType,
			"nth":             rule.Nth,
			"weekday":         rule.Weekday,
			"month":           rule.Month,
			"day":             rule.Day,
			"enabled":         rule.Enabled,
			"next_occurrence": next,
		}
		items = append(items, item)
	}
	return map[string]any{
		"user":          mcpUserSummary(user),
		"count":         len(items),
		"total_matched": total,
		"rules":         items,
	}, nil
}
