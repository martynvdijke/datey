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
