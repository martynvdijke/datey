package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/datey/datey/ent"
	"github.com/datey/datey/ent/user"
	"github.com/go-chi/chi/v5"
)

type deviceStartBody struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

var deviceCSRFRe = regexp.MustCompile(`name="csrf_token" value="([0-9a-f]+)"`)

func newDeviceTestHandler(t *testing.T) (*Handler, chi.Router, *ent.User, string) {
	t.Helper()
	h := newTestWebHandler(t)
	ctx := context.Background()
	u, err := h.users.Create(ctx, "alice", "hash", user.RoleUser)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	sess, err := h.sessions.Create(ctx, u.ID)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	return h, r, u, sess
}

func devicePostJSON(t *testing.T, r chi.Router, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func deviceStartRequest(t *testing.T, r chi.Router, deviceName string) deviceStartBody {
	t.Helper()
	w := devicePostJSON(t, r, "/auth/device/start", `{"device_name":"`+deviceName+`"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("start status = %d: %s", w.Code, w.Body.String())
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("start Cache-Control = %q, want no-store", cc)
	}
	var body deviceStartBody
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode start: %v (%s)", err, w.Body.String())
	}
	return body
}

func devicePollRequest(t *testing.T, r chi.Router, deviceCode string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	w := devicePostJSON(t, r, "/auth/device/poll", `{"device_code":"`+deviceCode+`"}`)
	var decoded map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &decoded)
	return w, decoded
}

func deviceFetchApprovalPage(t *testing.T, r chi.Router, path, session string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: "session", Value: session})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	m := deviceCSRFRe.FindStringSubmatch(w.Body.String())
	csrf := ""
	if len(m) == 2 {
		csrf = m[1]
	}
	return w, csrf
}

func devicePostForm(t *testing.T, r chi.Router, path, session, csrf, code string) *httptest.ResponseRecorder {
	t.Helper()
	form := url.Values{"code": {code}, "csrf_token": {csrf}}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if session != "" {
		req.AddCookie(&http.Cookie{Name: "session", Value: session})
	}
	if csrf != "" {
		req.AddCookie(&http.Cookie{Name: "csrf_token", Value: csrf})
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestDevicePairing_FullFlow(t *testing.T) {
	h, r, _, sess := newDeviceTestHandler(t)

	start := deviceStartRequest(t, r, "Pixel 9")
	if len(start.UserCode) != deviceUserCodeLen {
		t.Fatalf("user_code = %q, want %d chars", start.UserCode, deviceUserCodeLen)
	}
	for _, ch := range start.UserCode {
		if !strings.ContainsRune(deviceUserCodeAlphabet, ch) {
			t.Fatalf("user_code contains invalid char %q: %q", ch, start.UserCode)
		}
	}
	if len(start.DeviceCode) != 43 {
		t.Fatalf("device_code length = %d, want 43", len(start.DeviceCode))
	}
	if start.ExpiresIn != 600 || start.Interval != 2 {
		t.Fatalf("expires_in/interval = %d/%d, want 600/2", start.ExpiresIn, start.Interval)
	}
	if !strings.HasSuffix(start.VerificationURI, "/auth/device") {
		t.Fatalf("verification_uri = %q", start.VerificationURI)
	}
	if !strings.HasSuffix(start.VerificationURIComplete, "/auth/device?code="+start.UserCode) {
		t.Fatalf("verification_uri_complete = %q", start.VerificationURIComplete)
	}

	// Only hashes are stored, never the raw codes or user code.
	conn, err := h.deviceAuthDB()
	if err != nil {
		t.Fatalf("deviceAuthDB: %v", err)
	}
	var storedDeviceHash, storedUserHash, storedDevice, storedIP string
	if err := conn.QueryRow(`SELECT device_code_hash, user_code_hash, device_name, ip FROM device_authorizations`).
		Scan(&storedDeviceHash, &storedUserHash, &storedDevice, &storedIP); err != nil {
		t.Fatalf("query stored auth: %v", err)
	}
	if storedDeviceHash != hashDeviceSecret(start.DeviceCode) {
		t.Fatalf("stored device hash does not match SHA-256 of device code")
	}
	if storedUserHash != hashDeviceSecret(start.UserCode) {
		t.Fatalf("stored user hash does not match SHA-256 of user code")
	}
	if strings.Contains(storedDevice, start.DeviceCode) || storedDevice != "Pixel 9" {
		t.Fatalf("stored device name = %q", storedDevice)
	}
	if storedIP == "" || strings.Contains(storedIP, "Pixel") {
		t.Fatalf("stored ip = %q", storedIP)
	}

	// Pending, then polling too fast.
	w, body := devicePollRequest(t, r, start.DeviceCode)
	if w.Code != http.StatusBadRequest || body["error"] != "authorization_pending" {
		t.Fatalf("pending poll = %d %v", w.Code, body)
	}
	if ra := w.Header().Get("Retry-After"); ra != "2" {
		t.Fatalf("pending Retry-After = %q, want 2", ra)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("poll Cache-Control = %q", cc)
	}

	w, body = devicePollRequest(t, r, start.DeviceCode)
	if w.Code != http.StatusBadRequest || body["error"] != "slow_down" {
		t.Fatalf("rapid poll = %d %v", w.Code, body)
	}
	if ra := w.Header().Get("Retry-After"); ra != "5" {
		t.Fatalf("slow_down Retry-After = %q, want 5", ra)
	}

	// Approval page requires a signed-in browser and shows the code/device/IP.
	pagePath := "/auth/device?code=" + url.QueryEscape(strings.ToLower(start.UserCode[:3])+"-"+strings.ToLower(start.UserCode[3:]))
	page, csrf := deviceFetchApprovalPage(t, r, pagePath, sess)
	if page.Code != http.StatusOK {
		t.Fatalf("approval page status = %d: %s", page.Code, page.Body.String())
	}
	if csrf == "" {
		t.Fatalf("approval page missing CSRF token")
	}
	if !strings.Contains(page.Body.String(), formatDeviceCodeDisplay(start.UserCode)) {
		t.Fatalf("approval page missing displayed code %q", formatDeviceCodeDisplay(start.UserCode))
	}
	if !strings.Contains(page.Body.String(), "Pixel 9") {
		t.Fatalf("approval page missing device name")
	}
	if !strings.Contains(page.Body.String(), storedIP) {
		t.Fatalf("approval page missing requesting IP %q", storedIP)
	}
	if strings.Count(page.Body.String(), `name="code"`) != 2 {
		t.Fatalf("approval page should have two code inputs")
	}
	if !strings.Contains(page.Body.String(), `maxlength="9"`) || !strings.Contains(page.Body.String(), `autocomplete="off"`) {
		t.Fatalf("approval page code input missing required attributes")
	}

	// Approve (with CSRF) -> 303 back to status page.
	approve := devicePostForm(t, r, "/auth/device/approve", sess, csrf, strings.ToLower(start.UserCode))
	if approve.Code != http.StatusSeeOther {
		t.Fatalf("approve status = %d: %s", approve.Code, approve.Body.String())
	}
	if loc := approve.Header().Get("Location"); !strings.Contains(loc, "/auth/device?code="+start.UserCode) || !strings.Contains(loc, "status=approved") {
		t.Fatalf("approve redirect = %q", loc)
	}
	statusPage, _ := deviceFetchApprovalPage(t, r, "/auth/device?code="+start.UserCode, sess)
	if statusPage.Code != http.StatusOK || !strings.Contains(statusPage.Body.String(), "You're signed in on the device") {
		t.Fatalf("approved status page = %d: %s", statusPage.Code, statusPage.Body.String())
	}

	// Poll immediately after approval succeeds despite the earlier slow_down.
	w, body = devicePollRequest(t, r, start.DeviceCode)
	if w.Code != http.StatusOK {
		t.Fatalf("approved poll = %d %v", w.Code, body)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("poll success Cache-Control = %q", cc)
	}
	token, _ := body["token"].(string)
	csrfOut, _ := body["csrf"].(string)
	if token == "" || csrfOut == "" {
		t.Fatalf("poll success missing token/csrf: %v", body)
	}
	if body["token_type"] != "Cookie" || body["cookie_name"] != "session" {
		t.Fatalf("poll success token_type/cookie_name = %v/%v", body["token_type"], body["cookie_name"])
	}
	if int(body["expires_in"].(float64)) <= 0 {
		t.Fatalf("poll success expires_in = %v", body["expires_in"])
	}
	userObj, _ := body["user"].(map[string]any)
	if userObj == nil || userObj["username"] != "alice" || userObj["role"] != "user" || userObj["id"] == nil {
		t.Fatalf("poll success user = %v", body["user"])
	}

	// The issued session is a normal session accepted by auth middleware.
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	meReq.AddCookie(&http.Cookie{Name: "session", Value: token})
	meW := httptest.NewRecorder()
	r.ServeHTTP(meW, meReq)
	if meW.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/me with paired session = %d: %s", meW.Code, meW.Body.String())
	}

	// Single use: the same device code cannot be redeemed twice.
	w, body = devicePollRequest(t, r, start.DeviceCode)
	if w.Code != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Fatalf("second poll = %d %v, want invalid_grant", w.Code, body)
	}
}

func TestDevicePairing_Deny(t *testing.T) {
	_, r, _, sess := newDeviceTestHandler(t)
	start := deviceStartRequest(t, r, "TV")
	_, csrf := deviceFetchApprovalPage(t, r, "/auth/device?code="+start.UserCode, sess)

	deny := devicePostForm(t, r, "/auth/device/deny", sess, csrf, start.UserCode)
	if deny.Code != http.StatusSeeOther {
		t.Fatalf("deny status = %d: %s", deny.Code, deny.Body.String())
	}
	if loc := deny.Header().Get("Location"); !strings.Contains(loc, "status=denied") {
		t.Fatalf("deny redirect = %q", loc)
	}
	page, _ := deviceFetchApprovalPage(t, r, "/auth/device?code="+start.UserCode, sess)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Sign-in was cancelled") {
		t.Fatalf("denied page = %d: %s", page.Code, page.Body.String())
	}
	w, body := devicePollRequest(t, r, start.DeviceCode)
	if w.Code != http.StatusBadRequest || body["error"] != "access_denied" {
		t.Fatalf("poll denied = %d %v", w.Code, body)
	}
}

func TestDevicePairing_Expired(t *testing.T) {
	h, r, _, sess := newDeviceTestHandler(t)
	start := deviceStartRequest(t, r, "Old Tablet")

	conn, err := h.deviceAuthDB()
	if err != nil {
		t.Fatalf("deviceAuthDB: %v", err)
	}
	past := time.Now().UTC().Add(-time.Minute).Unix()
	if _, err := conn.Exec(`UPDATE device_authorizations SET created_at = ?, expires_at = ? WHERE device_code_hash = ?`,
		past-600, past, hashDeviceSecret(start.DeviceCode)); err != nil {
		t.Fatalf("expire row: %v", err)
	}

	w, body := devicePollRequest(t, r, start.DeviceCode)
	if w.Code != http.StatusBadRequest || body["error"] != "expired_token" {
		t.Fatalf("expired poll = %d %v", w.Code, body)
	}
	page, _ := deviceFetchApprovalPage(t, r, "/auth/device?code="+start.UserCode, sess)
	if page.Code != http.StatusBadRequest || !strings.Contains(page.Body.String(), "expired") {
		t.Fatalf("expired page = %d: %s", page.Code, page.Body.String())
	}
}

func TestDevicePairing_CodeNormalizationAndGeneration(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"K7M4QX", "K7M4QX", true},
		{"k7m-4qx", "K7M4QX", true},
		{" k7m_4qx ", "K7M4QX", true},
		{"K7M 4QX", "K7M4QX", true},
		{"K7M4Q", "K7M4Q", false},
		{"K7M4QXX", "K7M4QXX", false},
		{"K7M4QI", "", false},
		{"K7M4QO", "", false},
		{"K7M4Q0", "", false},
		{"K7M4Q1", "", false},
		{"K7M4Q!", "", false},
	}
	for _, tc := range cases {
		got, ok := normalizeDeviceUserCode(tc.in)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("normalizeDeviceUserCode(%q) = %q,%v; want %q,%v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
	for i := 0; i < 200; i++ {
		code, err := generateDeviceUserCode()
		if err != nil {
			t.Fatalf("generateDeviceUserCode: %v", err)
		}
		if norm, ok := normalizeDeviceUserCode(code); !ok || norm != code {
			t.Fatalf("generated code %q is not valid", code)
		}
	}
}

func TestDevicePairing_ValidationAndAuth(t *testing.T) {
	h, r, _, sess := newDeviceTestHandler(t)

	// Unknown/empty device code.
	for _, tc := range []struct {
		body string
		code string
	}{
		{`{"device_code":"unknown"}`, "invalid_grant"},
		{`{}`, "invalid_request"},
		{`{`, "invalid_request"},
	} {
		w := devicePostJSON(t, r, "/auth/device/poll", tc.body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("poll %s status = %d", tc.body, w.Code)
		}
		var decoded map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &decoded)
		if decoded["error"] != tc.code {
			t.Fatalf("poll %s error = %v, want %s", tc.body, decoded["error"], tc.code)
		}
	}

	// Start tolerates an empty body (defaults device name).
	req := httptest.NewRequest(http.MethodPost, "/auth/device/start", nil)
	req.Header.Set("User-Agent", "datey-test-agent")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("start empty body = %d: %s", w.Code, w.Body.String())
	}
	var start deviceStartBody
	if err := json.Unmarshal(w.Body.Bytes(), &start); err != nil {
		t.Fatalf("decode start: %v", err)
	}
	conn, _ := h.deviceAuthDB()
	var deviceName string
	if err := conn.QueryRow(`SELECT device_name FROM device_authorizations WHERE device_code_hash = ?`, hashDeviceSecret(start.DeviceCode)).Scan(&deviceName); err != nil {
		t.Fatalf("query device name: %v", err)
	}
	if deviceName != "datey-test-agent" {
		t.Fatalf("default device name = %q, want UA", deviceName)
	}

	// Approval page requires a session and redirects to login with next.
	noSess := httptest.NewRequest(http.MethodGet, "/auth/device?code="+start.UserCode, nil)
	noSessW := httptest.NewRecorder()
	r.ServeHTTP(noSessW, noSess)
	if noSessW.Code != http.StatusSeeOther {
		t.Fatalf("unauthenticated page status = %d", noSessW.Code)
	}
	loc := noSessW.Header().Get("Location")
	if !strings.HasPrefix(loc, "/login?next=") || !strings.Contains(loc, url.QueryEscape("/auth/device?code="+start.UserCode)) {
		t.Fatalf("unauthenticated page Location = %q", loc)
	}

	// Approve without CSRF is rejected (even when signed in).
	w = devicePostForm(t, r, "/auth/device/approve", sess, "", start.UserCode)
	if w.Code != http.StatusForbidden {
		t.Fatalf("approve without csrf = %d, want 403", w.Code)
	}

	// Bad/unknown code on approval page returns 400 invalid.
	page, _ := deviceFetchApprovalPage(t, r, "/auth/device?code=NOPE!!", sess)
	if page.Code != http.StatusBadRequest || !strings.Contains(page.Body.String(), "not valid") {
		t.Fatalf("bad code page = %d: %s", page.Code, page.Body.String())
	}
	page, _ = deviceFetchApprovalPage(t, r, "/auth/device?code=ABC234", sess)
	if page.Code != http.StatusBadRequest || !strings.Contains(page.Body.String(), "not found") {
		t.Fatalf("unknown code page = %d: %s", page.Code, page.Body.String())
	}

	// Page without a code is a friendly manual-entry form (200).
	page, csrf := deviceFetchApprovalPage(t, r, "/auth/device", sess)
	if page.Code != http.StatusOK || csrf == "" || !strings.Contains(page.Body.String(), `placeholder="ABC123"`) {
		t.Fatalf("empty code page = %d", page.Code)
	}
}

func TestDevicePairing_ApprovalAttemptRateLimit(t *testing.T) {
	_, r, _, sess := newDeviceTestHandler(t)
	_, csrf := deviceFetchApprovalPage(t, r, "/auth/device", sess)

	// 10 failed approvals are allowed (400), the 11th hits the failed-approve cap.
	for i := 0; i < 10; i++ {
		w := devicePostForm(t, r, "/auth/device/approve", sess, csrf, "ABC234")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("approval attempt %d status = %d, want 400", i+1, w.Code)
		}
	}
	w := devicePostForm(t, r, "/auth/device/approve", sess, csrf, "ABC234")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("approval attempt 11 status = %d, want 429", w.Code)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Fatalf("429 response missing Retry-After")
	}
}

func TestDevicePairing_StartRateLimit(t *testing.T) {
	h := newTestWebHandler(t)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	for i := 0; i < 5; i++ {
		w := devicePostJSON(t, r, "/auth/device/start", `{}`)
		if w.Code != http.StatusOK {
			t.Fatalf("start %d status = %d: %s", i+1, w.Code, w.Body.String())
		}
	}
	w := devicePostJSON(t, r, "/auth/device/start", `{}`)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("start 6 status = %d, want 429", w.Code)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Fatalf("429 start missing Retry-After")
	}
	var decoded map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &decoded)
	if decoded["error"] != "rate_limited" {
		t.Fatalf("429 start error = %v", decoded["error"])
	}
}

func TestDevicePairing_RoutesExemptFromSetupRedirectAndCSRF(t *testing.T) {
	h := newTestWebHandler(t) // no users seeded: SetupRedirect would otherwise bounce to /setup
	r := chi.NewRouter()
	h.RegisterRoutes(r)

	w := devicePostJSON(t, r, "/auth/device/start", `{"device_name":"No users yet"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("start with no users = %d: %s", w.Code, w.Body.String())
	}
	w = devicePostJSON(t, r, "/auth/device/poll", `{"device_code":"nope"}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("poll with no users = %d: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("poll Content-Type = %q, want JSON", ct)
	}
}

func TestDevicePairing_ConcurrentPollOnlyOneSucceeds(t *testing.T) {
	_, r, _, sess := newDeviceTestHandler(t)
	start := deviceStartRequest(t, r, "Race Device")
	_, csrf := deviceFetchApprovalPage(t, r, "/auth/device?code="+start.UserCode, sess)
	approve := devicePostForm(t, r, "/auth/device/approve", sess, csrf, start.UserCode)
	if approve.Code != http.StatusSeeOther {
		t.Fatalf("approve status = %d: %s", approve.Code, approve.Body.String())
	}

	const attempts = 6
	var wg sync.WaitGroup
	results := make(chan int, attempts)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := devicePostJSON(t, r, "/auth/device/poll", `{"device_code":"`+start.DeviceCode+`"}`)
			results <- w.Code
		}()
	}
	wg.Wait()
	close(results)
	okCount, badCount := 0, 0
	for code := range results {
		switch code {
		case http.StatusOK:
			okCount++
		case http.StatusBadRequest:
			badCount++
		default:
			t.Errorf("unexpected concurrent poll status %d", code)
		}
	}
	if okCount != 1 || badCount != attempts-1 {
		t.Fatalf("concurrent poll results: %d ok, %d bad (want 1/%d)", okCount, badCount, attempts-1)
	}
}

func TestDevicePairing_DeletedApproverAtPoll(t *testing.T) {
	h, r, u, sess := newDeviceTestHandler(t)
	start := deviceStartRequest(t, r, "Phone")
	_, csrf := deviceFetchApprovalPage(t, r, "/auth/device?code="+start.UserCode, sess)
	approve := devicePostForm(t, r, "/auth/device/approve", sess, csrf, start.UserCode)
	if approve.Code != http.StatusSeeOther {
		t.Fatalf("approve status = %d", approve.Code)
	}
	if err := h.sessions.DeleteByUserID(context.Background(), u.ID); err != nil {
		t.Fatalf("delete sessions: %v", err)
	}
	if err := h.users.Delete(context.Background(), u.ID); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	w, body := devicePollRequest(t, r, start.DeviceCode)
	if w.Code != http.StatusBadRequest || (body["error"] != "access_denied" && body["error"] != "invalid_grant") {
		t.Fatalf("poll after user deletion = %d %v", w.Code, body)
	}
}
