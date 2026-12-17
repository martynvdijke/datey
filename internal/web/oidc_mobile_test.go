package web

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/datey/datey/internal/db"
	"github.com/go-chi/chi/v5"
)

// fakeMobileOIDCProvider is a minimal OIDC provider used to exercise the
// complete browser -> app handoff without an external identity provider.
type fakeMobileOIDCProvider struct {
	server   *httptest.Server
	key      *rsa.PrivateKey
	clientID string
	mu       sync.Mutex
	nonces   map[string]string
}

func newFakeMobileOIDCProvider(t *testing.T, clientID string) *fakeMobileOIDCProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	f := &fakeMobileOIDCProvider{key: key, clientID: clientID, nonces: map[string]string{}}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func testB64URL(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

func (f *fakeMobileOIDCProvider) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                f.server.URL,
			"authorization_endpoint":                f.server.URL + "/authorize",
			"token_endpoint":                        f.server.URL + "/token",
			"jwks_uri":                              f.server.URL + "/keys",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"scopes_supported":                      []string{"openid", "email", "profile", "groups"},
		})
	case "/keys":
		e := big.NewInt(int64(f.key.PublicKey.E)).Bytes()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "RSA",
				"kid": "test",
				"use": "sig",
				"alg": "RS256",
				"n":   testB64URL(f.key.PublicKey.N.Bytes()),
				"e":   testB64URL(e),
			}},
		})
	case "/authorize":
		q := r.URL.Query()
		code, _ := oidcRandHex(8)
		f.mu.Lock()
		f.nonces[code] = q.Get("nonce")
		f.mu.Unlock()
		redirect, err := url.Parse(q.Get("redirect_uri"))
		if err != nil {
			http.Error(w, "bad redirect", http.StatusBadRequest)
			return
		}
		rq := redirect.Query()
		rq.Set("code", code)
		rq.Set("state", q.Get("state"))
		redirect.RawQuery = rq.Encode()
		http.Redirect(w, r, redirect.String(), http.StatusFound)
	case "/token":
		_ = r.ParseForm()
		code := r.PostForm.Get("code")
		f.mu.Lock()
		nonce := f.nonces[code]
		f.mu.Unlock()
		now := time.Now()
		claims := map[string]any{
			"iss":                f.server.URL,
			"sub":                "datey-mobile-sub",
			"aud":                f.clientID,
			"exp":                now.Add(5 * time.Minute).Unix(),
			"iat":                now.Unix(),
			"nonce":              nonce,
			"email":              "oidc-mobile@example.com",
			"email_verified":     true,
			"name":               "OIDC Mobile",
			"preferred_username": "oidc_mobile",
			"groups":             []string{"users"},
		}
		header := testB64URL([]byte(`{"alg":"RS256","typ":"JWT","kid":"test"}`))
		payload, _ := json.Marshal(claims)
		signingInput := header + "." + testB64URL(payload)
		sum := sha256.Sum256([]byte(signingInput))
		sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, sum[:])
		if err != nil {
			http.Error(w, "sign", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "access-token",
			"token_type":   "Bearer",
			"expires_in":   300,
			"id_token":     signingInput + "." + testB64URL(sig),
		})
	default:
		http.NotFound(w, r)
	}
}

func newMobileOIDCTestHandler(t *testing.T) (*Handler, *fakeMobileOIDCProvider) {
	t.Helper()
	h := newTestWebHandler(t)
	fake := newFakeMobileOIDCProvider(t, "datey")
	h.cfg.OIDCEnabled = true
	h.cfg.OIDCIssuerURL = fake.server.URL
	h.cfg.OIDCClientID = "datey"
	h.cfg.OIDCClientSecret = "secret"
	h.cfg.OIDCRedirectURL = "http://datey.local/api/auth/oidc/callback"
	return h, fake
}

func TestOIDCLoginMobileSetsMobileCookie(t *testing.T) {
	h, fake := newMobileOIDCTestHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/login?mobile=1", nil)
	w := httptest.NewRecorder()
	h.oidcLogin(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("login status %d: %s", w.Code, w.Body.String())
	}
	if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, fake.server.URL+"/authorize") {
		t.Fatalf("authorize location = %q", loc)
	}
	var mobile *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == oidcMobileCookie {
			mobile = c
		}
	}
	if mobile == nil {
		t.Fatal("oidc_mobile cookie was not set")
	}
	if mobile.Value != "1" {
		t.Fatalf("oidc_mobile = %q, want 1", mobile.Value)
	}
	if mobile.MaxAge != oidcCookieMaxAge {
		t.Fatalf("oidc_mobile MaxAge = %d, want %d", mobile.MaxAge, oidcCookieMaxAge)
	}
	if !mobile.HttpOnly {
		t.Fatal("oidc_mobile must be HttpOnly")
	}
	if mobile.SameSite != http.SameSiteLaxMode {
		t.Fatalf("oidc_mobile SameSite = %v, want Lax", mobile.SameSite)
	}
	if mobile.Path != "/" {
		t.Fatalf("oidc_mobile Path = %q, want /", mobile.Path)
	}
}

func TestOIDCLoginNonMobileClearsMobileCookie(t *testing.T) {
	h, _ := newMobileOIDCTestHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/login", nil)
	w := httptest.NewRecorder()
	h.oidcLogin(w, req)
	var cleared bool
	for _, c := range w.Result().Cookies() {
		if c.Name == oidcMobileCookie && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("non-mobile login should clear a stale oidc_mobile cookie")
	}
}

func TestOIDCCallbackMobileFailureRedirectsToApp(t *testing.T) {
	h, _ := newMobileOIDCTestHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/callback?state=x&code=y", nil)
	req.AddCookie(&http.Cookie{Name: oidcMobileCookie, Value: "1"})
	w := httptest.NewRecorder()
	h.oidcCallback(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("callback status %d: %s", w.Code, w.Body.String())
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse location: %v", err)
	}
	if loc.Scheme != "datey" || loc.Host != "auth" {
		t.Fatalf("location = %q, want datey://auth...", loc.String())
	}
	if loc.Query().Get("error") == "" {
		t.Fatalf("expected error query in %q", loc.String())
	}
	if loc.Query().Get("code") != "" {
		t.Fatalf("unexpected code in error redirect %q", loc.String())
	}
	cleared := map[string]bool{}
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 {
			cleared[c.Name] = true
		}
	}
	for _, name := range []string{oidcStateCookie, oidcNonceCookie, oidcVerifierCookie, oidcMobileCookie} {
		if !cleared[name] {
			t.Errorf("cookie %s was not cleared on error path", name)
		}
	}
}

func TestMobileOIDCFlowEndToEnd(t *testing.T) {
	h, _ := newMobileOIDCTestHandler(t)

	// 1. Start the browser flow with ?mobile=1 and capture the OIDC cookies.
	login := httptest.NewRecorder()
	loginReq := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/login?mobile=1", nil)
	h.oidcLogin(login, loginReq)
	if login.Code != http.StatusFound {
		t.Fatalf("login status %d: %s", login.Code, login.Body.String())
	}
	authorizeURL := login.Header().Get("Location")
	loginCookies := login.Result().Cookies()

	// 2. The IdP redirects back to the web callback with a code.
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	idpResp, err := noRedirect.Get(authorizeURL)
	if err != nil {
		t.Fatalf("authorize request: %v", err)
	}
	defer idpResp.Body.Close()
	callbackURL := idpResp.Header.Get("Location")
	callback, err := url.Parse(callbackURL)
	if err != nil || callback.Query().Get("code") == "" {
		t.Fatalf("callback location %q: %v", callbackURL, err)
	}

	// 3. The callback must hand a one-time code to the app instead of creating
	// a browser session.
	cb := httptest.NewRecorder()
	cbReq := httptest.NewRequest(http.MethodGet, callback.RequestURI(), nil)
	for _, c := range loginCookies {
		cbReq.AddCookie(c)
	}
	h.oidcCallback(cb, cbReq)
	if cb.Code != http.StatusFound {
		t.Fatalf("callback status %d: %s", cb.Code, cb.Body.String())
	}
	appURL, err := url.Parse(cb.Header().Get("Location"))
	if err != nil || appURL.Scheme != "datey" || appURL.Host != "auth" {
		t.Fatalf("app redirect %q: %v", cb.Header().Get("Location"), err)
	}
	if appURL.Query().Get("error") != "" {
		t.Fatalf("unexpected error in app redirect: %q", appURL.String())
	}
	handoff := appURL.Query().Get("code")
	if handoff == "" {
		t.Fatalf("missing handoff code in %q", appURL.String())
	}
	// Callback must clear all temporary OIDC cookies and not set a session cookie.
	for _, c := range cb.Result().Cookies() {
		if c.Name == "session" {
			t.Fatal("mobile callback must not set a session cookie")
		}
	}
	cleared := map[string]bool{}
	for _, c := range cb.Result().Cookies() {
		if c.MaxAge < 0 {
			cleared[c.Name] = true
		}
	}
	for _, name := range []string{oidcStateCookie, oidcNonceCookie, oidcVerifierCookie, oidcMobileCookie} {
		if !cleared[name] {
			t.Errorf("cookie %s not cleared on success path", name)
		}
	}

	// The raw code must never be stored, only its hash.
	conn, ok := db.SQLDB(h.client)
	if !ok {
		t.Fatal("SQL DB not registered")
	}
	var storedHash string
	if err := conn.QueryRow(`SELECT code_hash FROM mobile_auth_codes`).Scan(&storedHash); err != nil {
		t.Fatalf("select code_hash: %v", err)
	}
	if storedHash == handoff || storedHash != hashMobileAuthCode(handoff) {
		t.Fatalf("stored code hash %q does not match SHA-256 of raw code", storedHash)
	}

	// 4. Exchange the handoff code for a regular session cookie + JSON token.
	ex := httptest.NewRecorder()
	exReq := httptest.NewRequest(http.MethodPost, "/api/auth/mobile/exchange",
		strings.NewReader(`{"code":"`+handoff+`"}`))
	exReq.Header.Set("Content-Type", "application/json")
	h.mobileAuthExchange(ex, exReq)
	if ex.Code != http.StatusOK {
		t.Fatalf("exchange status %d: %s", ex.Code, ex.Body.String())
	}
	var exBody struct {
		Session string `json:"session"`
	}
	if err := json.Unmarshal(ex.Body.Bytes(), &exBody); err != nil {
		t.Fatalf("decode exchange body %q: %v", ex.Body.String(), err)
	}
	if exBody.Session == "" {
		t.Fatal("exchange response missing session")
	}
	var sessionCookie *http.Cookie
	for _, c := range ex.Result().Cookies() {
		if c.Name == "session" {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatal("exchange did not set session cookie")
	}
	if sessionCookie.Value != exBody.Session {
		t.Fatalf("cookie session %q != JSON session %q", sessionCookie.Value, exBody.Session)
	}
	if sessionCookie.MaxAge != 90*24*60*60 {
		t.Fatalf("session MaxAge = %d, want 90 days", sessionCookie.MaxAge)
	}
	if !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteLaxMode || sessionCookie.Path != "/" {
		t.Fatalf("unexpected session cookie flags: %+v", sessionCookie)
	}
	sess, err := h.sessions.GetByToken(context.Background(), exBody.Session)
	if err != nil {
		t.Fatalf("exchanged session not valid: %v", err)
	}
	if sess.Edges.User == nil || sess.Edges.User.Username != "oidc_mobile" {
		t.Fatalf("unexpected session user: %+v", sess.Edges.User)
	}

	// 5. The handoff code is single-use.
	replay := httptest.NewRecorder()
	replayReq := httptest.NewRequest(http.MethodPost, "/api/auth/mobile/exchange",
		strings.NewReader(`{"code":"`+handoff+`"}`))
	replayReq.Header.Set("Content-Type", "application/json")
	h.mobileAuthExchange(replay, replayReq)
	if replay.Code != http.StatusBadRequest {
		t.Fatalf("replay status %d, want 400: %s", replay.Code, replay.Body.String())
	}
	var replayErr map[string]string
	if err := json.Unmarshal(replay.Body.Bytes(), &replayErr); err != nil {
		t.Fatalf("decode replay error: %v", err)
	}
	if replayErr["error"] == "" || replayErr["message"] == "" {
		t.Fatalf("replay error body missing API error fields: %s", replay.Body.String())
	}
	if len(replay.Result().Cookies()) != 0 {
		t.Fatal("replayed code must not set a cookie")
	}
}

func TestMobileAuthExchange_ExpiredCodeRejected(t *testing.T) {
	h, _ := newMobileOIDCTestHandler(t)
	ctx := context.Background()
	u, err := h.users.Create(ctx, "mobileexpired", "hash", "user")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	code, err := h.createMobileAuthCode(ctx, u.ID)
	if err != nil {
		t.Fatalf("createMobileAuthCode: %v", err)
	}
	conn, ok := db.SQLDB(h.client)
	if !ok {
		t.Fatal("SQL DB not registered")
	}
	past := time.Now().UTC().Add(-time.Minute)
	if _, err := conn.Exec(`UPDATE mobile_auth_codes SET expires_at = ? WHERE code_hash = ?`,
		past, hashMobileAuthCode(code)); err != nil {
		t.Fatalf("expire code: %v", err)
	}

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/mobile/exchange",
		strings.NewReader(`{"code":"`+code+`"}`))
	req.Header.Set("Content-Type", "application/json")
	h.mobileAuthExchange(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expired exchange status %d, want 400: %s", w.Code, w.Body.String())
	}
	if len(w.Result().Cookies()) != 0 {
		t.Fatal("expired code must not set a cookie")
	}
}

func TestMobileAuthExchange_ConcurrentSingleUse(t *testing.T) {
	h, _ := newMobileOIDCTestHandler(t)
	ctx := context.Background()
	u, err := h.users.Create(ctx, "mobileconcurrent", "hash", "user")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	code, err := h.createMobileAuthCode(ctx, u.ID)
	if err != nil {
		t.Fatalf("createMobileAuthCode: %v", err)
	}

	const attempts = 4
	results := make(chan int, attempts)
	var wg sync.WaitGroup
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/auth/mobile/exchange",
				strings.NewReader(`{"code":"`+code+`"}`))
			req.Header.Set("Content-Type", "application/json")
			h.mobileAuthExchange(w, req)
			results <- w.Code
		}()
	}
	wg.Wait()
	close(results)
	okCount := 0
	badCount := 0
	for code := range results {
		switch code {
		case http.StatusOK:
			okCount++
		case http.StatusBadRequest:
			badCount++
		default:
			t.Errorf("unexpected concurrent exchange status %d", code)
		}
	}
	if okCount != 1 {
		t.Fatalf("concurrent exchange successes = %d, want exactly 1", okCount)
	}
	if badCount != attempts-1 {
		t.Fatalf("concurrent exchange rejections = %d, want %d", badCount, attempts-1)
	}
}

func TestMobileAuthExchange_RouteExemptFromCSRFAndSetupRedirect(t *testing.T) {
	h, _ := newMobileOIDCTestHandler(t)
	ctx := context.Background()
	u, err := h.users.Create(ctx, "mobileroute", "hash", "user")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	code, err := h.createMobileAuthCode(ctx, u.ID)
	if err != nil {
		t.Fatalf("createMobileAuthCode: %v", err)
	}

	r := chi.NewRouter()
	h.RegisterRoutes(r)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/mobile/exchange",
		strings.NewReader(`{"code":"`+code+`"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("route exchange status %d: %s", w.Code, w.Body.String())
	}
}

func TestMobileAuthExchange_BadRequests(t *testing.T) {
	h, _ := newMobileOIDCTestHandler(t)
	for _, tc := range []struct {
		name string
		body string
		code int
	}{
		{"malformed json", `{`, http.StatusBadRequest},
		{"missing code", `{}`, http.StatusBadRequest},
		{"unknown code", `{"code":"nope"}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/auth/mobile/exchange", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			h.mobileAuthExchange(w, req)
			if w.Code != tc.code {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.code, w.Body.String())
			}
			if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
				t.Fatalf("Content-Type = %q, want JSON", ct)
			}
		})
	}
}
