package web

import (
	"context"
	"encoding/json"
	"github.com/datey/datey/internal/auditlog"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"github.com/datey/datey/ent"
	"github.com/datey/datey/ent/user"
	"github.com/datey/datey/internal/session"
)

type contextKey string

const (
	userContextKey contextKey = "user"
	// bearerPrefix is the expected Authorization header scheme for API tokens.
	bearerPrefix = "Bearer "
)

// bearerAuthedContextKey marks requests authenticated via an API token
// (as opposed to a browser session cookie).
var bearerAuthedContextKey contextKey = "bearer_authed"

// UserFromContext returns the User from the request context.
func UserFromContext(ctx context.Context) *ent.User {
	u, ok := ctx.Value(userContextKey).(*ent.User)
	if !ok {
		return nil
	}
	return u
}

// IsAdmin checks if the user in context is an admin.
func IsAdmin(ctx context.Context) bool {
	u := UserFromContext(ctx)
	if u == nil {
		return false
	}
	return u.Role == user.RoleAdmin
}

// IsBearerAuth reports whether the request was authenticated via a bearer
// API token rather than a browser session cookie.
func IsBearerAuth(ctx context.Context) bool {
	v, ok := ctx.Value(bearerAuthedContextKey).(bool)
	return ok && v
}

// authRedirectLogin sends the browser to /login using HX-Redirect for HTMX
// requests (so the login page is never swapped into a partial target) and a
// normal 303 for regular navigations/forms.
func (h *Handler) authRedirectLogin(w http.ResponseWriter, r *http.Request) {
	target := "/login"
	if r.URL.Path == "/auth/device" || r.URL.Path == "/auth/device/approve" || r.URL.Path == "/auth/device/deny" {
		next := r.URL.RequestURI()
		if safeNextPath(next) != "" {
			target = "/login?next=" + url.QueryEscape(next)
		}
	}
	if isHTMX(r) {
		htmxRedirect(w, target)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// safeNextPath accepts only same-origin absolute paths for post-login
// redirects, rejecting protocol-relative URLs, backslashes and control
// characters.
func safeNextPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return ""
	}
	if strings.ContainsAny(raw, "\\\r\n") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.IsAbs() || u.Host != "" {
		return ""
	}
	return raw
}

// Auth middleware checks for a valid session cookie and injects the user into
// the request context. Requests already authenticated upstream via a bearer
// API token (see BearerAuth) pass straight through.
func (h *Handler) Auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if UserFromContext(r.Context()) != nil {
			next.ServeHTTP(w, r)
			return
		}

		token, err := session.ReadCookie(r)
		if err != nil {
			h.authRedirectLogin(w, r)
			return
		}

		sess, extended, err := h.sessions.GetByTokenWithRefresh(r.Context(), token)
		if err != nil {
			session.ClearCookie(w)
			h.authRedirectLogin(w, r)
			return
		}
		if extended {
			h.sessions.SetCookie(w, token, oidcSecure(r))
		}

		u, err := h.users.GetByID(r.Context(), sess.Edges.User.ID)
		if err != nil {
			session.ClearCookie(w)
			h.authRedirectLogin(w, r)
			return
		}

		ctx := context.WithValue(r.Context(), userContextKey, u)
		// Also store under plain string key for auditlog recorder (which uses a different typed key).
		ctx = context.WithValue(ctx, "user", u) //nolint:staticcheck
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// BearerAuth authenticates requests that carry an
// "Authorization: Bearer <secret>" header using a stored API token.
//
// Requests without the header pass through untouched and fall back to the
// regular session-cookie flow. Requests with a malformed or invalid token are
// rejected with 401 so automation clients get a clear signal instead of an
// HTML login redirect. Valid tokens inject the owning user into the request
// context (same keys as session auth) and mark the request as bearer-authed,
// which downstream CSRF handling uses to skip cookie-based checks.
func (h *Handler) BearerAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// TRMNL feeds authenticate themselves inside their handlers (legacy
		// shared key or per-device API token). Let them through so a legacy key
		// in the Authorization header is not rejected here as an unknown token.
		if strings.HasPrefix(r.URL.Path, "/api/trmnl/") {
			next.ServeHTTP(w, r)
			return
		}
		authz := r.Header.Get("Authorization")
		if authz == "" {
			next.ServeHTTP(w, r)
			return
		}
		if !strings.HasPrefix(authz, bearerPrefix) {
			rejectBearer(w)
			return
		}
		raw := strings.TrimSpace(strings.TrimPrefix(authz, bearerPrefix))
		if raw == "" {
			rejectBearer(w)
			return
		}

		tok, err := h.apiTokens.GetByToken(r.Context(), raw)
		if err != nil || tok.Edges.User == nil {
			rejectBearer(w)
			return
		}
		u, err := h.users.GetByID(r.Context(), tok.Edges.User.ID)
		if err != nil {
			rejectBearer(w)
			return
		}
		h.apiTokens.UpdateLastUsed(r.Context(), tok.ID)

		ctx := context.WithValue(r.Context(), userContextKey, u)
		// Also store under plain string key for auditlog recorder (which uses a different typed key).
		ctx = context.WithValue(ctx, "user", u) //nolint:staticcheck
		ctx = context.WithValue(ctx, bearerAuthedContextKey, true)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// rejectBearer answers with 401 and a WWW-Authenticate challenge without
// revealing whether the supplied token was malformed, unknown, expired, or revoked.
func rejectBearer(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="datey"`)
	http.Error(w, "Unauthorized", http.StatusUnauthorized)
}

// Admin middleware checks that the authenticated user has the admin role.
func (h *Handler) Admin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !IsAdmin(r.Context()) {
			if h.templates != nil && h.notifReg != nil {
				h.renderError(w, r, http.StatusForbidden)
				return
			}
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// SetupRedirect middleware checks if any users exist in the database.
// If no users exist and the request is not for /setup or /login, redirects to /setup.
func (h *Handler) SetupRedirect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Skip for setup, login, logout, health endpoints, OIDC round-trip, and the public
		// iCal feeds (which are key-protected and may be configured purely
		// via environment variables before any user exists).
		if r.URL.Path == "/setup" || r.URL.Path == "/login" || r.URL.Path == "/logout" || r.URL.Path == "/health" || r.URL.Path == "/privacy" || r.URL.Path == "/terms" || r.URL.Path == "/account/delete" || strings.HasPrefix(r.URL.Path, "/api/auth/oidc") || r.URL.Path == "/api/auth/mobile/exchange" || strings.HasPrefix(r.URL.Path, "/auth/device/") || strings.HasPrefix(r.URL.Path, "/ical") {
			next.ServeHTTP(w, r)
			return
		}

		exists, err := h.users.Exists(r.Context())
		if err != nil || !exists {
			http.Redirect(w, r, "/setup", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// getUserID is a helper to get user ID from request.
func getUserID(r *http.Request) int {
	u := UserFromContext(r.Context())
	if u == nil {
		return 0
	}
	return u.ID
}

func (h *Handler) loginPage(w http.ResponseWriter, r *http.Request) {
	next := safeNextPath(r.URL.Query().Get("next"))
	// If already authenticated, redirect to dashboard (or the pending target)
	if u := UserFromContext(r.Context()); u != nil {
		if next != "" {
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	h.renderAuth(w, r, "login.html", map[string]any{
		"Title": "Datey - Login",
		"Next":  next,
	})
}

func (h *Handler) loginPost(w http.ResponseWriter, r *http.Request) {
	isJSON := wantsJSON(r) || strings.Contains(r.Header.Get("Content-Type"), "application/json")
	next := safeNextPath(r.URL.Query().Get("next"))
	var username, password string
	if isJSON {
		var body struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, "bad_request", "Invalid JSON")
			return
		}
		username = body.Username
		password = body.Password
	} else {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		username = r.FormValue("username")
		password = r.FormValue("password")
		if formNext := safeNextPath(r.FormValue("next")); formNext != "" {
			next = formNext
		}
	}

	if username == "" || password == "" {
		if isJSON {
			writeAPIError(w, http.StatusBadRequest, "validation", "Username and password are required")
			return
		}
		h.renderAuth(w, r, "login.html", map[string]any{
			"Title": "Datey - Login",
			"Error": "Username and password are required",
			"Next":  next,
			"FormData": map[string]string{
				"Username": username,
			},
		})
		return
	}

	// Rate-limit login attempts per IP+username (spec: security-hardening).
	rlKey := rateLimitKey(r, username)
	allowed, retryAfter := h.loginLimiter.allow(rlKey)
	if !allowed {
		if isJSON {
			w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())+1))
			writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Too many login attempts")
			return
		}
		w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())+1))
		h.renderAuth(w, r, "login.html", map[string]any{
			"Title": "Datey - Login",
			"Error": "Too many login attempts. Please try again later.",
			"Next":  next,
			"FormData": map[string]string{
				"Username": username,
			},
		})
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}

	u, err := h.users.GetByUsername(r.Context(), username)
	if err != nil {
		h.auditEvent(r, auditlog.Event{ActorUsername: username, ActorType: "anonymous", AuthMethod: "password", Action: "auth.login_failure", TargetType: "user", Target: username, Outcome: "failure", Summary: "failed password login for " + username, Metadata: map[string]any{"reason": "unknown_user"}})
		if isJSON {
			writeAPIError(w, http.StatusUnauthorized, "invalid_credentials", "Invalid username or password")
			return
		}
		h.renderAuth(w, r, "login.html", map[string]any{
			"Title": "Datey - Login",
			"Error": "Invalid username or password",
			"Next":  next,
			"FormData": map[string]string{
				"Username": username,
			},
		})
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)); err != nil {
		h.auditEvent(r, auditlog.Event{ActorID: u.ID, ActorUsername: username, ActorType: "anonymous", AuthMethod: "password", Action: "auth.login_failure", TargetType: "user", TargetID: strconv.Itoa(u.ID), Target: username, Outcome: "failure", Summary: "failed password login for " + username, Metadata: map[string]any{"reason": "invalid_credentials"}})
		if isJSON {
			writeAPIError(w, http.StatusUnauthorized, "invalid_credentials", "Invalid username or password")
			return
		}
		h.renderAuth(w, r, "login.html", map[string]any{
			"Title": "Datey - Login",
			"Error": "Invalid username or password",
			"Next":  next,
			"FormData": map[string]string{
				"Username": username,
			},
		})
		return
	}

	// Successful login — reset the rate-limit counter.
	h.loginLimiter.reset(rlKey)

	token, err := h.sessions.Create(r.Context(), u.ID)
	if err != nil {
		slog.Error("login: create session", "error", err)
		h.renderError(w, r, http.StatusInternalServerError)
		return
	}

	h.sessions.SetCookie(w, token, oidcSecure(r))
	h.auditEvent(r, auditlog.Event{ActorID: u.ID, ActorUsername: username, ActorRole: string(u.Role), ActorType: auditActorTypeForRole(u.Role), AuthMethod: "password", Action: "auth.login_success", TargetType: "user", TargetID: strconv.Itoa(u.ID), Target: username, Outcome: "success", Summary: auditActorLabelName(username) + " logged in with password"})
	if isJSON {
		writeAPIJSON(w, http.StatusOK, UserDTO{ID: u.ID, Username: u.Username, Role: string(u.Role), LinkedPersonID: u.LinkedPersonID})
		return
	}
	if next != "" {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	actor := ""
	if u := UserFromContext(r.Context()); u != nil {
		actor = u.Username
	}
	token, err := session.ReadCookie(r)
	if err == nil && token != "" {
		if err := h.sessions.Delete(r.Context(), token); err != nil {
			slog.Warn("logout: delete session", "error", err)
		}
	}
	var logoutID int
	if u := UserFromContext(r.Context()); u != nil {
		logoutID = u.ID
	}
	h.auditEvent(r, auditlog.Event{ActorID: logoutID, ActorUsername: actor, ActorType: "user", AuthMethod: "session", Action: "auth.logout", TargetType: "user", TargetID: func() string {
		if logoutID > 0 {
			return strconv.Itoa(logoutID)
		}
		return ""
	}(), Target: actor, Outcome: "success", Summary: auditActorLabelName(actor) + " logged out"})
	session.ClearCookie(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (h *Handler) setupPage(w http.ResponseWriter, r *http.Request) {
	exists, err := h.users.Exists(r.Context())
	if err == nil && exists {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}

	h.renderAuth(w, r, "setup.html", map[string]any{
		"Title": "Datey - Setup",
	})
}

func (h *Handler) setupCreate(w http.ResponseWriter, r *http.Request) {
	exists, _ := h.users.Exists(r.Context())
	if exists {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	username := r.FormValue("username")
	password := r.FormValue("password")

	if username == "" {
		h.renderAuth(w, r, "setup.html", map[string]any{
			"Title": "Datey - Setup",
			"Error": "Username is required",
			"FormData": map[string]string{
				"Username": username,
			},
		})
		return
	}

	if len(password) < 8 {
		h.renderAuth(w, r, "setup.html", map[string]any{
			"Title": "Datey - Setup",
			"Error": "Password must be at least 8 characters",
			"FormData": map[string]string{
				"Username": username,
			},
		})
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		slog.Error("setup: hash password", "error", err)
		h.renderError(w, r, http.StatusInternalServerError)
		return
	}

	created, err := h.users.Create(r.Context(), username, string(hash), user.RoleAdmin)
	if err != nil {
		slog.Error("setup: create admin user", "error", err, "username", username)
		h.renderAuth(w, r, "setup.html", map[string]any{
			"Title": "Datey - Setup",
			"Error": "Failed to create admin user. Please try again.",
			"FormData": map[string]string{
				"Username": username,
			},
		})
		return
	}

	h.auditEvent(r, auditlog.Event{ActorID: created.ID, ActorUsername: username, ActorRole: string(user.RoleAdmin), ActorType: "admin", AuthMethod: "password", Action: "auth.setup", TargetType: "user", TargetID: strconv.Itoa(created.ID), Target: username, Outcome: "success", Summary: username + " created the first admin account"})
	slog.Info("admin user created", "username", username)
	http.Redirect(w, r, "/login?success=Admin+account+created.+Please+log+in.", http.StatusSeeOther)
}
