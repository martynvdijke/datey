package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/datey/datey/internal/auditlog"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/datey/datey/internal/db"
)

const (
	// mobileAuthCodeTTL is how long the one-time handoff code stays valid after
	// the OIDC callback redirects back to the app.
	mobileAuthCodeTTL = 2 * time.Minute
	// mobileAuthCallbackURL is the custom scheme/host registered by the Android
	// app in its AndroidManifest.xml.
	mobileAuthCallbackURL = "datey://auth"
)

var (
	errMobileCodeInvalid = errors.New("invalid mobile auth code")
)

const mobileAuthCodesDDL = `CREATE TABLE IF NOT EXISTS mobile_auth_codes (
	code_hash TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL,
	created_at DATETIME NOT NULL,
	expires_at DATETIME NOT NULL,
	used_at DATETIME NULL
)`

func hashMobileAuthCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

func (h *Handler) mobileAuthDB() (*sql.DB, error) {
	conn, ok := db.SQLDB(h.client)
	if !ok {
		return nil, errors.New("mobile auth: no SQL database handle registered")
	}
	return conn, nil
}

func ensureMobileAuthTable(ctx context.Context, conn *sql.DB) error {
	if _, err := conn.ExecContext(ctx, mobileAuthCodesDDL); err != nil {
		return fmt.Errorf("ensure mobile_auth_codes table: %w", err)
	}
	return nil
}

func isSQLiteBusy(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked") ||
		strings.Contains(msg, "database is busy") ||
		strings.Contains(msg, "sqlite_busy")
}

// createMobileAuthCode issues a one-time code for userID. Only the SHA-256 hash
// is stored; the raw code (32 random bytes, base64url without padding) is
// returned to the caller exactly once.
func (h *Handler) createMobileAuthCode(ctx context.Context, userID int) (string, error) {
	conn, err := h.mobileAuthDB()
	if err != nil {
		return "", err
	}
	if err := ensureMobileAuthTable(ctx, conn); err != nil {
		return "", err
	}

	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate mobile auth code: %w", err)
	}
	code := base64.RawURLEncoding.EncodeToString(b)
	now := time.Now().UTC()

	// Opportunistic cleanup of expired rows; failure must not block login.
	if _, err := conn.ExecContext(ctx, `DELETE FROM mobile_auth_codes WHERE expires_at < ?`, now); err != nil {
		slog.Warn("mobile auth: cleanup expired codes", "error", err)
	}
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO mobile_auth_codes(code_hash, user_id, created_at, expires_at, used_at)
		 VALUES (?, ?, ?, ?, NULL)`,
		hashMobileAuthCode(code), userID, now, now.Add(mobileAuthCodeTTL),
	); err != nil {
		return "", fmt.Errorf("store mobile auth code: %w", err)
	}
	return code, nil
}

// consumeMobileAuthCode atomically marks a one-time code as used and returns
// its user ID. The conditional UPDATE makes redemption single-use even when
// two exchange requests race; expired codes are never accepted.
func (h *Handler) consumeMobileAuthCode(ctx context.Context, code string) (int, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return 0, errMobileCodeInvalid
	}
	conn, err := h.mobileAuthDB()
	if err != nil {
		return 0, err
	}
	if err := ensureMobileAuthTable(ctx, conn); err != nil {
		return 0, err
	}

	now := time.Now().UTC()
	hash := hashMobileAuthCode(code)
	var res sql.Result
	for attempt := 0; ; attempt++ {
		res, err = conn.ExecContext(ctx,
			`UPDATE mobile_auth_codes SET used_at = ?
			 WHERE code_hash = ? AND used_at IS NULL AND expires_at > ?`,
			now, hash, now,
		)
		if err != nil && isSQLiteBusy(err) && attempt < 50 {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		break
	}
	if err != nil {
		return 0, fmt.Errorf("consume mobile auth code: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("consume mobile auth code: %w", err)
	}
	if affected != 1 {
		return 0, errMobileCodeInvalid
	}

	var userID int
	if err := conn.QueryRowContext(ctx,
		`SELECT user_id FROM mobile_auth_codes WHERE code_hash = ?`, hash,
	).Scan(&userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, errMobileCodeInvalid
		}
		return 0, fmt.Errorf("load mobile auth code: %w", err)
	}
	return userID, nil
}

// mobileAuthExchange trades a one-time OIDC handoff code for a normal session
// cookie and returns the session token JSON. It is intentionally unauthenticated:
// the code itself proves the OIDC login already happened.
func (h *Handler) mobileAuthExchange(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	var req struct {
		Code string `json:"code"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	if err := dec.Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "Invalid JSON body")
		return
	}
	if strings.TrimSpace(req.Code) == "" {
		writeAPIError(w, http.StatusBadRequest, "validation", "A sign-in code is required")
		return
	}

	userID, err := h.consumeMobileAuthCode(r.Context(), req.Code)
	if err != nil {
		if errors.Is(err, errMobileCodeInvalid) {
			h.auditEvent(r, auditlog.Event{ActorUsername: "mobile", ActorType: "anonymous", AuthMethod: "mobile_code", Action: "auth.login_failure", TargetType: "user", Target: "mobile", Outcome: "failure", Summary: "mobile auth exchange failed", Metadata: map[string]any{"reason": "invalid_code"}})
			writeAPIError(w, http.StatusBadRequest, "invalid_code", "Invalid or expired sign-in code")
			return
		}
		slog.Error("mobile auth: consume code", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not complete sign-in")
		return
	}

	u, err := h.users.GetByID(r.Context(), userID)
	if err != nil {
		writeAPIError(w, http.StatusForbidden, "inactive_user", "Account is not active")
		return
	}

	raw, err := h.sessions.Create(r.Context(), u.ID)
	if err != nil {
		slog.Error("mobile auth: create session", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not create session")
		return
	}
	h.sessions.SetCookie(w, raw, oidcSecure(r))
	h.auditEvent(r, auditlog.Event{ActorID: u.ID, ActorUsername: u.Username, ActorRole: string(u.Role), ActorType: auditActorTypeForRole(u.Role), AuthMethod: "mobile_code", Action: "auth.login_success", TargetType: "user", TargetID: strconv.Itoa(u.ID), Target: u.Username, Outcome: "success", Summary: auditActorLabelName(u.Username) + " logged in via mobile handoff"})
	writeAPIJSON(w, http.StatusOK, map[string]string{"session": raw})
}
