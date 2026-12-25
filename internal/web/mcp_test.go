package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	"github.com/go-chi/chi/v5"

	"github.com/datey/datey/ent"
	"github.com/datey/datey/ent/enttest"
	"github.com/datey/datey/ent/user"
	"github.com/datey/datey/internal/config"
	"github.com/datey/datey/internal/logstore"
	"github.com/datey/datey/internal/notifier"
	"github.com/datey/datey/internal/sharedlink"
)

const mcpTestToken = "mcp-test-secret-token"

type mcpTestFixture struct {
	handler *Handler
	client  *ent.Client
	user1   *ent.User
	user2   *ent.User
	alice   *ent.Person
	bob     *ent.Person
	group   *ent.Group
	rule    *ent.RecurringRule
}

// newMCPTestFixture builds an isolated in-memory database, enables MCP_TOKEN
// and seeds two users, two people with birthdays (today and in two days), a
// group, a gift idea and an enabled + a disabled recurring rule.
func newMCPTestFixture(t *testing.T) *mcpTestFixture {
	t.Helper()
	t.Setenv("MCP_TOKEN", mcpTestToken)
	t.Setenv("MCP_USER_ID", "")

	client := enttest.Open(t, dialect.SQLite, "file:"+t.TempDir()+"/mcp.db?_fk=1")
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()

	h := NewHandler(&config.Config{ReminderDays: 7}, client, notifier.NewRegistry(), logstore.NewStore(100))

	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	user1, err := client.User.Create().
		SetUsername("alice").
		SetPasswordHash("x").
		SetRole(user.RoleAdmin).
		SetCreatedAt(now.Add(-48 * time.Hour)).
		SetUpdatedAt(now.Add(-48 * time.Hour)).
		Save(ctx)
	if err != nil {
		t.Fatalf("create user1: %v", err)
	}
	user2, err := client.User.Create().
		SetUsername("bob").
		SetPasswordHash("x").
		SetRole(user.RoleUser).
		SetCreatedAt(now.Add(-24 * time.Hour)).
		SetUpdatedAt(now.Add(-24 * time.Hour)).
		Save(ctx)
	if err != nil {
		t.Fatalf("create user2: %v", err)
	}

	alice, err := client.Person.Create().
		SetName("Alice Smith").
		SetNotes("Best friend").
		SetCreatedAt(now).
		SetUpdatedAt(now).
		Save(ctx)
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	if _, err := client.Event.Create().
		SetType("birthday").
		SetDate(time.Date(1990, today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)).
		SetDescription("Alice's birthday").
		SetCreatedAt(now).
		SetPersonID(alice.ID).
		Save(ctx); err != nil {
		t.Fatalf("create alice birthday: %v", err)
	}

	twoDays := today.AddDate(0, 0, 2)
	bob, err := client.Person.Create().
		SetName("Bob Jones").
		SetCreatedAt(now).
		SetUpdatedAt(now).
		Save(ctx)
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}
	if _, err := client.Event.Create().
		SetType("birthday").
		SetDate(time.Date(1985, twoDays.Month(), twoDays.Day(), 0, 0, 0, 0, time.UTC)).
		SetDescription("Bob's birthday").
		SetCreatedAt(now).
		SetPersonID(bob.ID).
		Save(ctx); err != nil {
		t.Fatalf("create bob birthday: %v", err)
	}

	group, err := h.groups.Create(ctx, "Family", "Close family")
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	if err := h.groups.AddPerson(ctx, group.ID, alice.ID); err != nil {
		t.Fatalf("add member: %v", err)
	}

	price := 1500
	if _, err := h.giftIdeas.Create(ctx, alice.ID, "Book", "Her favourite author", &price, "https://example.com/book"); err != nil {
		t.Fatalf("create gift idea: %v", err)
	}

	rule, err := h.recurringRules.Create(ctx, "Thanksgiving", "nth_weekday", 4, 4, 11, 0)
	if err != nil {
		t.Fatalf("create rule: %v", err)
	}
	disabled, err := h.recurringRules.Create(ctx, "Disabled Rule", "fixed", 0, 0, 3, 1)
	if err != nil {
		t.Fatalf("create disabled rule: %v", err)
	}
	if _, err := client.RecurringRule.UpdateOneID(disabled.ID).SetEnabled(false).Save(ctx); err != nil {
		t.Fatalf("disable rule: %v", err)
	}

	return &mcpTestFixture{
		handler: h, client: client,
		user1: user1, user2: user2,
		alice: alice, bob: bob,
		group: group, rule: rule,
	}
}

func mcpRequest(h *Handler, method, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.MCP(w, req)
	return w
}

func mcpPost(t *testing.T, h *Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	return mcpRequest(h, http.MethodPost, body, mcpTestToken)
}

type mcpTestEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func mcpDecodeEnvelope(t *testing.T, w *httptest.ResponseRecorder) mcpTestEnvelope {
	t.Helper()
	var env mcpTestEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("invalid JSON-RPC envelope (%q): %v", w.Body.String(), err)
	}
	if env.JSONRPC != "2.0" {
		t.Errorf("envelope jsonrpc = %q, want 2.0", env.JSONRPC)
	}
	return env
}

type mcpToolResultEnvelope struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StructuredContent map[string]any `json:"structuredContent"`
	IsError           bool           `json:"isError"`
}

// mcpCallTool invokes tools/call and returns the structured content, the
// isError flag and the human-readable text block.
func mcpCallTool(t *testing.T, h *Handler, name string, args any) (map[string]any, bool, string) {
	t.Helper()
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": name, "arguments": args},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	w := mcpPost(t, h, string(b))
	if w.Code != http.StatusOK {
		t.Fatalf("tool %s: expected HTTP 200, got %d: %s", name, w.Code, w.Body.String())
	}
	env := mcpDecodeEnvelope(t, w)
	if env.Error != nil {
		t.Fatalf("tool %s: unexpected RPC error %+v", name, env.Error)
	}
	var result mcpToolResultEnvelope
	if err := json.Unmarshal(env.Result, &result); err != nil {
		t.Fatalf("tool %s: invalid result: %v", name, err)
	}
	text := ""
	if len(result.Content) > 0 {
		if result.Content[0].Type != "text" {
			t.Errorf("tool %s: content type = %q, want text", name, result.Content[0].Type)
		}
		text = result.Content[0].Text
	}
	if !result.IsError {
		// Successful results carry both pretty-printed text and structuredContent.
		if text == "" || !json.Valid([]byte(text)) || !strings.Contains(text, "\n") {
			t.Errorf("tool %s: text content is not pretty JSON: %q", name, text)
		}
		if result.StructuredContent == nil {
			t.Errorf("tool %s: missing structuredContent", name)
		}
	}
	return result.StructuredContent, result.IsError, text
}

func mcpSlice(t *testing.T, v any) []map[string]any {
	t.Helper()
	arr, ok := v.([]any)
	if !ok {
		t.Fatalf("expected array, got %T (%v)", v, v)
	}
	out := make([]map[string]any, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("expected object item, got %T", item)
		}
		out = append(out, m)
	}
	return out
}

func mcpNum(v any) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}
	return -1
}

func TestMCP_Auth(t *testing.T) {
	fx := newMCPTestFixture(t)
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`

	// Unset MCP_TOKEN disables the endpoint: even no header is unauthorized.
	t.Setenv("MCP_TOKEN", "")
	w := mcpRequest(fx.handler, http.MethodPost, ping, "")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unset MCP_TOKEN: expected 401, got %d", w.Code)
	}
	if got := w.Header().Get("WWW-Authenticate"); !strings.HasPrefix(got, "Bearer") {
		t.Errorf("unset MCP_TOKEN: WWW-Authenticate = %q, want Bearer challenge", got)
	}
	env := mcpDecodeEnvelope(t, w)
	if env.Error == nil || env.Error.Code != -32001 || env.Error.Message != "unauthorized" {
		t.Errorf("unset MCP_TOKEN: expected -32001 unauthorized, got %+v", env.Error)
	}
	if string(env.ID) != "null" {
		t.Errorf("unset MCP_TOKEN: expected id null, got %s", env.ID)
	}

	t.Setenv("MCP_TOKEN", mcpTestToken)

	// Missing header.
	w = mcpRequest(fx.handler, http.MethodPost, ping, "")
	if w.Code != http.StatusUnauthorized {
		t.Errorf("missing header: expected 401, got %d", w.Code)
	}
	if env := mcpDecodeEnvelope(t, w); env.Error == nil || env.Error.Code != -32001 {
		t.Errorf("missing header: expected -32001, got %+v", env.Error)
	}
	if got := w.Header().Get("WWW-Authenticate"); !strings.HasPrefix(got, "Bearer") {
		t.Errorf("missing header: WWW-Authenticate = %q, want Bearer challenge", got)
	}

	// Wrong token, and wrong scheme.
	for _, token := range []string{"wrong-token", mcpTestToken + "x"} {
		w = mcpRequest(fx.handler, http.MethodPost, ping, token)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("token %q: expected 401, got %d", token, w.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(ping))
	req.Header.Set("Authorization", "Basic "+mcpTestToken)
	w = httptest.NewRecorder()
	fx.handler.MCP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("Basic scheme: expected 401, got %d", w.Code)
	}

	// Auth runs before body work: malformed JSON with a bad token is 401, not 400.
	w = mcpRequest(fx.handler, http.MethodPost, `{not-json`, "nope")
	if w.Code != http.StatusUnauthorized {
		t.Errorf("bad token + bad body: expected 401, got %d", w.Code)
	}

	// Correct token succeeds and sets the MCP headers.
	w = mcpRequest(fx.handler, http.MethodPost, ping, mcpTestToken)
	if w.Code != http.StatusOK {
		t.Fatalf("valid token: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if got := w.Header().Get("MCP-Protocol-Version"); got != "2025-11-25" {
		t.Errorf("MCP-Protocol-Version = %q, want 2025-11-25", got)
	}
}

func TestMCP_InitializePingToolsList(t *testing.T) {
	fx := newMCPTestFixture(t)

	// initialize negotiates a supported client version.
	w := mcpPost(t, fx.handler, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("initialize: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("MCP-Protocol-Version"); got != "2025-03-26" {
		t.Errorf("initialize header MCP-Protocol-Version = %q, want 2025-03-26", got)
	}
	env := mcpDecodeEnvelope(t, w)
	if env.Error != nil {
		t.Fatalf("initialize RPC error: %+v", env.Error)
	}
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Tools *struct {
				ListChanged bool `json:"listChanged"`
			} `json:"tools"`
		} `json:"capabilities"`
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Instructions string `json:"instructions"`
	}
	if err := json.Unmarshal(env.Result, &init); err != nil {
		t.Fatalf("decode initialize: %v", err)
	}
	if init.ProtocolVersion != "2025-03-26" {
		t.Errorf("protocolVersion = %q, want 2025-03-26", init.ProtocolVersion)
	}
	if init.ServerInfo.Name != "datey-mcp" || init.ServerInfo.Version != "1.0.0" {
		t.Errorf("serverInfo = %+v, want datey-mcp/1.0.0", init.ServerInfo)
	}
	if init.Capabilities.Tools == nil || init.Capabilities.Tools.ListChanged {
		t.Errorf("capabilities.tools = %+v, want listChanged false", init.Capabilities.Tools)
	}
	if init.Instructions == "" {
		t.Error("expected non-empty instructions")
	}

	// An unsupported protocol version falls back to the latest supported one.
	w = mcpPost(t, fx.handler, `{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	env = mcpDecodeEnvelope(t, w)
	var fallback struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(env.Result, &fallback); err != nil {
		t.Fatalf("decode fallback initialize: %v", err)
	}
	if fallback.ProtocolVersion != "2025-11-25" {
		t.Errorf("fallback protocolVersion = %q, want 2025-11-25", fallback.ProtocolVersion)
	}

	// Notifications (no id) get 202 and an empty body.
	for _, body := range []string{
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled"}`,
	} {
		wn := mcpPost(t, fx.handler, body)
		if wn.Code != http.StatusAccepted {
			t.Errorf("notification: expected 202, got %d", wn.Code)
		}
		if wn.Body.Len() != 0 {
			t.Errorf("notification: expected empty body, got %q", wn.Body.String())
		}
	}

	// ping -> {}.
	wp := mcpPost(t, fx.handler, `{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	penv := mcpDecodeEnvelope(t, wp)
	if penv.Error != nil {
		t.Fatalf("ping RPC error: %+v", penv.Error)
	}
	if strings.TrimSpace(string(penv.Result)) != "{}" {
		t.Errorf("ping result = %s, want {}", penv.Result)
	}

	// tools/list lists every documented tool with an object input schema.
	wl := mcpPost(t, fx.handler, `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`)
	if wl.Code != http.StatusOK {
		t.Fatalf("tools/list: expected 200, got %d", wl.Code)
	}
	lenv := mcpDecodeEnvelope(t, wl)
	if lenv.Error != nil {
		t.Fatalf("tools/list RPC error: %+v", lenv.Error)
	}
	var list struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(lenv.Result, &list); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	names := map[string]bool{}
	for _, tool := range list.Tools {
		names[tool.Name] = true
		if tool.Description == "" {
			t.Errorf("tool %s has empty description", tool.Name)
		}
		if tool.InputSchema["type"] != "object" {
			t.Errorf("tool %s schema type = %v, want object", tool.Name, tool.InputSchema["type"])
		}
	}
	for _, want := range []string{
		"list_upcoming_events", "list_events_in_range", "get_person", "search_people",
		"list_upcoming_birthdays", "list_gift_ideas", "list_groups", "list_recurring_rules",
	} {
		if !names[want] {
			t.Errorf("tools/list missing %s", want)
		}
	}
}

func TestMCP_Tools(t *testing.T) {
	fx := newMCPTestFixture(t)
	today := mcpTodayStart(time.Now())

	// list_upcoming_events: both birthdays, today's first, acting user = oldest account.
	out, isErr, text := mcpCallTool(t, fx.handler, "list_upcoming_events", map[string]any{"days": 7})
	if isErr {
		t.Fatalf("list_upcoming_events error: %s", text)
	}
	events := mcpSlice(t, out["events"])
	if len(events) != 2 || mcpNum(out["count"]) != 2 || mcpNum(out["total_matched"]) != 2 {
		t.Fatalf("expected 2 upcoming events, got %d (count=%v total=%v)", len(events), out["count"], out["total_matched"])
	}
	if events[0]["type"] != "birthday" || mcpNum(events[0]["days_until"]) != 0 {
		t.Errorf("expected today's birthday first, got %+v", events[0])
	}
	owner, ok := events[0]["owner"].(map[string]any)
	if !ok || owner["type"] != "person" || owner["name"] != "Alice Smith" || mcpNum(owner["id"]) != fx.alice.ID {
		t.Errorf("unexpected owner on first event: %+v", events[0]["owner"])
	}
	if events[1]["days_until"] != float64(2) {
		t.Errorf("expected second birthday in 2 days, got %v", events[1]["days_until"])
	}
	userMap, ok := out["user"].(map[string]any)
	if !ok || userMap["username"] != "alice" || mcpNum(userMap["id"]) != fx.user1.ID {
		t.Errorf("expected primary user alice, got %+v", out["user"])
	}
	if out["from"] != today.Format("2006-01-02") {
		t.Errorf("from = %v, want today", out["from"])
	}

	// Limit caps the list but keeps total_matched.
	out, _, _ = mcpCallTool(t, fx.handler, "list_upcoming_events", map[string]any{"days": 7, "limit": 1})
	if mcpNum(out["count"]) != 1 || mcpNum(out["total_matched"]) != 2 {
		t.Errorf("limit=1: count=%v total=%v, want 1/2", out["count"], out["total_matched"])
	}

	// list_events_in_range with an explicit window.
	start := today.Format("2006-01-02")
	end := today.AddDate(0, 0, 1).Format("2006-01-02")
	out, isErr, text = mcpCallTool(t, fx.handler, "list_events_in_range", map[string]any{"start": start, "end": end})
	if isErr {
		t.Fatalf("list_events_in_range error: %s", text)
	}
	if mcpNum(out["count"]) != 1 || mcpSlice(t, out["events"])[0]["description"] != "Alice's birthday" {
		t.Errorf("in-range [today, today+1] should hold only Alice's birthday, got %+v", out["events"])
	}
	if _, isErr, text := mcpCallTool(t, fx.handler, "list_events_in_range", map[string]any{"start": "not-a-date"}); !isErr || !strings.Contains(text, "start") {
		t.Errorf("expected invalid start error, isErr=%v text=%q", isErr, text)
	}
	if _, isErr, text := mcpCallTool(t, fx.handler, "list_events_in_range", map[string]any{"start": end, "end": start}); !isErr || !strings.Contains(text, "before") {
		t.Errorf("expected range order error, isErr=%v text=%q", isErr, text)
	}

	// search_people: partial name, everybody, and group filter.
	out, isErr, text = mcpCallTool(t, fx.handler, "search_people", map[string]any{"query": "ali"})
	if isErr {
		t.Fatalf("search_people error: %s", text)
	}
	people := mcpSlice(t, out["people"])
	if len(people) != 1 || people[0]["name"] != "Alice Smith" || mcpNum(out["total_matched"]) != 1 {
		t.Fatalf("search_people 'ali' = %+v", people)
	}
	if mcpNum(people[0]["open_gift_ideas"]) != 1 || mcpNum(people[0]["event_count"]) != 1 {
		t.Errorf("expected 1 open gift idea and 1 event, got %+v", people[0])
	}
	if groups := people[0]["groups"].([]any); len(groups) != 1 || groups[0] != "Family" {
		t.Errorf("expected Alice in Family, got %v", people[0]["groups"])
	}
	nb, ok := people[0]["next_birthday"].(map[string]any)
	if !ok || mcpNum(nb["days_until"]) != 0 {
		t.Errorf("expected next birthday today, got %v", people[0]["next_birthday"])
	}
	out, _, _ = mcpCallTool(t, fx.handler, "search_people", map[string]any{})
	if mcpNum(out["total_matched"]) != 2 {
		t.Errorf("search_people all: expected 2, got %v", out["total_matched"])
	}
	out, _, _ = mcpCallTool(t, fx.handler, "search_people", map[string]any{"group_id": fx.group.ID})
	if mcpNum(out["total_matched"]) != 1 || mcpSlice(t, out["people"])[0]["name"] != "Alice Smith" {
		t.Errorf("search_people group filter: %+v", out["people"])
	}
	out, _, _ = mcpCallTool(t, fx.handler, "search_people", map[string]any{"group_id": fx.group.ID, "query": "bob"})
	if mcpNum(out["total_matched"]) != 0 {
		t.Errorf("expected no match for bob in Family, got %v", out["total_matched"])
	}

	// get_person by id and by name, plus error paths.
	out, isErr, text = mcpCallTool(t, fx.handler, "get_person", map[string]any{"id": fx.alice.ID})
	if isErr {
		t.Fatalf("get_person error: %s", text)
	}
	personMap := out["person"].(map[string]any)
	if personMap["name"] != "Alice Smith" || mcpNum(personMap["id"]) != fx.alice.ID {
		t.Errorf("unexpected person %+v", personMap)
	}
	if evs := mcpSlice(t, out["events"]); len(evs) != 1 || evs[0]["type"] != "birthday" {
		t.Errorf("unexpected person events %+v", out["events"])
	}
	out, isErr, text = mcpCallTool(t, fx.handler, "get_person", map[string]any{"name": "Bob Jones"})
	if isErr || out["person"].(map[string]any)["name"] != "Bob Jones" {
		t.Errorf("get_person by name: isErr=%v text=%s", isErr, text)
	}
	if _, isErr, text := mcpCallTool(t, fx.handler, "get_person", map[string]any{}); !isErr || !strings.Contains(text, "provide either") {
		t.Errorf("expected missing identifier error, isErr=%v text=%q", isErr, text)
	}
	if _, isErr, text := mcpCallTool(t, fx.handler, "get_person", map[string]any{"id": 999999}); !isErr || !strings.Contains(text, "not found") {
		t.Errorf("expected not found error, isErr=%v text=%q", isErr, text)
	}

	// list_upcoming_birthdays: next birthday overall plus the window.
	out, isErr, text = mcpCallTool(t, fx.handler, "list_upcoming_birthdays", map[string]any{"days": 7})
	if isErr {
		t.Fatalf("list_upcoming_birthdays error: %s", text)
	}
	next, ok := out["next_birthday"].(map[string]any)
	if !ok || mcpNum(next["days_until"]) != 0 {
		t.Errorf("expected next_birthday today, got %v", out["next_birthday"])
	}
	birthdays := mcpSlice(t, out["birthdays"])
	if len(birthdays) != 2 || mcpNum(out["count"]) != 2 || mcpNum(out["total_matched"]) != 2 {
		t.Fatalf("expected 2 birthdays in 7 days, got %d", len(birthdays))
	}
	if birthdays[0]["date"] != today.Format("2006-01-02") {
		t.Errorf("expected first birthday today, got %v", birthdays[0]["date"])
	}
	out, _, _ = mcpCallTool(t, fx.handler, "list_upcoming_birthdays", map[string]any{"days": 1})
	if mcpNum(out["total_matched"]) != 1 {
		t.Errorf("days=1: expected 1 birthday, got %v", out["total_matched"])
	}

	// list_gift_ideas: all, status filter, person filter, invalid status.
	out, isErr, text = mcpCallTool(t, fx.handler, "list_gift_ideas", map[string]any{})
	if isErr {
		t.Fatalf("list_gift_ideas error: %s", text)
	}
	gifts := mcpSlice(t, out["gift_ideas"])
	if len(gifts) != 1 || gifts[0]["title"] != "Book" || gifts[0]["person_name"] != "Alice Smith" {
		t.Fatalf("unexpected gift ideas %+v", gifts)
	}
	if mcpNum(gifts[0]["price_cents"]) != 1500 || gifts[0]["status"] != "idea" {
		t.Errorf("unexpected gift idea fields: %+v", gifts[0])
	}
	out, _, _ = mcpCallTool(t, fx.handler, "list_gift_ideas", map[string]any{"status": "idea", "person_id": fx.alice.ID})
	if mcpNum(out["count"]) != 1 {
		t.Errorf("expected 1 idea-status gift idea, got %v", out["count"])
	}
	out, _, _ = mcpCallTool(t, fx.handler, "list_gift_ideas", map[string]any{"status": "purchased"})
	if mcpNum(out["count"]) != 0 {
		t.Errorf("expected no purchased gift ideas, got %v", out["count"])
	}
	out, _, _ = mcpCallTool(t, fx.handler, "list_gift_ideas", map[string]any{"person_id": fx.bob.ID})
	if mcpNum(out["count"]) != 0 {
		t.Errorf("expected no gift ideas for Bob, got %v", out["count"])
	}
	if _, isErr, text := mcpCallTool(t, fx.handler, "list_gift_ideas", map[string]any{"status": "bogus"}); !isErr || !strings.Contains(text, "invalid status") {
		t.Errorf("expected invalid status error, isErr=%v text=%q", isErr, text)
	}

	// list_groups: member count and names.
	out, isErr, text = mcpCallTool(t, fx.handler, "list_groups", map[string]any{})
	if isErr {
		t.Fatalf("list_groups error: %s", text)
	}
	groups := mcpSlice(t, out["groups"])
	if len(groups) != 1 || groups[0]["name"] != "Family" || mcpNum(groups[0]["member_count"]) != 1 {
		t.Fatalf("unexpected groups %+v", groups)
	}
	if members := groups[0]["members"].([]any); len(members) != 1 || members[0] != "Alice Smith" {
		t.Errorf("unexpected members %v", groups[0]["members"])
	}

	// list_recurring_rules: enabled only by default, include_disabled adds the rest.
	out, isErr, text = mcpCallTool(t, fx.handler, "list_recurring_rules", map[string]any{})
	if isErr {
		t.Fatalf("list_recurring_rules error: %s", text)
	}
	rules := mcpSlice(t, out["rules"])
	if len(rules) != 1 || rules[0]["name"] != "Thanksgiving" || rules[0]["pattern_type"] != "nth_weekday" {
		t.Fatalf("unexpected rules %+v", rules)
	}
	if next, _ := rules[0]["next_occurrence"].(string); next == "" {
		t.Errorf("expected a next_occurrence for Thanksgiving, got %v", rules[0]["next_occurrence"])
	}
	if rules[0]["enabled"] != true {
		t.Errorf("expected enabled rule, got %v", rules[0]["enabled"])
	}
	out, _, _ = mcpCallTool(t, fx.handler, "list_recurring_rules", map[string]any{"include_disabled": true})
	if mcpNum(out["total_matched"]) != 2 {
		t.Errorf("include_disabled: expected 2 rules, got %v", out["total_matched"])
	}

	// MCP_USER_ID pins the acting user; an unknown id fails the call.
	t.Setenv("MCP_USER_ID", strconv.Itoa(fx.user2.ID))
	out, isErr, text = mcpCallTool(t, fx.handler, "list_groups", map[string]any{})
	if isErr {
		t.Fatalf("list_groups with MCP_USER_ID error: %s", text)
	}
	if u := out["user"].(map[string]any); u["username"] != "bob" {
		t.Errorf("MCP_USER_ID=%d should act as bob, got %v", fx.user2.ID, out["user"])
	}
	t.Setenv("MCP_USER_ID", "999999")
	if _, isErr, text := mcpCallTool(t, fx.handler, "list_groups", map[string]any{}); !isErr || !strings.Contains(text, "MCP_USER_ID") {
		t.Errorf("unknown MCP_USER_ID: expected error, isErr=%v text=%q", isErr, text)
	}
	t.Setenv("MCP_USER_ID", "not-a-number")
	if _, isErr, text := mcpCallTool(t, fx.handler, "list_groups", map[string]any{}); !isErr || !strings.Contains(text, "MCP_USER_ID") {
		t.Errorf("invalid MCP_USER_ID: expected error, isErr=%v text=%q", isErr, text)
	}
}

func TestMCP_Errors(t *testing.T) {
	fx := newMCPTestFixture(t)

	// Malformed JSON -> 400 with -32700.
	w := mcpPost(t, fx.handler, `{not-json`)
	if w.Code != http.StatusBadRequest {
		t.Errorf("malformed JSON: expected 400, got %d", w.Code)
	}
	if env := mcpDecodeEnvelope(t, w); env.Error == nil || env.Error.Code != -32700 {
		t.Errorf("malformed JSON: expected -32700, got %+v", env.Error)
	}

	// Wrong jsonrpc version, missing method, and batch arrays -> 400 with -32600.
	for _, body := range []string{
		`{"jsonrpc":"1.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":1}`,
		`[]`,
		`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`,
	} {
		w = mcpPost(t, fx.handler, body)
		if w.Code != http.StatusBadRequest {
			t.Errorf("body %s: expected 400, got %d", body, w.Code)
		}
		if env := mcpDecodeEnvelope(t, w); env.Error == nil || env.Error.Code != -32600 {
			t.Errorf("body %s: expected -32600, got %+v", body, env.Error)
		}
	}

	// Body over the 4 MiB limit -> 413.
	big := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"` + strings.Repeat("a", 4<<20) + `"}}`
	w = mcpPost(t, fx.handler, big)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body: expected 413, got %d", w.Code)
	}

	// Unknown method -> 200 with -32601.
	w = mcpPost(t, fx.handler, `{"jsonrpc":"2.0","id":2,"method":"does/not/exist"}`)
	if w.Code != http.StatusOK {
		t.Errorf("unknown method: expected 200, got %d", w.Code)
	}
	if env := mcpDecodeEnvelope(t, w); env.Error == nil || env.Error.Code != -32601 {
		t.Errorf("unknown method: expected -32601, got %+v", env.Error)
	}

	// Unknown tool and missing tool name -> -32602.
	w = mcpPost(t, fx.handler, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"nope"}}`)
	if env := mcpDecodeEnvelope(t, w); env.Error == nil || env.Error.Code != -32602 {
		t.Errorf("unknown tool: expected -32602, got %+v", env.Error)
	}
	w = mcpPost(t, fx.handler, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{}}`)
	if env := mcpDecodeEnvelope(t, w); env.Error == nil || env.Error.Code != -32602 {
		t.Errorf("missing tool name: expected -32602, got %+v", env.Error)
	}

	// Invalid tool arguments are returned as an MCP tool error, not an RPC error.
	w = mcpPost(t, fx.handler, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"list_upcoming_events","arguments":"bad"}}`)
	env := mcpDecodeEnvelope(t, w)
	if env.Error != nil {
		t.Fatalf("invalid arguments should be a tool error, got RPC error %+v", env.Error)
	}
	var toolErr mcpToolResultEnvelope
	if err := json.Unmarshal(env.Result, &toolErr); err != nil {
		t.Fatalf("decode tool error: %v", err)
	}
	if !toolErr.IsError || len(toolErr.Content) == 0 || !strings.Contains(toolErr.Content[0].Text, "invalid tool arguments") {
		t.Errorf("expected tool error for invalid arguments, got %+v", toolErr)
	}

	// Non-POST methods -> 405 with Allow: POST.
	for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodPut} {
		w = mcpRequest(fx.handler, method, "", mcpTestToken)
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: expected 405, got %d", method, w.Code)
		}
		if got := w.Header().Get("Allow"); got != "POST" {
			t.Errorf("%s: Allow = %q, want POST", method, got)
		}
		if env := mcpDecodeEnvelope(t, w); env.Error == nil || env.Error.Code != -32600 {
			t.Errorf("%s: expected -32600, got %+v", method, env.Error)
		}
	}
}

// TestMCP_RouteRegistration checks that /api/mcp is reachable through the full
// route table without a session or CSRF token, and that non-POST methods reach
// the handler (405 JSON-RPC) rather than chi's plain-text 405 or the setup
// redirect.
func TestMCP_RouteRegistration(t *testing.T) {
	fx := newMCPTestFixture(t)
	r := chi.NewRouter()
	fx.handler.RegisterRoutes(r)

	req := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+mcpTestToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /api/mcp through router: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if env := mcpDecodeEnvelope(t, w); env.Error != nil {
		t.Fatalf("POST /api/mcp through router: RPC error %+v", env.Error)
	}

	// Without the MCP token the same route is 401, never a login redirect.
	req = httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("POST /api/mcp without token through router: expected 401, got %d", w.Code)
	}

	// GET reaches the handler and returns the JSON-RPC 405.
	req = httptest.NewRequest(http.MethodGet, "/api/mcp", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/mcp through router: expected 405, got %d", w.Code)
	}
	if got := w.Header().Get("Allow"); got != "POST" {
		t.Errorf("GET /api/mcp through router: Allow = %q, want POST", got)
	}
}

// ── Write tools ──────────────────────────────────────────────────────────

func mcpEnableWrites(t *testing.T) {
	t.Helper()
	t.Setenv("MCP_WRITES", "enabled")
}

func mcpToolNames(t *testing.T, h *Handler) map[string]bool {
	t.Helper()
	w := mcpPost(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("tools/list: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	env := mcpDecodeEnvelope(t, w)
	if env.Error != nil {
		t.Fatalf("tools/list RPC error: %+v", env.Error)
	}
	var list struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(env.Result, &list); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	names := make(map[string]bool, len(list.Tools))
	for _, tool := range list.Tools {
		names[tool.Name] = true
		if tool.Description == "" {
			t.Errorf("tool %s has empty description", tool.Name)
		}
		if tool.InputSchema["type"] != "object" {
			t.Errorf("tool %s schema type = %v, want object", tool.Name, tool.InputSchema["type"])
		}
		if tool.InputSchema["additionalProperties"] != false {
			t.Errorf("tool %s schema must reject additional properties", tool.Name)
		}
	}
	return names
}

func mcpWantWriteTools() []string {
	return []string{
		"create_person", "update_person", "delete_person",
		"create_event", "update_event", "delete_event",
		"add_person_tag", "remove_person_tag",
		"add_relationship", "remove_relationship",
		"create_person_note", "delete_person_note",
		"create_gift_idea", "update_gift_idea", "set_gift_idea_status", "delete_gift_idea",
		"create_recurring_rule", "delete_recurring_rule",
		"create_group", "delete_group", "set_group_members", "add_group_member", "remove_group_member",
		"create_share_link", "register_device", "unregister_device",
		"set_eink_mode", "set_locale", "update_notification_settings",
	}
}

func mcpExpectError(t *testing.T, h *Handler, tool string, args any, contains ...string) {
	t.Helper()
	_, isErr, text := mcpCallTool(t, h, tool, args)
	if !isErr {
		t.Fatalf("%s(%v): expected tool error, got success: %s", tool, args, text)
	}
	for _, want := range contains {
		if !strings.Contains(strings.ToLower(text), strings.ToLower(want)) {
			t.Errorf("%s error = %q, want it to contain %q", tool, text, want)
		}
	}
}

func TestMCP_WriteGate(t *testing.T) {
	fx := newMCPTestFixture(t)
	readTools := []string{
		"list_upcoming_events", "list_events_in_range", "get_person", "search_people",
		"list_upcoming_birthdays", "list_gift_ideas", "list_groups", "list_recurring_rules",
	}

	// Falsey/unset values keep the tool list read-only and deny write calls.
	for _, value := range []string{"", "0", "false", "no", "off", "random"} {
		t.Setenv("MCP_WRITES", value)
		names := mcpToolNames(t, fx.handler)
		if len(names) != len(readTools) {
			t.Errorf("MCP_WRITES=%q: tools/list len = %d, want %d", value, len(names), len(readTools))
		}
		for _, name := range readTools {
			if !names[name] {
				t.Errorf("MCP_WRITES=%q: read tool %s missing", value, name)
			}
		}
		for _, name := range mcpWantWriteTools() {
			if names[name] {
				t.Errorf("MCP_WRITES=%q: write tool %s must be hidden", value, name)
			}
		}
		mcpExpectError(t, fx.handler, "create_person", map[string]any{"name": "Should Not Exist"}, "disabled", "MCP_WRITES")
		mcpExpectError(t, fx.handler, "create_group", map[string]any{"name": "Nope"}, "disabled", "MCP_WRITES")
	}

	// Truthy values expose every write tool alongside the reads.
	for _, value := range []string{"1", "true", "TRUE", "yes", "enabled", "Enabled"} {
		t.Setenv("MCP_WRITES", value)
		names := mcpToolNames(t, fx.handler)
		if len(names) != len(readTools)+len(mcpWantWriteTools()) {
			t.Errorf("MCP_WRITES=%q: tools/list len = %d, want %d", value, len(names), len(readTools)+len(mcpWantWriteTools()))
		}
		for _, name := range append(readTools, mcpWantWriteTools()...) {
			if !names[name] {
				t.Errorf("MCP_WRITES=%q: tool %s missing from tools/list", value, name)
			}
		}
	}

	// Read tools still work while writes are enabled.
	mcpEnableWrites(t)
	out, isErr, text := mcpCallTool(t, fx.handler, "list_groups", map[string]any{})
	if isErr || mcpNum(out["total_matched"]) != 1 {
		t.Fatalf("list_groups with writes enabled: isErr=%v text=%s out=%v", isErr, text, out)
	}

	// A fresh fixture with writes disabled never persisted the denied calls.
	people, err := fx.handler.people.List(context.Background())
	if err != nil {
		t.Fatalf("list people: %v", err)
	}
	if len(people) != 2 {
		t.Fatalf("write attempts while disabled must not persist: got %d people, want 2", len(people))
	}
}

func TestMCP_WritePeople(t *testing.T) {
	fx := newMCPTestFixture(t)
	mcpEnableWrites(t)
	ctx := context.Background()

	// Create with structured name parts, groups, tags and opt-out.
	out, isErr, text := mcpCallTool(t, fx.handler, "create_person", map[string]any{
		"first_name":       "Carol",
		"middle_name":      "Ann",
		"last_name":        "Diaz",
		"notes":            "Met at work",
		"groups":           []int{fx.group.ID},
		"tags":             []string{"Friend", "vip"},
		"notify_birthdays": false,
	})
	if isErr {
		t.Fatalf("create_person: %s", text)
	}
	person := out["person"].(map[string]any)
	carolID := mcpNum(person["id"])
	if carolID <= 0 {
		t.Fatalf("create_person returned invalid id: %v", person)
	}
	if person["name"] != "Carol Ann Diaz" || person["first_name"] != "Carol" || person["middle_name"] != "Ann" || person["last_name"] != "Diaz" {
		t.Errorf("unexpected created person payload: %v", person)
	}
	if person["notes"] != "Met at work" || person["notify_birthdays"] != false {
		t.Errorf("unexpected notes/notify: %v", person)
	}
	groups := person["groups"].([]any)
	if len(groups) != 1 || groups[0] != "Family" {
		t.Errorf("created person groups = %v, want [Family]", groups)
	}
	tags := person["tags"].([]any)
	if len(tags) != 2 || tags[0] != "friend" || tags[1] != "vip" {
		t.Errorf("created person tags = %v, want [friend vip]", tags)
	}
	stored, err := fx.handler.people.Get(ctx, carolID)
	if err != nil {
		t.Fatalf("load created person: %v", err)
	}
	if stored.Notes != "Met at work" || stored.NotifyBirthdays {
		t.Errorf("stored person = %+v", stored)
	}
	if stored.FirstName == nil || *stored.FirstName != "Carol" || stored.MiddleName == nil || *stored.MiddleName != "Ann" || stored.LastName == nil || *stored.LastName != "Diaz" {
		t.Errorf("stored structured name fields = %v/%v/%v", stored.FirstName, stored.MiddleName, stored.LastName)
	}

	// Duplicate display name -> conflict, nothing created.
	mcpExpectError(t, fx.handler, "create_person", map[string]any{"name": "Alice Smith"}, "conflict", "already exists")
	for _, args := range []map[string]any{
		{},
		{"name": "   "},
		{"name": "X", "groups": []int{99999}},
		{"name": "X", "groups": []int{0}},
		{"name": "X", "tags": []string{"Bad Tag!"}},
		{"name": "X", "bogus": true},
	} {
		_, isErr, _ := mcpCallTool(t, fx.handler, "create_person", args)
		if !isErr {
			t.Errorf("create_person(%v): expected validation error", args)
		}
	}

	// Partial update: notes only keeps the name and other fields.
	out, isErr, text = mcpCallTool(t, fx.handler, "update_person", map[string]any{"id": carolID, "notes": "Updated notes"})
	if isErr {
		t.Fatalf("update_person notes: %s", text)
	}
	person = out["person"].(map[string]any)
	if person["name"] != "Carol Ann Diaz" || person["notes"] != "Updated notes" {
		t.Errorf("partial notes update changed unexpected fields: %v", person)
	}
	// Tags replace the whole set when provided; groups empty clears membership.
	out, isErr, text = mcpCallTool(t, fx.handler, "update_person", map[string]any{
		"id":               carolID,
		"tags":             []string{"family"},
		"groups":           []int{},
		"notify_birthdays": true,
	})
	if isErr {
		t.Fatalf("update_person tags/groups: %s", text)
	}
	person = out["person"].(map[string]any)
	if tgs := person["tags"].([]any); len(tgs) != 1 || tgs[0] != "family" {
		t.Errorf("tags replace = %v, want [family]", person["tags"])
	}
	if grps := person["groups"].([]any); len(grps) != 0 {
		t.Errorf("groups replace empty = %v, want []", person["groups"])
	}
	if person["notify_birthdays"] != true {
		t.Errorf("notify_birthdays = %v, want true", person["notify_birthdays"])
	}
	// Name-only update changes the display name.
	out, isErr, text = mcpCallTool(t, fx.handler, "update_person", map[string]any{"id": carolID, "name": "Carol Jones"})
	if isErr || out["person"].(map[string]any)["name"] != "Carol Jones" {
		t.Fatalf("name update: isErr=%v text=%s out=%v", isErr, text, out)
	}
	mcpExpectError(t, fx.handler, "update_person", map[string]any{"id": carolID, "name": "Bob Jones"}, "conflict", "already exists")
	mcpExpectError(t, fx.handler, "update_person", map[string]any{"id": 999999, "notes": "nope"}, "not found")
	mcpExpectError(t, fx.handler, "update_person", map[string]any{"id": carolID}, "no fields")
	mcpExpectError(t, fx.handler, "update_person", map[string]any{"id": carolID, "bogus": 1}, "invalid tool arguments")

	// Cascade: attach an event, gift idea, note and relationship, then delete.
	if _, err := fx.handler.events.CreateForPerson(ctx, carolID, "anniversary", time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), "Anniv"); err != nil {
		t.Fatalf("seed event: %v", err)
	}
	if _, err := fx.handler.giftIdeas.Create(ctx, carolID, "Mug", "", nil, ""); err != nil {
		t.Fatalf("seed gift: %v", err)
	}
	if _, err := fx.handler.personNotes.Create(ctx, carolID, "note", time.Now()); err != nil {
		t.Fatalf("seed note: %v", err)
	}
	if _, err := fx.handler.relationships.Add(ctx, carolID, fx.bob.ID, "partner", ""); err != nil {
		t.Fatalf("seed relationship: %v", err)
	}
	out, isErr, text = mcpCallTool(t, fx.handler, "delete_person", map[string]any{"id": carolID})
	if isErr || out["deleted"] != true {
		t.Fatalf("delete_person: isErr=%v text=%s", isErr, text)
	}
	if _, err := fx.handler.people.Get(ctx, carolID); !ent.IsNotFound(err) {
		t.Errorf("deleted person still loads: err=%v", err)
	}
	if evs, _ := fx.handler.events.ListByPerson(ctx, carolID); len(evs) != 0 {
		t.Errorf("cascade left events: %v", evs)
	}
	if gifts, _ := fx.handler.giftIdeas.ListByPerson(ctx, carolID); len(gifts) != 0 {
		t.Errorf("cascade left gift ideas: %v", gifts)
	}
	if notes, _ := fx.handler.personNotes.ListByPerson(ctx, carolID); len(notes) != 0 {
		t.Errorf("cascade left notes: %v", notes)
	}
	if rels, _ := fx.handler.relationships.ListForPerson(ctx, fx.bob.ID); len(rels) != 0 {
		t.Errorf("cascade left relationships: %v", rels)
	}
	mcpExpectError(t, fx.handler, "delete_person", map[string]any{"id": 999999}, "not found")
}

func TestMCP_WriteEvents(t *testing.T) {
	fx := newMCPTestFixture(t)
	mcpEnableWrites(t)
	ctx := context.Background()

	out, isErr, text := mcpCallTool(t, fx.handler, "create_event", map[string]any{
		"person_id":   fx.bob.ID,
		"type":        "anniversary",
		"date":        "2020-05-10",
		"description": "Wedding anniversary",
		"notes":       "Gift: flowers",
		"frequency":   "annual",
	})
	if isErr {
		t.Fatalf("create_event: %s", text)
	}
	ev := out["event"].(map[string]any)
	evID := mcpNum(ev["id"])
	if evID <= 0 || ev["type"] != "anniversary" || ev["date"] != "2020-05-10" || ev["description"] != "Wedding anniversary" || ev["notes"] != "Gift: flowers" || ev["frequency"] != "annual" {
		t.Errorf("unexpected created event payload: %v", ev)
	}
	stored, err := fx.handler.events.Get(ctx, evID)
	if err != nil || stored.Notes != "Gift: flowers" {
		t.Errorf("stored event = %+v err=%v", stored, err)
	}

	// Lunar calendar fields are validated and stored.
	out, isErr, text = mcpCallTool(t, fx.handler, "create_event", map[string]any{
		"person_id":       fx.bob.ID,
		"type":            "holiday",
		"date":            "2024-09-17",
		"calendar_system": "lunar",
		"lunar_month":     8,
		"lunar_day":       15,
		"description":     "Mid-Autumn",
	})
	if isErr {
		t.Fatalf("create_event lunar: %s", text)
	}
	lunarID := mcpNum(out["event"].(map[string]any)["id"])
	lunar, _ := fx.handler.events.Get(ctx, lunarID)
	if lunar == nil || lunar.CalendarSystem != "lunar" || lunar.LunarMonth == nil || *lunar.LunarMonth != 8 || lunar.LunarDay == nil || *lunar.LunarDay != 15 {
		t.Errorf("stored lunar event = %+v", lunar)
	}

	for _, args := range []map[string]any{
		{"type": "birthday", "date": "2020-01-01"},
		{"person_id": 999999, "type": "birthday", "date": "2020-01-01"},
		{"person_id": fx.bob.ID, "date": "2020-01-01"},
		{"person_id": fx.bob.ID, "type": "birthday"},
		{"person_id": fx.bob.ID, "type": "birthday", "date": "not-a-date"},
		{"person_id": fx.bob.ID, "type": "birthday", "date": "2020-01-01", "frequency": "every_n", "interval": 500},
		{"person_id": fx.bob.ID, "type": "birthday", "date": "2020-01-01", "end_date": "2019-01-01"},
		{"person_id": fx.bob.ID, "type": "birthday", "date": "2020-01-01", "calendar_system": "lunar", "lunar_month": 13, "lunar_day": 1},
		{"person_id": fx.bob.ID, "type": "birthday", "date": "2020-01-01", "bogus": true},
	} {
		_, isErr, _ := mcpCallTool(t, fx.handler, "create_event", args)
		if !isErr {
			t.Errorf("create_event(%v): expected validation error", args)
		}
	}

	// Partial update keeps omitted fields and revalidates the merged result.
	out, isErr, text = mcpCallTool(t, fx.handler, "update_event", map[string]any{"id": evID, "description": "Updated anniversary"})
	if isErr {
		t.Fatalf("update_event: %s", text)
	}
	upd := out["event"].(map[string]any)
	if upd["description"] != "Updated anniversary" || upd["date"] != "2020-05-10" || upd["notes"] != "Gift: flowers" || upd["type"] != "anniversary" {
		t.Errorf("partial event update = %v", upd)
	}
	mcpExpectError(t, fx.handler, "update_event", map[string]any{"id": evID, "frequency": "bogus"}, "frequency")
	mcpExpectError(t, fx.handler, "update_event", map[string]any{"id": evID, "end_date": "2019-01-01"}, "end_date")
	mcpExpectError(t, fx.handler, "update_event", map[string]any{"id": 999999, "description": "x"}, "not found")
	mcpExpectError(t, fx.handler, "update_event", map[string]any{"id": evID, "person_id": fx.alice.ID}, "invalid tool arguments")

	out, isErr, text = mcpCallTool(t, fx.handler, "delete_event", map[string]any{"id": evID})
	if isErr || out["deleted"] != true {
		t.Fatalf("delete_event: isErr=%v text=%s", isErr, text)
	}
	if _, err := fx.handler.events.Get(ctx, evID); !ent.IsNotFound(err) {
		t.Errorf("deleted event still loads: err=%v", err)
	}
	mcpExpectError(t, fx.handler, "delete_event", map[string]any{"id": evID}, "not found")
}

func TestMCP_WriteTagsRelationshipsNotes(t *testing.T) {
	fx := newMCPTestFixture(t)
	mcpEnableWrites(t)
	ctx := context.Background()

	// Tags.
	out, isErr, text := mcpCallTool(t, fx.handler, "add_person_tag", map[string]any{"person_id": fx.bob.ID, "tag": "Work"})
	if isErr {
		t.Fatalf("add_person_tag: %s", text)
	}
	if tags := out["tags"].([]any); len(tags) != 1 || tags[0] != "work" {
		t.Errorf("add_person_tag tags = %v, want [work]", tags)
	}
	mcpExpectError(t, fx.handler, "add_person_tag", map[string]any{"person_id": fx.bob.ID, "tag": "Bad Tag"}, "invalid tag")
	mcpExpectError(t, fx.handler, "add_person_tag", map[string]any{"person_id": 999999, "tag": "work"}, "not found")
	out, isErr, text = mcpCallTool(t, fx.handler, "remove_person_tag", map[string]any{"person_id": fx.bob.ID, "tag": "work"})
	if isErr {
		t.Fatalf("remove_person_tag: %s", text)
	}
	if tags := out["tags"].([]any); len(tags) != 0 {
		t.Errorf("remove_person_tag tags = %v, want []", tags)
	}
	mcpExpectError(t, fx.handler, "remove_person_tag", map[string]any{"person_id": fx.bob.ID, "tag": "missing"}, "not found")

	// Relationships.
	out, isErr, text = mcpCallTool(t, fx.handler, "add_relationship", map[string]any{
		"person_id": fx.alice.ID, "to_id": fx.bob.ID, "type": "partner", "label": " spouse ",
	})
	if isErr {
		t.Fatalf("add_relationship: %s", text)
	}
	rel := out["relationship"].(map[string]any)
	relID := mcpNum(rel["id"])
	if relID <= 0 || rel["from_id"] != float64(fx.alice.ID) || rel["to_id"] != float64(fx.bob.ID) || rel["type"] != "partner" || rel["label"] != "spouse" {
		t.Errorf("unexpected relationship payload: %v", rel)
	}
	mcpExpectError(t, fx.handler, "add_relationship", map[string]any{"person_id": fx.bob.ID, "to_id": fx.alice.ID, "type": "partner"}, "already exists")
	mcpExpectError(t, fx.handler, "add_relationship", map[string]any{"person_id": fx.alice.ID, "to_id": fx.alice.ID, "type": "sibling"}, "themselves")
	mcpExpectError(t, fx.handler, "add_relationship", map[string]any{"person_id": fx.alice.ID, "to_id": fx.bob.ID, "type": "enemy"}, "type must be")
	mcpExpectError(t, fx.handler, "add_relationship", map[string]any{"person_id": fx.alice.ID, "to_id": fx.bob.ID, "type": "custom", "label": strings.Repeat("x", 51)}, "50 characters")
	mcpExpectError(t, fx.handler, "add_relationship", map[string]any{"person_id": fx.alice.ID, "to_id": 999999, "type": "custom"}, "not found")
	// Parent loop guard.
	if _, isErr, text := mcpCallTool(t, fx.handler, "add_relationship", map[string]any{"person_id": fx.alice.ID, "to_id": fx.bob.ID, "type": "parent"}); isErr {
		t.Fatalf("add parent: %s", text)
	}
	mcpExpectError(t, fx.handler, "add_relationship", map[string]any{"person_id": fx.bob.ID, "to_id": fx.alice.ID, "type": "parent"}, "opposite direction")
	out, isErr, text = mcpCallTool(t, fx.handler, "remove_relationship", map[string]any{"id": relID})
	if isErr || out["deleted"] != true {
		t.Fatalf("remove_relationship: isErr=%v text=%s", isErr, text)
	}
	mcpExpectError(t, fx.handler, "remove_relationship", map[string]any{"id": relID}, "not found")

	// Person notes.
	out, isErr, text = mcpCallTool(t, fx.handler, "create_person_note", map[string]any{
		"person_id": fx.bob.ID, "note": "  Called about the trip  ", "note_date": "2024-01-02",
	})
	if isErr {
		t.Fatalf("create_person_note: %s", text)
	}
	note := out["note"].(map[string]any)
	noteID := mcpNum(note["id"])
	if noteID <= 0 || note["note"] != "Called about the trip" || note["note_date"] != "2024-01-02" {
		t.Errorf("unexpected note payload: %v", note)
	}
	mcpExpectError(t, fx.handler, "create_person_note", map[string]any{"person_id": fx.bob.ID, "note": "   "}, "note is required")
	mcpExpectError(t, fx.handler, "create_person_note", map[string]any{"person_id": fx.bob.ID, "note": "x", "note_date": "01-02-2024"}, "note_date")
	mcpExpectError(t, fx.handler, "create_person_note", map[string]any{"person_id": 999999, "note": "x"}, "not found")
	// Wrong person cannot delete the note.
	mcpExpectError(t, fx.handler, "delete_person_note", map[string]any{"person_id": fx.alice.ID, "note_id": noteID}, "not found")
	out, isErr, text = mcpCallTool(t, fx.handler, "delete_person_note", map[string]any{"person_id": fx.bob.ID, "note_id": noteID})
	if isErr || out["deleted"] != true {
		t.Fatalf("delete_person_note: isErr=%v text=%s", isErr, text)
	}
	if notes, _ := fx.handler.personNotes.ListByPerson(ctx, fx.bob.ID); len(notes) != 0 {
		t.Errorf("note still exists: %v", notes)
	}
	mcpExpectError(t, fx.handler, "delete_person_note", map[string]any{"person_id": fx.bob.ID, "note_id": noteID}, "not found")
}

func TestMCP_WriteGiftIdeas(t *testing.T) {
	fx := newMCPTestFixture(t)
	mcpEnableWrites(t)
	ctx := context.Background()

	out, isErr, text := mcpCallTool(t, fx.handler, "create_gift_idea", map[string]any{
		"person_id": fx.bob.ID, "title": "Chess set", "notes": "Wooden", "price_cents": 5000,
		"url": "https://example.com/chess", "status": "purchased",
	})
	if isErr {
		t.Fatalf("create_gift_idea: %s", text)
	}
	gift := out["gift_idea"].(map[string]any)
	giftID := mcpNum(gift["id"])
	if giftID <= 0 || gift["title"] != "Chess set" || gift["status"] != "purchased" || mcpNum(gift["price_cents"]) != 5000 || gift["url"] != "https://example.com/chess" || mcpNum(gift["person_id"]) != fx.bob.ID {
		t.Errorf("unexpected gift payload: %v", gift)
	}
	stored, err := fx.handler.giftIdeas.Get(ctx, giftID)
	if err != nil || string(stored.Status) != "purchased" || stored.PurchasedAt == nil {
		t.Errorf("stored gift = %+v err=%v", stored, err)
	}
	for _, args := range []map[string]any{
		{"person_id": fx.bob.ID, "title": " "},
		{"person_id": fx.bob.ID, "title": "x", "url": "ftp://example.com"},
		{"person_id": fx.bob.ID, "title": "x", "price_cents": -1},
		{"person_id": fx.bob.ID, "title": "x", "status": "lost"},
		{"person_id": 999999, "title": "x"},
		{"person_id": fx.bob.ID, "title": "x", "bogus": 1},
	} {
		_, isErr, _ := mcpCallTool(t, fx.handler, "create_gift_idea", args)
		if !isErr {
			t.Errorf("create_gift_idea(%v): expected error", args)
		}
	}

	// Partial update keeps omitted fields, clear_price clears price.
	out, isErr, text = mcpCallTool(t, fx.handler, "update_gift_idea", map[string]any{"id": giftID, "title": "Chess set deluxe"})
	if isErr {
		t.Fatalf("update_gift_idea: %s", text)
	}
	gift = out["gift_idea"].(map[string]any)
	if gift["title"] != "Chess set deluxe" || gift["notes"] != "Wooden" || mcpNum(gift["price_cents"]) != 5000 || gift["status"] != "purchased" {
		t.Errorf("partial gift update = %v", gift)
	}
	out, isErr, text = mcpCallTool(t, fx.handler, "update_gift_idea", map[string]any{"id": giftID, "clear_price": true})
	if isErr || out["gift_idea"].(map[string]any)["price_cents"] != nil {
		t.Fatalf("clear price: isErr=%v text=%s out=%v", isErr, text, out)
	}
	mcpExpectError(t, fx.handler, "update_gift_idea", map[string]any{"id": giftID, "url": "not-a-url"}, "url")
	mcpExpectError(t, fx.handler, "update_gift_idea", map[string]any{"id": 999999, "title": "x"}, "not found")
	mcpExpectError(t, fx.handler, "update_gift_idea", map[string]any{"id": giftID}, "no fields")

	out, isErr, text = mcpCallTool(t, fx.handler, "set_gift_idea_status", map[string]any{"id": giftID, "status": "given"})
	if isErr || out["gift_idea"].(map[string]any)["status"] != "given" {
		t.Fatalf("set_gift_idea_status: isErr=%v text=%s out=%v", isErr, text, out)
	}
	mcpExpectError(t, fx.handler, "set_gift_idea_status", map[string]any{"id": giftID, "status": "bogus"}, "status")
	mcpExpectError(t, fx.handler, "set_gift_idea_status", map[string]any{"id": 999999, "status": "idea"}, "not found")

	// A user may not edit gift ideas on their own linked profile.
	if _, err := fx.client.User.UpdateOneID(fx.user1.ID).SetLinkedPersonID(fx.bob.ID).Save(ctx); err != nil {
		t.Fatalf("link person: %v", err)
	}
	mcpExpectError(t, fx.handler, "update_gift_idea", map[string]any{"id": giftID, "title": "Nope"}, "own linked profile")
	mcpExpectError(t, fx.handler, "set_gift_idea_status", map[string]any{"id": giftID, "status": "idea"}, "own linked profile")
	if _, err := fx.client.User.UpdateOneID(fx.user1.ID).ClearLinkedPerson().Save(ctx); err != nil {
		t.Fatalf("unlink person: %v", err)
	}

	out, isErr, text = mcpCallTool(t, fx.handler, "delete_gift_idea", map[string]any{"id": giftID})
	if isErr || out["deleted"] != true {
		t.Fatalf("delete_gift_idea: isErr=%v text=%s", isErr, text)
	}
	if _, err := fx.handler.giftIdeas.Get(ctx, giftID); !ent.IsNotFound(err) {
		t.Errorf("deleted gift still loads: err=%v", err)
	}
	mcpExpectError(t, fx.handler, "delete_gift_idea", map[string]any{"id": giftID}, "not found")
}

func TestMCP_WriteRecurringRules(t *testing.T) {
	fx := newMCPTestFixture(t)
	mcpEnableWrites(t)
	ctx := context.Background()

	out, isErr, text := mcpCallTool(t, fx.handler, "create_recurring_rule", map[string]any{
		"name": "Mothers Day", "pattern_type": "nth_weekday", "month": 5, "nth": 2, "weekday": 0,
	})
	if isErr {
		t.Fatalf("create_recurring_rule: %s", text)
	}
	rule := out["rule"].(map[string]any)
	ruleID := mcpNum(rule["id"])
	if ruleID <= 0 || rule["name"] != "Mothers Day" || rule["rule_kind"] != "nth_weekday" || mcpNum(rule["rule_ordinal"]) != 2 || mcpNum(rule["rule_weekday"]) != 0 {
		t.Errorf("unexpected rule payload: %v", rule)
	}
	ev, err := fx.handler.events.Get(ctx, ruleID)
	if err != nil {
		t.Fatalf("load rule event: %v", err)
	}
	if ev.Type != "holiday" || ev.Description != "Mothers Day" || ev.RuleKind != "nth_weekday" || ev.RuleOrdinal == nil || *ev.RuleOrdinal != 2 || ev.RuleWeekday == nil || *ev.RuleWeekday != 0 || ev.Frequency != "annual" || ev.CalendarSystem != "gregorian" {
		t.Errorf("stored rule event = %+v", ev)
	}

	// last_weekday, fixed and Easter-based rules validate and persist.
	for _, args := range []map[string]any{
		{"name": "Last Friday", "pattern_type": "last_weekday", "month": 11, "weekday": 5},
		{"name": "Christmas", "pattern_type": "fixed", "month": 12, "day": 25},
		{"name": "Easter", "pattern_type": "easter_sunday"},
	} {
		if _, isErr, text := mcpCallTool(t, fx.handler, "create_recurring_rule", args); isErr {
			t.Errorf("create_recurring_rule(%v): %s", args, text)
		}
	}
	for _, args := range []map[string]any{
		{"name": "", "pattern_type": "fixed", "month": 1, "day": 1},
		{"name": "X", "pattern_type": "nth_weekday", "month": 5, "nth": 6, "weekday": 0},
		{"name": "X", "pattern_type": "nth_weekday", "month": 5, "nth": 1},
		{"name": "X", "pattern_type": "fixed", "month": 13, "day": 1},
		{"name": "X", "pattern_type": "fixed", "month": 1, "day": 32},
		{"name": "X", "pattern_type": "unknown"},
		{"name": "X", "pattern_type": "fixed", "month": 1, "day": 1, "bogus": true},
	} {
		_, isErr, _ := mcpCallTool(t, fx.handler, "create_recurring_rule", args)
		if !isErr {
			t.Errorf("create_recurring_rule(%v): expected validation error", args)
		}
	}

	// Delete the created rule-backed event.
	out, isErr, text = mcpCallTool(t, fx.handler, "delete_recurring_rule", map[string]any{"id": ruleID})
	if isErr || out["deleted"] != true || out["rule_ref"] != "event" {
		t.Fatalf("delete_recurring_rule event: isErr=%v text=%s out=%v", isErr, text, out)
	}
	if _, err := fx.handler.events.Get(ctx, ruleID); !ent.IsNotFound(err) {
		t.Errorf("deleted rule event still loads: err=%v", err)
	}

	// A legacy rule row (what list_recurring_rules reads) is also deletable.
	out, isErr, text = mcpCallTool(t, fx.handler, "delete_recurring_rule", map[string]any{"id": fx.rule.ID})
	if isErr || out["rule_ref"] != "legacy_rule" {
		t.Fatalf("delete_recurring_rule legacy: isErr=%v text=%s out=%v", isErr, text, out)
	}
	if _, err := fx.handler.recurringRules.Get(ctx, fx.rule.ID); !ent.IsNotFound(err) {
		t.Errorf("legacy rule still loads: err=%v", err)
	}

	// Ordinary events are never deleted through the recurring-rule tool.
	bobEv, err := fx.handler.events.CreateForPerson(ctx, fx.bob.ID, "birthday", time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC), "Bob")
	if err != nil {
		t.Fatalf("seed ordinary event: %v", err)
	}
	mcpExpectError(t, fx.handler, "delete_recurring_rule", map[string]any{"id": bobEv.ID}, "not a recurring rule")
	if _, err := fx.handler.events.Get(ctx, bobEv.ID); err != nil {
		t.Errorf("ordinary event must remain after refused delete: %v", err)
	}
	mcpExpectError(t, fx.handler, "delete_recurring_rule", map[string]any{"id": 999999}, "not found")
}

func TestMCP_WriteGroupsAdmin(t *testing.T) {
	fx := newMCPTestFixture(t)
	mcpEnableWrites(t)
	ctx := context.Background()

	// Default resolved user is alice (admin).
	out, isErr, text := mcpCallTool(t, fx.handler, "create_group", map[string]any{"name": "Friends", "description": "Old friends"})
	if isErr {
		t.Fatalf("create_group: %s", text)
	}
	group := out["group"].(map[string]any)
	groupID := mcpNum(group["id"])
	if groupID <= 0 || group["name"] != "Friends" || group["description"] != "Old friends" || mcpNum(group["member_count"]) != 0 {
		t.Errorf("unexpected group payload: %v", group)
	}
	mcpExpectError(t, fx.handler, "create_group", map[string]any{"name": "Friends"}, "conflict", "already exists")
	mcpExpectError(t, fx.handler, "create_group", map[string]any{"name": "  "}, "name is required")
	mcpExpectError(t, fx.handler, "create_group", map[string]any{"name": "X", "bogus": true}, "invalid tool arguments")

	out, isErr, text = mcpCallTool(t, fx.handler, "add_group_member", map[string]any{"group_id": groupID, "person_id": fx.bob.ID})
	if isErr || mcpNum(out["group"].(map[string]any)["member_count"]) != 1 {
		t.Fatalf("add_group_member: isErr=%v text=%s out=%v", isErr, text, out)
	}
	out, isErr, text = mcpCallTool(t, fx.handler, "set_group_members", map[string]any{"group_id": groupID, "person_ids": []int{fx.alice.ID, fx.bob.ID, fx.alice.ID}})
	if isErr {
		t.Fatalf("set_group_members: %s", text)
	}
	g := out["group"].(map[string]any)
	if mcpNum(g["member_count"]) != 2 {
		t.Errorf("set_group_members member_count = %v, want 2", g["member_count"])
	}
	mcpExpectError(t, fx.handler, "set_group_members", map[string]any{"group_id": groupID}, "person_ids")
	mcpExpectError(t, fx.handler, "set_group_members", map[string]any{"group_id": groupID, "person_ids": []int{999999}}, "not found")
	mcpExpectError(t, fx.handler, "set_group_members", map[string]any{"group_id": 999999, "person_ids": []int{}}, "not found")
	out, isErr, text = mcpCallTool(t, fx.handler, "remove_group_member", map[string]any{"group_id": groupID, "person_id": fx.bob.ID})
	if isErr || mcpNum(out["group"].(map[string]any)["member_count"]) != 1 {
		t.Fatalf("remove_group_member: isErr=%v text=%s out=%v", isErr, text, out)
	}
	mcpExpectError(t, fx.handler, "remove_group_member", map[string]any{"group_id": groupID, "person_id": fx.bob.ID}, "not a member")
	out, isErr, text = mcpCallTool(t, fx.handler, "set_group_members", map[string]any{"group_id": groupID, "person_ids": []int{}})
	if isErr || mcpNum(out["group"].(map[string]any)["member_count"]) != 0 {
		t.Fatalf("clear group members: isErr=%v text=%s", isErr, text)
	}
	out, isErr, text = mcpCallTool(t, fx.handler, "delete_group", map[string]any{"id": groupID})
	if isErr || out["deleted"] != true {
		t.Fatalf("delete_group: isErr=%v text=%s", isErr, text)
	}
	if _, err := fx.handler.groups.GetByID(ctx, groupID); !ent.IsNotFound(err) {
		t.Errorf("deleted group still loads: err=%v", err)
	}
	mcpExpectError(t, fx.handler, "delete_group", map[string]any{"id": groupID}, "not found")

	// Non-admin (bob) is denied every group tool before validation runs, and
	// no group is created or deleted.
	t.Setenv("MCP_USER_ID", strconv.Itoa(fx.user2.ID))
	adminTools := []string{
		"create_group", "delete_group", "set_group_members", "add_group_member", "remove_group_member",
	}
	for _, tool := range adminTools {
		mcpExpectError(t, fx.handler, tool, map[string]any{}, "forbidden", "admin")
	}
	mcpExpectError(t, fx.handler, "create_group", map[string]any{"name": "Not Created"}, "forbidden", "admin")
	groups, _ := fx.handler.groups.List(ctx)
	if len(groups) != 1 || groups[0].Name != "Family" {
		t.Errorf("non-admin group calls must not persist: %v", groups)
	}
	// Non-admin can still use the shared address-book write tools.
	if _, isErr, text := mcpCallTool(t, fx.handler, "create_person", map[string]any{"name": "Bob Friend"}); isErr {
		t.Errorf("non-admin create_person should work: %s", text)
	}
}

func TestMCP_WriteShareLinks(t *testing.T) {
	fx := newMCPTestFixture(t)
	mcpEnableWrites(t)
	fx.handler.cfg.ICalFeedKey = "share-signing-secret-value"
	fx.handler.cfg.AppURL = "https://datey.example"
	ctx := context.Background()

	out, isErr, text := mcpCallTool(t, fx.handler, "create_share_link", map[string]any{
		"kind": "person", "id": fx.alice.ID, "days": 7,
	})
	if isErr {
		t.Fatalf("create_share_link: %s", text)
	}
	url, _ := out["url"].(string)
	if !strings.HasPrefix(url, "https://datey.example/s/") {
		t.Fatalf("share url = %q, want APP_URL prefix", url)
	}
	if strings.Contains(text, "share-signing-secret-value") {
		t.Errorf("share response leaked the signing secret: %s", text)
	}
	token := strings.TrimPrefix(url, "https://datey.example/s/")
	payload, err := sharedlink.NewSigner([]byte("share-signing-secret-value")).Parse(token, time.Now())
	if err != nil {
		t.Fatalf("parse share token: %v", err)
	}
	if payload.Kind != sharedlink.KindPerson || payload.ID != fx.alice.ID {
		t.Errorf("share payload = %+v, want person %d", payload, fx.alice.ID)
	}
	if payload.Expires.After(time.Now().Add(7*24*time.Hour + time.Minute)) {
		t.Errorf("share expiry too far: %v", payload.Expires)
	}
	// Group share links work too.
	out, isErr, text = mcpCallTool(t, fx.handler, "create_share_link", map[string]any{"kind": "group", "id": fx.group.ID})
	if isErr || !strings.HasPrefix(out["url"].(string), "https://datey.example/s/") {
		t.Fatalf("group share link: isErr=%v text=%s out=%v", isErr, text, out)
	}
	mcpExpectError(t, fx.handler, "create_share_link", map[string]any{"kind": "event", "id": fx.alice.ID}, "kind")
	mcpExpectError(t, fx.handler, "create_share_link", map[string]any{"kind": "person", "id": 999999}, "not found")
	mcpExpectError(t, fx.handler, "create_share_link", map[string]any{"kind": "group", "id": 999999}, "not found")

	// No signing key configured -> clear error, no token.
	fx.handler.cfg.ICalFeedKey = ""
	fx.handler.cfg.AppURL = ""
	mcpExpectError(t, fx.handler, "create_share_link", map[string]any{"kind": "person", "id": fx.alice.ID}, "signing key")
	_ = ctx
}

func TestMCP_WriteDevicesAndSettings(t *testing.T) {
	fx := newMCPTestFixture(t)
	mcpEnableWrites(t)
	ctx := context.Background()

	// Device registration stores an fcm-prefixed endpoint for the resolved user
	// and never echoes the token.
	const deviceToken = "fcm-device-secret-token-123"
	out, isErr, text := mcpCallTool(t, fx.handler, "register_device", map[string]any{"token": deviceToken, "platform": "android"})
	if isErr || out["registered"] != true {
		t.Fatalf("register_device: isErr=%v text=%s", isErr, text)
	}
	if strings.Contains(text, deviceToken) {
		t.Errorf("register_device response leaked token: %s", text)
	}
	subs, err := fx.handler.pushSubs.ListByUser(ctx, fx.user1.ID)
	if err != nil || len(subs) != 1 || subs[0].Endpoint != fcmDeviceEndpointPrefix+deviceToken {
		t.Errorf("stored push subscription = %+v err=%v", subs, err)
	}
	mcpExpectError(t, fx.handler, "register_device", map[string]any{"token": " "}, "token is required")
	mcpExpectError(t, fx.handler, "register_device", map[string]any{"token": strings.Repeat("x", 4097)}, "too long")
	mcpExpectError(t, fx.handler, "register_device", map[string]any{"token": "x", "bogus": 1}, "invalid tool arguments")
	out, isErr, text = mcpCallTool(t, fx.handler, "unregister_device", map[string]any{"token": deviceToken})
	if isErr || out["unregistered"] != true {
		t.Fatalf("unregister_device: isErr=%v text=%s", isErr, text)
	}
	if strings.Contains(text, deviceToken) {
		t.Errorf("unregister_device response leaked token: %s", text)
	}
	if subs, _ := fx.handler.pushSubs.ListByUser(ctx, fx.user1.ID); len(subs) != 0 {
		t.Errorf("device still registered: %+v", subs)
	}
	mcpExpectError(t, fx.handler, "unregister_device", map[string]any{"token": ""}, "token is required")

	// E-ink mode.
	out, isErr, text = mcpCallTool(t, fx.handler, "set_eink_mode", map[string]any{"enabled": true})
	if isErr || out["eink_mode"] != true {
		t.Fatalf("set_eink_mode: isErr=%v text=%s", isErr, text)
	}
	if on, _ := fx.handler.users.GetEinkMode(ctx, fx.user1.ID); !on {
		t.Errorf("eink mode not persisted")
	}
	out, isErr, text = mcpCallTool(t, fx.handler, "set_eink_mode", map[string]any{"enabled": false})
	if isErr || out["eink_mode"] != false {
		t.Fatalf("set_eink_mode false: isErr=%v text=%s", isErr, text)
	}
	mcpExpectError(t, fx.handler, "set_eink_mode", map[string]any{}, "enabled is required")
	mcpExpectError(t, fx.handler, "set_eink_mode", map[string]any{"enabled": "yes"}, "invalid tool arguments")

	// Locale.
	out, isErr, text = mcpCallTool(t, fx.handler, "set_locale", map[string]any{"locale": "de"})
	if isErr || out["locale"] != "de" {
		t.Fatalf("set_locale: isErr=%v text=%s", isErr, text)
	}
	if loc, _ := fx.handler.users.GetLocale(ctx, fx.user1.ID); loc != "de" {
		t.Errorf("locale not persisted: %q", loc)
	}
	mcpExpectError(t, fx.handler, "set_locale", map[string]any{"locale": "zz"}, "unsupported locale")
	mcpExpectError(t, fx.handler, "set_locale", map[string]any{"locale": "de", "bogus": true}, "invalid tool arguments")
	out, isErr, text = mcpCallTool(t, fx.handler, "set_locale", map[string]any{"locale": ""})
	if isErr || out["locale"] != "" {
		t.Fatalf("clear locale: isErr=%v text=%s", isErr, text)
	}
	if loc, _ := fx.handler.users.GetLocale(ctx, fx.user1.ID); loc != "" {
		t.Errorf("locale not cleared: %q", loc)
	}

	// Notification settings: upsert channels, set scope, never echo targets.
	out, isErr, text = mcpCallTool(t, fx.handler, "update_notification_settings", map[string]any{
		"channels": []map[string]any{
			{"channel": "email", "enabled": true, "target": "alice@example.com"},
			{"channel": "fcm", "enabled": true},
		},
		"notification_scope_mode":      "selected",
		"notification_scope_group_ids": []int{fx.group.ID},
	})
	if isErr {
		t.Fatalf("update_notification_settings: %s", text)
	}
	if strings.Contains(text, "alice@example.com") {
		t.Errorf("notification settings response leaked target: %s", text)
	}
	if out["notification_scope_mode"] != "selected" {
		t.Errorf("scope mode = %v, want selected", out["notification_scope_mode"])
	}
	rows, err := fx.client.UserNotificationChannel.Query().All(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("stored notification channels = %+v err=%v", rows, err)
	}
	for _, row := range rows {
		switch row.ChannelType {
		case "email":
			if row.Target != "alice@example.com" || !row.Enabled {
				t.Errorf("email channel row = %+v", row)
			}
		case "fcm":
			if row.Target != "" || !row.Enabled {
				t.Errorf("fcm channel row = %+v", row)
			}
		default:
			t.Errorf("unexpected channel row %+v", row)
		}
	}
	u, err := fx.handler.users.GetByID(ctx, fx.user1.ID)
	if err != nil || string(u.NotificationScopeMode) != "selected" || u.NotificationScopeGroupIds != strconv.Itoa(fx.group.ID) {
		t.Errorf("stored notification scope = %+v err=%v", u, err)
	}
	mcpExpectError(t, fx.handler, "update_notification_settings", map[string]any{
		"channels": []map[string]any{{"channel": "carrier-pigeon", "enabled": true}},
	}, "unknown channel")
	mcpExpectError(t, fx.handler, "update_notification_settings", map[string]any{
		"channels": []map[string]any{{"channel": "email", "enabled": true, "target": "not-an-email"}},
	}, "@")
	mcpExpectError(t, fx.handler, "update_notification_settings", map[string]any{
		"channels": []map[string]any{{"channel": "fcm", "enabled": true, "target": "should-not-be-here"}},
	}, "does not take a target")
	mcpExpectError(t, fx.handler, "update_notification_settings", map[string]any{
		"notification_scope_mode": "everyone",
	}, "notification_scope_mode")
	mcpExpectError(t, fx.handler, "update_notification_settings", map[string]any{
		"notification_scope_mode": "selected", "notification_scope_group_ids": []int{999999},
	}, "not found")
	if _, isErr, text := mcpCallTool(t, fx.handler, "update_notification_settings", map[string]any{"notification_scope_mode": "all"}); isErr {
		t.Fatalf("set scope all: %s", text)
	}
	mcpExpectError(t, fx.handler, "update_notification_settings", map[string]any{
		"notification_scope_group_ids": []int{fx.group.ID},
	}, "requires notification_scope_mode=selected")
	mcpExpectError(t, fx.handler, "update_notification_settings", map[string]any{}, "no settings")
}
