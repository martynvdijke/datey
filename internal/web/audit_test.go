package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"encoding/json"
	"entgo.io/ent/dialect"
	"github.com/datey/datey/ent"
	"github.com/datey/datey/ent/auditentry"
	"github.com/datey/datey/ent/enttest"
	"github.com/datey/datey/ent/user"
	"github.com/datey/datey/internal/auditlog"
	"github.com/datey/datey/internal/config"
	"github.com/datey/datey/internal/logstore"
	"github.com/datey/datey/internal/notifier"
	"github.com/datey/datey/internal/repository"
	"github.com/go-chi/chi/v5"
	_ "github.com/mattn/go-sqlite3"
	"golang.org/x/crypto/bcrypt"
)

// newAuditTestHandler creates a handler with audit recorder attached.
func newAuditTestHandler(t *testing.T) (*Handler, *ent.Client) {
	t.Helper()
	client := enttest.Open(t, dialect.SQLite, "file:test_audit_web?mode=memory&cache=shared&_fk=1")
	t.Cleanup(func() { client.Close() })
	cfg := &config.Config{ReminderDays: 7}
	reg := notifier.NewRegistry()
	store := logstore.NewStore(100)
	h := NewHandler(cfg, client, reg, store)
	h.SetAuditRecorder(auditlog.NewFromClient(client))
	return h, client
}

func seedAdminUser(t *testing.T, h *Handler, username string) *ent.User {
	t.Helper()
	hash, _ := bcrypt.GenerateFromPassword([]byte("password123"), bcrypt.DefaultCost)
	u, err := h.client.User.Create().
		SetUsername(username).
		SetPasswordHash(string(hash)).
		SetRole(user.RoleAdmin).
		SetCreatedAt(time.Now()).
		SetUpdatedAt(time.Now()).
		Save(context.Background())
	if err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	return u
}

func seedRegularUser(t *testing.T, h *Handler, username string) *ent.User {
	t.Helper()
	hash, _ := bcrypt.GenerateFromPassword([]byte("password123"), bcrypt.DefaultCost)
	u, err := h.client.User.Create().
		SetUsername(username).
		SetPasswordHash(string(hash)).
		SetRole(user.RoleUser).
		SetCreatedAt(time.Now()).
		SetUpdatedAt(time.Now()).
		Save(context.Background())
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return u
}

// failingRepo wraps a real repo but fails
type failingAuditRepo struct{}

func (f *failingAuditRepo) Append(ctx context.Context, e *ent.AuditEntry) (*ent.AuditEntry, error) {
	return nil, errFail
}

var errFail = &testError{"injected audit failure"}

type testError struct{ msg string }

func (e *testError) Error() string { return e.msg }

// failingAuditRecorder delegates to failing repo via auditlog.Recorder
type injectedFailRecorder struct {
	inner *auditlog.Recorder
}

func newInjectedFailRecorder() *injectedFailRecorder {
	return &injectedFailRecorder{inner: auditlog.New(&failingAuditRepo{})}
}

func (r *injectedFailRecorder) Record(req *http.Request, action, target string) {
	rinner := r.inner
	if rinner != nil {
		rinner.Record(req, action, target)
	}
}
func (r *injectedFailRecorder) RecordWithActor(ctx context.Context, actor, ip, action, target string) {
	if r.inner != nil {
		r.inner.RecordWithActor(ctx, actor, ip, action, target)
	}
}
func (r *injectedFailRecorder) RecordEvent(req *http.Request, ev auditlog.Event) {
	if r.inner != nil {
		r.inner.RecordEvent(req, ev)
	}
}

// Test 5.2: deleting a person creates audit entry with actor and target
func TestAuditHandler_PersonDeleteCreatesEntry(t *testing.T) {
	h, client := newAuditTestHandler(t)
	admin := seedAdminUser(t, h, "auditadmin")
	person, err := h.people.Create(context.Background(), "DeleteMe", "", "")
	if err != nil {
		t.Fatalf("create person: %v", err)
	}
	// Call handler directly with user context, bypassing Auth cookie check
	req := httptest.NewRequest("POST", "/people/"+itoa(person.ID)+"/delete", nil)
	req = req.WithContext(context.WithValue(req.Context(), userContextKey, admin))
	req = req.WithContext(context.WithValue(req.Context(), "user", admin)) //nolint:staticcheck
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", itoa(person.ID))
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

	w := httptest.NewRecorder()
	h.deletePerson(w, req)

	if w.Code != http.StatusSeeOther && w.Code != http.StatusOK {
		t.Fatalf("expected redirect after delete, got %d body %s", w.Code, w.Body.String())
	}
	// Verify audit entry
	entries, err := client.AuditEntry.Query().All(context.Background())
	if err != nil {
		t.Fatalf("query audit: %v", err)
	}
	found := false
	for _, e := range entries {
		if e.Action == "person.delete" && e.Target == itoa(person.ID) && e.ActorUsername == "auditadmin" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected audit entry person.delete target %d actor auditadmin, got %v", person.ID, entries)
	}
}

// Test 5.2: failed login creates auth.login_failure with attempted username
func TestAuditHandler_FailedLoginCreatesEntry(t *testing.T) {
	h, _ := newAuditTestHandler(t)
	seedAdminUser(t, h, "realuser")
	router := chi.NewRouter()
	router.Use(h.CSRF)
	router.Post("/login", h.loginPost)

	form := url.Values{}
	form.Set("username", "realuser")
	form.Set("password", "wrongpassword")
	csrf := "test-csrf-login"
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: csrf})
	req.Header.Set("X-CSRF-Token", csrf)

	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	// Should render login page with error (200)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for failed login, got %d", w.Code)
	}
	// Query audit
	repo := repository.NewAuditEntryRepository(h.client)
	entries, _ := repo.List(context.Background(), repository.AuditFilter{Action: "auth.login_failure"})
	if len(entries) == 0 {
		t.Fatal("expected auth.login_failure entry")
	}
	found := false
	for _, e := range entries {
		if e.Target == "realuser" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected attempted username in target, got %#v", entries[0])
	}
	// Also test non-existent user
	form2 := url.Values{}
	form2.Set("username", "nosuchuser")
	form2.Set("password", "whatever123")
	req2 := httptest.NewRequest("POST", "/login", strings.NewReader(form2.Encode()))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req2.AddCookie(&http.Cookie{Name: "csrf_token", Value: csrf})
	req2.Header.Set("X-CSRF-Token", csrf)
	w2 := httptest.NewRecorder()
	router.ServeHTTP(w2, req2)
	entries2, _ := repo.List(context.Background(), repository.AuditFilter{Action: "auth.login_failure"})
	hasNosuch := false
	for _, e := range entries2 {
		if e.Target == "nosuchuser" {
			hasNosuch = true
		}
	}
	if !hasNosuch {
		t.Error("expected audit for nonexistent user login failure")
	}
}

func TestAuditViewer_NonAdminRejected(t *testing.T) {
	h, _ := newAuditTestHandler(t)
	regular := seedRegularUser(t, h, "regular")
	// Test Admin middleware directly with user context
	handler := h.Admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("GET", "/settings/audit", nil)
	req = req.WithContext(context.WithValue(req.Context(), userContextKey, regular))
	req = req.WithContext(context.WithValue(req.Context(), "user", regular)) //nolint:staticcheck
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin, got %d", w.Code)
	}
}

func TestAuditViewer_FilterNarrowsResults(t *testing.T) {
	h, client := newAuditTestHandler(t)
	admin := seedAdminUser(t, h, "admin1")
	ctx := context.Background()
	repo := repository.NewAuditEntryRepository(client)
	_, _ = repo.Append(ctx, &ent.AuditEntry{CreatedAt: time.Now(), ActorUsername: "admin1", Action: "person.delete", Target: "1", SourceIP: "1.1.1.1"})
	_, _ = repo.Append(ctx, &ent.AuditEntry{CreatedAt: time.Now(), ActorUsername: "admin1", Action: "user.create", Target: "2", SourceIP: "1.1.1.1"})
	_, _ = repo.Append(ctx, &ent.AuditEntry{CreatedAt: time.Now(), ActorUsername: "admin1", Action: "person.delete", Target: "3", SourceIP: "1.1.1.1"})

	req := httptest.NewRequest("GET", "/settings/audit?action=person.delete", nil)
	req = req.WithContext(context.WithValue(req.Context(), userContextKey, admin))
	req = req.WithContext(context.WithValue(req.Context(), "user", admin)) //nolint:staticcheck
	w := httptest.NewRecorder()
	h.auditLog(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "person.delete") {
		t.Error("expected filtered results to contain person.delete")
	}
	if strings.Contains(body, "user.create") {
		t.Error("filtered results should not contain user.create")
	}
}

func TestAuditViewer_EmptyState(t *testing.T) {
	h, _ := newAuditTestHandler(t)
	admin := seedAdminUser(t, h, "adminEmpty")
	req := httptest.NewRequest("GET", "/settings/audit", nil)
	req = req.WithContext(context.WithValue(req.Context(), userContextKey, admin))
	req = req.WithContext(context.WithValue(req.Context(), "user", admin)) //nolint:staticcheck
	w := httptest.NewRecorder()
	h.auditLog(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "No audit entries") {
		t.Error("expected empty-state copy")
	}
}

func TestAuditFailureInjection_DoesNotBreakMutation(t *testing.T) {
	h, _ := newAuditTestHandler(t)
	h.SetAuditRecorder(newInjectedFailRecorder())
	admin := seedAdminUser(t, h, "adminFail")
	person, err := h.people.Create(context.Background(), "WillDelete", "", "")
	if err != nil {
		t.Fatalf("create person: %v", err)
	}
	req := httptest.NewRequest("POST", "/people/"+itoa(person.ID)+"/delete", nil)
	req = req.WithContext(context.WithValue(req.Context(), userContextKey, admin))
	req = req.WithContext(context.WithValue(req.Context(), "user", admin)) //nolint:staticcheck
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", itoa(person.ID))
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

	w := httptest.NewRecorder()
	h.deletePerson(w, req)

	if w.Code != http.StatusSeeOther && w.Code != http.StatusOK {
		t.Fatalf("expected success despite audit failure, got %d body %s", w.Code, w.Body.String())
	}
	_, err = h.people.Get(context.Background(), person.ID)
	if err == nil {
		t.Error("expected person to be deleted even when audit fails")
	}
}

type testUserCtxKey struct{}

func withUserCtx(req *http.Request, u *ent.User) *http.Request {
	req = req.WithContext(context.WithValue(req.Context(), userContextKey, u))
	req = req.WithContext(context.WithValue(req.Context(), "user", u)) //nolint:staticcheck
	return req
}

func withRouteParam(req *http.Request, key, val string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add(key, val)
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
}

// Failed login records extended actor/auth/IP/UA fields and never stores the
// submitted password.
func TestAuditHandler_LoginFailureExtendedFields(t *testing.T) {
	h, client := newAuditTestHandler(t)
	seedAdminUser(t, h, "realuser")
	router := chi.NewRouter()
	router.Use(h.CSRF)
	router.Post("/login", h.loginPost)

	form := url.Values{}
	form.Set("username", "realuser")
	form.Set("password", "super-secret-password-xyz")
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.RemoteAddr = "198.51.100.7:4321"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "AuditTestAgent/1.0 "+strings.Repeat("x", 400))
	req.Header.Set("X-Forwarded-For", "203.0.113.99")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: "csrf1"})
	req.Header.Set("X-CSRF-Token", "csrf1")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	entries, err := client.AuditEntry.Query().Where(auditentry.ActionEQ("auth.login_failure")).All(context.Background())
	if err != nil {
		t.Fatalf("query audit: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 failure entry, got %d", len(entries))
	}
	e := entries[0]
	if e.Outcome != "failure" || e.AuthMethod != "password" || e.ActorType != "anonymous" {
		t.Errorf("unexpected outcome/auth/type: %+v", e)
	}
	if e.SourceIP != "198.51.100.7" {
		t.Errorf("untrusted XFF must be ignored; got IP %q", e.SourceIP)
	}
	if len(e.UserAgent) > 256 || !strings.HasPrefix(e.UserAgent, "AuditTestAgent/1.0") {
		t.Errorf("user agent not captured/truncated: len=%d %q", len(e.UserAgent), e.UserAgent)
	}
	if strings.Contains(e.Metadata, "super-secret-password-xyz") || strings.Contains(strings.ToLower(e.Metadata), "password") {
		t.Errorf("metadata leaked password: %q", e.Metadata)
	}
	if e.Summary == "" {
		t.Error("expected a summary")
	}
}

func TestAuditHandler_LoginSuccessFieldsAndTrustedProxy(t *testing.T) {
	h, client := newAuditTestHandler(t)
	seedAdminUser(t, h, "successuser")
	h.SetAuditRecorder(auditlog.NewFromClientWithTrustedProxies(client, "127.0.0.1"))
	router := chi.NewRouter()
	router.Use(h.CSRF)
	router.Post("/login", h.loginPost)

	form := url.Values{}
	form.Set("username", "successuser")
	form.Set("password", "password123")
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.RemoteAddr = "127.0.0.1:5555"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Forwarded-For", "203.0.113.44, 127.0.0.1")
	req.Header.Set("X-Real-IP", "203.0.113.45")
	req.Header.Set("User-Agent", "GoodAgent/2.0")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: "csrf2"})
	req.Header.Set("X-CSRF-Token", "csrf2")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("expected redirect after login, got %d", w.Code)
	}

	entries, _ := client.AuditEntry.Query().Where(auditentry.ActionEQ("auth.login_success")).All(context.Background())
	if len(entries) != 1 {
		t.Fatalf("expected 1 success entry, got %d", len(entries))
	}
	e := entries[0]
	if e.ActorUsername != "successuser" || e.ActorUserID == 0 || e.ActorRole != "admin" || e.ActorType != "admin" {
		t.Errorf("actor snapshot wrong: %+v", e)
	}
	if e.SourceIP != "203.0.113.44" {
		t.Errorf("trusted proxy XFF not resolved: %q", e.SourceIP)
	}
	if e.UserAgent != "GoodAgent/2.0" || e.Outcome != "success" || e.AuthMethod != "password" {
		t.Errorf("unexpected fields: %+v", e)
	}
}

// Gift idea create (previously unaudited) writes typed target + metadata.
func TestAuditHandler_GiftIdeaCreateAudited(t *testing.T) {
	h, client := newAuditTestHandler(t)
	admin := seedAdminUser(t, h, "giftadmin")
	person, err := h.people.Create(context.Background(), "Gift Person", "", "")
	if err != nil {
		t.Fatalf("create person: %v", err)
	}
	form := url.Values{}
	form.Set("title", "Board game")
	form.Set("url", "https://example.com/game")
	form.Set("price_cents", "4299")
	req := httptest.NewRequest("POST", "/people/"+itoa(person.ID)+"/gift-ideas", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "GiftAgent/1.0")
	req.RemoteAddr = "192.0.2.10:9999"
	req = withUserCtx(req, admin)
	req = withRouteParam(req, "id", itoa(person.ID))
	w := httptest.NewRecorder()
	h.createGiftIdea(w, req)

	entries, _ := client.AuditEntry.Query().Where(auditentry.ActionEQ("gift_idea.create")).All(context.Background())
	if len(entries) != 1 {
		t.Fatalf("expected 1 gift_idea.create entry, got %d (body=%s)", len(entries), w.Body.String())
	}
	e := entries[0]
	if e.ActorUsername != "giftadmin" || e.ActorUserID != admin.ID {
		t.Errorf("actor wrong: %+v", e)
	}
	if e.TargetType != "gift_idea" || e.TargetID == "" {
		t.Errorf("target wrong: %+v", e)
	}
	if e.SourceIP != "192.0.2.10" || e.UserAgent != "GiftAgent/1.0" || e.Outcome != "success" {
		t.Errorf("ip/ua/outcome wrong: %+v", e)
	}
	if !strings.Contains(e.Metadata, "Board game") || !strings.Contains(e.Metadata, `"person_id"`) {
		t.Errorf("metadata missing expected safe fields: %q", e.Metadata)
	}
}

func TestAuditHandler_SecretRedactionInMetadata(t *testing.T) {
	h, client := newAuditTestHandler(t)
	admin := seedAdminUser(t, h, "redactadmin")
	req := httptest.NewRequest("POST", "/test", nil)
	req = withUserCtx(req, admin)
	h.auditOp(req, "test.redaction", "test", 1, "redaction test", map[string]any{
		"password": "plain-password-value",
		"nested": map[string]any{
			"api_token":  "tok_secret_123",
			"cookie":     "session=abc",
			"safe_field": "visible",
		},
		"items": []string{"a", "b"},
	})
	entries, _ := client.AuditEntry.Query().Where(auditentry.ActionEQ("test.redaction")).All(context.Background())
	if len(entries) != 1 {
		t.Fatal("expected audit entry")
	}
	md := entries[0].Metadata
	for _, secret := range []string{"plain-password-value", "tok_secret_123", "session=abc"} {
		if strings.Contains(md, secret) {
			t.Errorf("metadata leaked secret %q: %s", secret, md)
		}
	}
	if !strings.Contains(md, "visible") || !strings.Contains(md, "[redacted]") {
		t.Errorf("expected safe fields and redaction markers: %s", md)
	}
}

func TestAuditViewer_ExtendedFiltersAndAPI(t *testing.T) {
	h, client := newAuditTestHandler(t)
	admin := seedAdminUser(t, h, "viewadmin")
	ctx := context.Background()
	repo := repository.NewAuditEntryRepository(client)
	now := time.Now()
	_, _ = repo.Append(ctx, &ent.AuditEntry{CreatedAt: now, ActorUsername: "alice", ActorUserID: 7, Action: "gift_idea.create", TargetType: "gift_idea", TargetID: "10", Target: "10", SourceIP: "1.1.1.1", Outcome: "success"})
	_, _ = repo.Append(ctx, &ent.AuditEntry{CreatedAt: now.Add(time.Second), ActorUsername: "bob", ActorUserID: 8, Action: "gift_idea.delete", TargetType: "gift_idea", TargetID: "10", Target: "10", SourceIP: "2.2.2.2", Outcome: "failure"})
	_, _ = repo.Append(ctx, &ent.AuditEntry{CreatedAt: now.Add(2 * time.Second), ActorUsername: "alice", ActorUserID: 7, Action: "person.create", TargetType: "person", TargetID: "3", Target: "3", SourceIP: "1.1.1.1", Outcome: "success"})

	req := httptest.NewRequest("GET", "/settings/audit?target_type=gift_idea&target_id=10&ip=2.2.2.2&status=failure&actor_id=8", nil)
	req = withUserCtx(req, admin)
	w := httptest.NewRecorder()
	h.auditLog(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "gift_idea.delete") || !strings.Contains(body, "2.2.2.2") {
		t.Error("expected filtered matching entry in viewer")
	}
	if strings.Contains(body, "gift_idea.create") || strings.Contains(body, "person.create") {
		t.Error("viewer returned entries outside filter")
	}

	apiReq := httptest.NewRequest("GET", "/api/audit?action=gift_idea.create&limit=10", nil)
	apiReq = withUserCtx(apiReq, admin)
	apiW := httptest.NewRecorder()
	h.auditLogAPI(apiW, apiReq)
	if apiW.Code != http.StatusOK {
		t.Fatalf("api expected 200, got %d body=%s", apiW.Code, apiW.Body.String())
	}
	var payload struct {
		Entries []auditEntryDTO `json:"entries"`
		Total   int             `json:"total"`
	}
	if err := json.Unmarshal(apiW.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode api: %v", err)
	}
	if payload.Total != 1 || len(payload.Entries) != 1 || payload.Entries[0].TargetType != "gift_idea" || payload.Entries[0].ActorUserID != 7 {
		t.Errorf("unexpected api payload: %+v", payload)
	}
}

// Fallback middleware records an otherwise-unaudited mutation exactly once,
// and skips requests whose handler already recorded an explicit audit event.
func TestAuditFallbackMiddleware(t *testing.T) {
	h, client := newAuditTestHandler(t)
	admin := seedAdminUser(t, h, "fallbackadmin")
	router := chi.NewRouter()
	router.Use(h.AuditFallback)
	router.Post("/fallback/plain", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})
	router.Post("/fallback/explicit", func(w http.ResponseWriter, r *http.Request) {
		h.auditOp(r, "explicit.operation", "thing", 42, "explicit audit", nil)
		w.WriteHeader(http.StatusOK)
	})

	// Inject the admin identity as the middleware would from Auth.
	withAuth := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, withUserCtx(r, admin))
		})
	}
	r2 := chi.NewRouter()
	r2.Use(withAuth)
	r2.Mount("/", router)

	req := httptest.NewRequest("POST", "/fallback/plain", nil)
	req.RemoteAddr = "192.0.2.55:1234"
	req.Header.Set("User-Agent", "FallbackAgent/1")
	w := httptest.NewRecorder()
	r2.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", w.Code)
	}
	entries, _ := client.AuditEntry.Query().Where(auditentry.ActionEQ("http.post.fallback.plain")).All(context.Background())
	if len(entries) != 1 {
		t.Fatalf("expected one fallback entry, got %d", len(entries))
	}
	e := entries[0]
	if e.ActorUsername != "fallbackadmin" || e.Outcome != "success" || e.SourceIP != "192.0.2.55" || e.TargetType != "route" {
		t.Errorf("unexpected fallback entry: %+v", e)
	}

	req2 := httptest.NewRequest("POST", "/fallback/explicit", nil)
	w2 := httptest.NewRecorder()
	r2.ServeHTTP(w2, req2)
	all, _ := client.AuditEntry.Query().All(context.Background())
	explicitCount, genericCount := 0, 0
	for _, en := range all {
		if en.Action == "explicit.operation" {
			explicitCount++
		}
		if strings.HasPrefix(en.Action, "http.post.fallback.explicit") {
			genericCount++
		}
	}
	if explicitCount != 1 || genericCount != 0 {
		t.Errorf("expected explicit only: explicit=%d generic=%d", explicitCount, genericCount)
	}
}
