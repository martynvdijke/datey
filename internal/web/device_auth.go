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
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/datey/datey/internal/db"
)

const (
	// deviceAuthorizationTTL is how long the companion has to approve a
	// 6-character pairing request before it expires.
	deviceAuthorizationTTL = 600 * time.Second
	// devicePollInterval is the minimum interval, in seconds, clients should
	// wait between polls.
	devicePollInterval = 2

	deviceUserCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	deviceUserCodeLen      = 6
	deviceCodeBytes        = 32
	deviceNameMaxRunes     = 200
	deviceTerminalRetain   = 24 * time.Hour
)

var (
	errDeviceCodeInvalid = errors.New("device code invalid")
	errDeviceCodeExpired = errors.New("device code expired")
	errDeviceCodeDenied  = errors.New("device code denied")
)

const deviceAuthorizationsDDL = `CREATE TABLE IF NOT EXISTS device_authorizations (
	device_code_hash TEXT PRIMARY KEY,
	user_code_hash TEXT NOT NULL UNIQUE,
	device_name TEXT NOT NULL DEFAULT '',
	ip TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	user_id INTEGER NULL,
	approved_at INTEGER NULL,
	denied_at INTEGER NULL,
	consumed_at INTEGER NULL,
	last_polled_at INTEGER NULL
)`

const deviceAuthorizationsIndexDDL = `CREATE INDEX IF NOT EXISTS idx_device_authorizations_expires_at ON device_authorizations(expires_at)`

// hashDeviceSecret returns the lowercase hex SHA-256 of a secret. Only hashes
// of the device code and normalized user code are ever stored.
func hashDeviceSecret(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

// normalizeDeviceUserCode canonicalizes a user-entered 6-character code:
// uppercase, strip whitespace, '-' and '_', then require exactly 6 characters
// from the unambiguous alphabet.
func normalizeDeviceUserCode(raw string) (string, bool) {
	var b strings.Builder
	for _, r := range strings.ToUpper(raw) {
		switch r {
		case ' ', '\t', '\n', '\r', '-', '_':
			continue
		}
		if r > 0x7f || !strings.ContainsRune(deviceUserCodeAlphabet, r) {
			return "", false
		}
		b.WriteRune(r)
	}
	code := b.String()
	if len(code) != deviceUserCodeLen {
		return "", false
	}
	return code, true
}

func generateDeviceUserCode() (string, error) {
	max := big.NewInt(int64(len(deviceUserCodeAlphabet)))
	var b strings.Builder
	for i := 0; i < deviceUserCodeLen; i++ {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("generate device user code: %w", err)
		}
		b.WriteByte(deviceUserCodeAlphabet[n.Int64()])
	}
	return b.String(), nil
}

func generateDeviceCode() (string, error) {
	b := make([]byte, deviceCodeBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate device code: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (h *Handler) deviceAuthDB() (*sql.DB, error) {
	conn, ok := db.SQLDB(h.client)
	if !ok {
		return nil, errors.New("device auth: no SQL database handle registered")
	}
	return conn, nil
}

func ensureDeviceAuthTable(ctx context.Context, conn *sql.DB) error {
	if _, err := conn.ExecContext(ctx, deviceAuthorizationsDDL); err != nil {
		return fmt.Errorf("ensure device_authorizations table: %w", err)
	}
	if _, err := conn.ExecContext(ctx, deviceAuthorizationsIndexDDL); err != nil {
		return fmt.Errorf("ensure device_authorizations index: %w", err)
	}
	return nil
}

func isUniqueConstraint(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") || strings.Contains(msg, "constraint failed: unique")
}

// execDeviceSQL retries transient SQLite busy errors from concurrent polls.
func execDeviceSQL(ctx context.Context, conn *sql.DB, query string, args ...any) (sql.Result, error) {
	for attempt := 0; ; attempt++ {
		res, err := conn.ExecContext(ctx, query, args...)
		if err != nil && isSQLiteBusy(err) && attempt < 50 {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		return res, err
	}
}

// cleanupDeviceAuthorizations removes expired rows (except keepHash, which the
// caller may still need to report as expired) and prunes terminal rows that
// ended more than 24 hours ago.
func cleanupDeviceAuthorizations(ctx context.Context, conn *sql.DB, now int64, keepHash string) {
	if _, err := execDeviceSQL(ctx, conn,
		`DELETE FROM device_authorizations WHERE expires_at <= ? AND device_code_hash <> ?`,
		now, keepHash,
	); err != nil {
		slog.Warn("device auth: cleanup expired rows", "error", err)
	}
	if _, err := execDeviceSQL(ctx, conn,
		`DELETE FROM device_authorizations
		 WHERE (approved_at IS NOT NULL OR denied_at IS NOT NULL OR consumed_at IS NOT NULL)
		   AND COALESCE(consumed_at, denied_at, approved_at, created_at) <= ?`,
		now-int64(deviceTerminalRetain.Seconds()),
	); err != nil {
		slog.Warn("device auth: prune terminal rows", "error", err)
	}
}

func deviceClientIP(r *http.Request) string {
	ip := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(ip); err == nil {
		ip = host
	}
	if len(ip) > 100 {
		ip = ip[:100]
	}
	return ip
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

func deviceNameForRequest(provided string, r *http.Request) string {
	name := strings.TrimSpace(provided)
	if name == "" {
		name = strings.TrimSpace(r.UserAgent())
	}
	if name == "" {
		name = strings.TrimSpace(r.Host)
	}
	if name == "" {
		name = "Unknown device"
	}
	return truncateRunes(name, deviceNameMaxRunes)
}

func (h *Handler) deviceVerificationURI(r *http.Request) string {
	base := strings.TrimRight(strings.TrimSpace(h.cfg.AppURL), "/")
	if base == "" {
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		host := strings.TrimSpace(r.Host)
		if host == "" {
			host = "localhost"
		}
		base = scheme + "://" + host
	}
	return base + "/auth/device"
}

func writeDeviceError(w http.ResponseWriter, status int, code, description string) {
	writeAPIJSON(w, status, map[string]string{
		"error":             code,
		"error_description": description,
	})
}

type deviceAuthRow struct {
	DeviceName   string
	IP           string
	CreatedAt    int64
	ExpiresAt    int64
	UserID       sql.NullInt64
	ApprovedAt   sql.NullInt64
	DeniedAt     sql.NullInt64
	ConsumedAt   sql.NullInt64
	LastPolledAt sql.NullInt64
}

const deviceAuthColumns = `device_name, ip, created_at, expires_at, user_id, approved_at, denied_at, consumed_at, last_polled_at`

func scanDeviceAuthRow(scanner interface{ Scan(...any) error }) (*deviceAuthRow, error) {
	var row deviceAuthRow
	if err := scanner.Scan(
		&row.DeviceName, &row.IP, &row.CreatedAt, &row.ExpiresAt,
		&row.UserID, &row.ApprovedAt, &row.DeniedAt, &row.ConsumedAt, &row.LastPolledAt,
	); err != nil {
		return nil, err
	}
	return &row, nil
}

func getDeviceAuthByDeviceHash(ctx context.Context, conn *sql.DB, hash string) (*deviceAuthRow, error) {
	row, err := scanDeviceAuthRow(conn.QueryRowContext(ctx,
		`SELECT `+deviceAuthColumns+` FROM device_authorizations WHERE device_code_hash = ?`, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return row, nil
}

func getDeviceAuthByUserCodeHash(ctx context.Context, conn *sql.DB, hash string) (*deviceAuthRow, error) {
	row, err := scanDeviceAuthRow(conn.QueryRowContext(ctx,
		`SELECT `+deviceAuthColumns+` FROM device_authorizations WHERE user_code_hash = ?`, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return row, nil
}

type deviceStartResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// deviceStart begins a 6-character device pairing request. It is public: the
// companion app has no credentials yet. Only SHA-256 hashes of both codes are
// stored.
func (h *Handler) deviceStart(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ip := deviceClientIP(r)

	if allowed, retryAfter := h.deviceStartHourLimiter.allow(ip); !allowed {
		setRetryAfter(w, retryAfter)
		writeDeviceError(w, http.StatusTooManyRequests, "rate_limited", "Too many pairing requests. Try again later.")
		return
	}
	if allowed, retryAfter := h.deviceStartBurstLimiter.allow(ip); !allowed {
		setRetryAfter(w, retryAfter)
		writeDeviceError(w, http.StatusTooManyRequests, "rate_limited", "Too many pairing requests. Try again shortly.")
		return
	}

	var body struct {
		DeviceName string `json:"device_name"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeDeviceError(w, http.StatusBadRequest, "invalid_request", "The request body must be a JSON object.")
		return
	}
	deviceName := deviceNameForRequest(body.DeviceName, r)

	ctx := r.Context()
	conn, err := h.deviceAuthDB()
	if err != nil {
		slog.Error("device auth: db handle", "error", err)
		writeDeviceError(w, http.StatusInternalServerError, "server_error", "Could not start pairing.")
		return
	}
	if err := ensureDeviceAuthTable(ctx, conn); err != nil {
		slog.Error("device auth: ensure table", "error", err)
		writeDeviceError(w, http.StatusInternalServerError, "server_error", "Could not start pairing.")
		return
	}

	deviceCode, err := generateDeviceCode()
	if err != nil {
		slog.Error("device auth: generate device code", "error", err)
		writeDeviceError(w, http.StatusInternalServerError, "server_error", "Could not start pairing.")
		return
	}
	deviceCodeHash := hashDeviceSecret(deviceCode)
	now := time.Now().UTC().Unix()
	expiresAt := now + int64(deviceAuthorizationTTL.Seconds())
	cleanupDeviceAuthorizations(ctx, conn, now, "")

	var userCode string
	inserted := false
	for attempt := 0; attempt < 3; attempt++ {
		generated, err := generateDeviceUserCode()
		if err != nil {
			slog.Error("device auth: generate user code", "error", err)
			writeDeviceError(w, http.StatusInternalServerError, "server_error", "Could not start pairing.")
			return
		}
		userCode = generated
		_, err = execDeviceSQL(ctx, conn,
			`INSERT INTO device_authorizations
			 (device_code_hash, user_code_hash, device_name, ip, created_at, expires_at)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			deviceCodeHash, hashDeviceSecret(userCode), deviceName, ip, now, expiresAt,
		)
		if err == nil {
			inserted = true
			break
		}
		if isUniqueConstraint(err) {
			continue
		}
		slog.Error("device auth: store authorization", "error", err)
		writeDeviceError(w, http.StatusInternalServerError, "server_error", "Could not start pairing.")
		return
	}
	if !inserted {
		slog.Error("device auth: could not allocate unique user code")
		writeDeviceError(w, http.StatusInternalServerError, "server_error", "Could not start pairing.")
		return
	}

	verificationURI := h.deviceVerificationURI(r)
	h.auditEvent(r, auditlog.Event{ActorUsername: "anonymous", ActorType: "anonymous", AuthMethod: "device", Action: "device.auth.start", TargetType: "device", Outcome: "success", Summary: "device pairing started", Metadata: map[string]any{"device_name": deviceName, "ip": ip}})
	writeAPIJSON(w, http.StatusOK, deviceStartResponse{
		DeviceCode:              deviceCode,
		UserCode:                userCode,
		VerificationURI:         verificationURI,
		VerificationURIComplete: verificationURI + "?code=" + url.QueryEscape(userCode),
		ExpiresIn:               int(deviceAuthorizationTTL.Seconds()),
		Interval:                devicePollInterval,
	})
}

func setRetryAfter(w http.ResponseWriter, retryAfter time.Duration) {
	secs := int(retryAfter.Seconds()) + 1
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
}

// devicePoll checks a pending device request and, once approved, consumes it
// atomically and issues a normal Datey session cookie + CSRF token.
func (h *Handler) devicePoll(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ip := deviceClientIP(r)
	if allowed, retryAfter := h.devicePollLimiter.allow(ip); !allowed {
		setRetryAfter(w, retryAfter)
		writeDeviceError(w, http.StatusTooManyRequests, "rate_limited", "Too many pairing polls. Slow down.")
		return
	}

	var body struct {
		DeviceCode string `json:"device_code"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeDeviceError(w, http.StatusBadRequest, "invalid_request", "The request body must be a JSON object.")
		return
	}
	deviceCode := strings.TrimSpace(body.DeviceCode)
	if deviceCode == "" {
		writeDeviceError(w, http.StatusBadRequest, "invalid_request", "device_code is required.")
		return
	}

	ctx := r.Context()
	conn, err := h.deviceAuthDB()
	if err != nil {
		slog.Error("device auth: db handle", "error", err)
		writeDeviceError(w, http.StatusInternalServerError, "server_error", "Could not check pairing.")
		return
	}
	if err := ensureDeviceAuthTable(ctx, conn); err != nil {
		slog.Error("device auth: ensure table", "error", err)
		writeDeviceError(w, http.StatusInternalServerError, "server_error", "Could not check pairing.")
		return
	}

	hash := hashDeviceSecret(deviceCode)
	now := time.Now().UTC().Unix()
	row, err := getDeviceAuthByDeviceHash(ctx, conn, hash)
	if err != nil {
		slog.Error("device auth: lookup poll", "error", err)
		writeDeviceError(w, http.StatusInternalServerError, "server_error", "Could not check pairing.")
		return
	}
	if row == nil || row.ConsumedAt.Valid {
		cleanupDeviceAuthorizations(ctx, conn, now, hash)
		writeDeviceError(w, http.StatusBadRequest, "invalid_grant", "This pairing request is invalid or was already used.")
		return
	}
	if row.DeniedAt.Valid {
		cleanupDeviceAuthorizations(ctx, conn, now, hash)
		writeDeviceError(w, http.StatusBadRequest, "access_denied", "This pairing request was denied.")
		return
	}
	if row.ExpiresAt <= now {
		// Keep the expired row briefly so the approval page can still show the
		// "expired" state and repeated polls keep returning expired_token.
		cleanupDeviceAuthorizations(ctx, conn, now, hash)
		writeDeviceError(w, http.StatusBadRequest, "expired_token", "This pairing request has expired. Start again.")
		return
	}

	if !row.ApprovedAt.Valid || !row.UserID.Valid {
		if row.LastPolledAt.Valid && now-row.LastPolledAt.Int64 < int64(devicePollInterval) {
			_, _ = execDeviceSQL(ctx, conn,
				`UPDATE device_authorizations SET last_polled_at = ? WHERE device_code_hash = ? AND consumed_at IS NULL`,
				now, hash)
			w.Header().Set("Retry-After", "5")
			writeDeviceError(w, http.StatusBadRequest, "slow_down", "Polling too quickly. Wait before trying again.")
			return
		}
		_, _ = execDeviceSQL(ctx, conn,
			`UPDATE device_authorizations SET last_polled_at = ? WHERE device_code_hash = ? AND consumed_at IS NULL`,
			now, hash)
		cleanupDeviceAuthorizations(ctx, conn, now, hash)
		w.Header().Set("Retry-After", strconv.Itoa(devicePollInterval))
		writeDeviceError(w, http.StatusBadRequest, "authorization_pending", "Waiting for approval in the browser.")
		return
	}

	// Approved: consume atomically before issuing any credential.
	res, err := execDeviceSQL(ctx, conn,
		`UPDATE device_authorizations SET consumed_at = ?, last_polled_at = ?
		 WHERE device_code_hash = ?
		   AND user_id IS NOT NULL
		   AND approved_at IS NOT NULL
		   AND denied_at IS NULL
		   AND consumed_at IS NULL
		   AND expires_at > ?`,
		now, now, hash, now)
	if err != nil {
		slog.Error("device auth: consume authorization", "error", err)
		writeDeviceError(w, http.StatusInternalServerError, "server_error", "Could not complete pairing.")
		return
	}
	affected, err := res.RowsAffected()
	if err != nil {
		slog.Error("device auth: consume rows affected", "error", err)
		writeDeviceError(w, http.StatusInternalServerError, "server_error", "Could not complete pairing.")
		return
	}
	if affected != 1 {
		// Approval changed under us: inspect the row to return the right error.
		current, lookupErr := getDeviceAuthByDeviceHash(ctx, conn, hash)
		if lookupErr != nil || current == nil || current.ConsumedAt.Valid {
			writeDeviceError(w, http.StatusBadRequest, "invalid_grant", "This pairing request is invalid or was already used.")
			return
		}
		switch {
		case current.DeniedAt.Valid:
			writeDeviceError(w, http.StatusBadRequest, "access_denied", "This pairing request was denied.")
		case current.ExpiresAt <= now:
			writeDeviceError(w, http.StatusBadRequest, "expired_token", "This pairing request has expired. Start again.")
		case current.ApprovedAt.Valid:
			writeDeviceError(w, http.StatusBadRequest, "invalid_grant", "This pairing request is invalid or was already used.")
		default:
			w.Header().Set("Retry-After", strconv.Itoa(devicePollInterval))
			writeDeviceError(w, http.StatusBadRequest, "authorization_pending", "Waiting for approval in the browser.")
		}
		return
	}

	u, err := h.users.GetByID(ctx, int(row.UserID.Int64))
	if err != nil {
		writeDeviceError(w, http.StatusBadRequest, "access_denied", "The approving account is no longer available.")
		return
	}

	rawToken, err := h.sessions.Create(ctx, u.ID)
	if err != nil {
		slog.Error("device auth: create session", "error", err)
		writeDeviceError(w, http.StatusInternalServerError, "server_error", "Could not create a session.")
		return
	}
	csrf, err := generateCSRFToken()
	if err != nil {
		slog.Error("device auth: generate csrf", "error", err)
		writeDeviceError(w, http.StatusInternalServerError, "server_error", "Could not create a session.")
		return
	}

	secure := oidcSecure(r)
	h.sessions.SetCookie(w, rawToken, secure)
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    csrf,
		Path:     "/",
		HttpOnly: false,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   60 * 60 * 24 * 30,
	})
	h.auditEvent(r, auditlog.Event{ActorID: u.ID, ActorUsername: u.Username, ActorRole: string(u.Role), ActorType: auditActorTypeForRole(u.Role), AuthMethod: "device", Action: "auth.login_success", TargetType: "device", TargetID: strconv.Itoa(u.ID), Target: u.Username, Outcome: "success", Summary: auditActorLabelName(u.Username) + " signed in via device pairing"})
	cleanupDeviceAuthorizations(ctx, conn, now, hash)

	email := ""
	if u.Email != nil {
		email = *u.Email
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"token":       rawToken,
		"token_type":  "Cookie",
		"cookie_name": "session",
		"csrf":        csrf,
		"expires_in":  int(h.sessions.TTL().Seconds()),
		"user": map[string]any{
			"id":       u.ID,
			"name":     u.Username,
			"username": u.Username,
			"email":    email,
			"role":     string(u.Role),
		},
	})
}

type devicePageData struct {
	State       string // entry, pending, approved, denied, expired, invalid, error
	Code        string // normalized 6-character code (prefilled in forms)
	CodeDisplay string // grouped display form, e.g. K7M-4QX
	Device      string
	IP          string
	RequestedAt string
	ExpiresAt   string
	Message     string
}

func formatDeviceCodeDisplay(code string) string {
	if len(code) == deviceUserCodeLen {
		return code[:3] + "-" + code[3:]
	}
	return code
}

func (h *Handler) renderDevicePage(w http.ResponseWriter, r *http.Request, status int, data devicePageData) {
	w.Header().Set("Cache-Control", "no-store")
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, r, "device.html", map[string]any{
		"Title": "Datey - Approve sign-in",
		"Data":  data,
	})
}

func devicePageDataForRow(row *deviceAuthRow, now int64) devicePageData {
	state := "pending"
	switch {
	case row.DeniedAt.Valid:
		state = "denied"
	case row.ApprovedAt.Valid:
		state = "approved"
	case row.ExpiresAt <= now:
		state = "expired"
	}
	return devicePageData{
		State:       state,
		Device:      row.DeviceName,
		IP:          row.IP,
		RequestedAt: time.Unix(row.CreatedAt, 0).UTC().Format("2006-01-02 15:04 UTC"),
		ExpiresAt:   time.Unix(row.ExpiresAt, 0).UTC().Format("15:04 UTC"),
	}
}

// deviceApprovalPage shows the signed-in browser half of the pairing flow. The
// code can be supplied in ?code= or typed into the manual entry forms.
func (h *Handler) deviceApprovalPage(w http.ResponseWriter, r *http.Request) {
	u := UserFromContext(r.Context())
	if u == nil {
		target := "/login?next=" + url.QueryEscape(safeNextPath(r.URL.RequestURI()))
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	raw := strings.TrimSpace(r.URL.Query().Get("code"))
	data := devicePageData{State: "entry"}
	status := http.StatusOK
	if raw != "" {
		code, ok := normalizeDeviceUserCode(raw)
		if !ok {
			data.State = "invalid"
			data.Code = truncateRunes(raw, 9)
			data.Message = "That sign-in code is not valid. Enter the 6 characters shown on your device."
			status = http.StatusBadRequest
		} else {
			data.Code = code
			data.CodeDisplay = formatDeviceCodeDisplay(code)
			ctx := r.Context()
			conn, err := h.deviceAuthDB()
			if err != nil {
				slog.Error("device auth: db handle", "error", err)
				h.renderDevicePage(w, r, http.StatusInternalServerError, devicePageData{
					State:   "error",
					Message: "The sign-in request could not be checked. Try again.",
				})
				return
			}
			if err := ensureDeviceAuthTable(ctx, conn); err != nil {
				slog.Error("device auth: ensure table", "error", err)
				h.renderDevicePage(w, r, http.StatusInternalServerError, devicePageData{
					State:   "error",
					Message: "The sign-in request could not be checked. Try again.",
				})
				return
			}
			row, err := getDeviceAuthByUserCodeHash(ctx, conn, hashDeviceSecret(code))
			if err != nil {
				slog.Error("device auth: lookup approval page", "error", err)
				h.renderDevicePage(w, r, http.StatusInternalServerError, devicePageData{
					State:   "error",
					Code:    code,
					Message: "The sign-in request could not be checked. Try again.",
				})
				return
			}
			if row == nil {
				data.State = "invalid"
				data.Message = "That sign-in code was not found. Check the code on your device and try again."
				status = http.StatusBadRequest
			} else {
				page := devicePageDataForRow(row, time.Now().UTC().Unix())
				page.Code = code
				page.CodeDisplay = formatDeviceCodeDisplay(code)
				data = page
				switch data.State {
				case "expired":
					data.Message = "This sign-in request has expired. Start again from the app."
					status = http.StatusBadRequest
				case "invalid":
					status = http.StatusBadRequest
				}
			}
		}
	}
	h.renderDevicePage(w, r, status, data)
}

// approveDeviceAuthorization binds a pending request to the signed-in user.
// Repeating an approval for the same user is idempotent.
func (h *Handler) approveDeviceAuthorization(ctx context.Context, userID int, code string) error {
	conn, err := h.deviceAuthDB()
	if err != nil {
		return err
	}
	if err := ensureDeviceAuthTable(ctx, conn); err != nil {
		return err
	}
	now := time.Now().UTC().Unix()
	hash := hashDeviceSecret(code)
	res, err := execDeviceSQL(ctx, conn,
		`UPDATE device_authorizations
		 SET user_id = ?, approved_at = ?
		 WHERE user_code_hash = ?
		   AND user_id IS NULL
		   AND approved_at IS NULL
		   AND denied_at IS NULL
		   AND consumed_at IS NULL
		   AND expires_at > ?`,
		userID, now, hash, now)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 1 {
		return nil
	}

	row, err := getDeviceAuthByUserCodeHash(ctx, conn, hash)
	if err != nil {
		return err
	}
	if row == nil {
		return errDeviceCodeInvalid
	}
	if row.DeniedAt.Valid {
		return errDeviceCodeDenied
	}
	if row.ExpiresAt <= now {
		return errDeviceCodeExpired
	}
	if row.ApprovedAt.Valid && row.UserID.Valid && row.UserID.Int64 == int64(userID) && !row.ConsumedAt.Valid {
		return nil
	}
	return errDeviceCodeInvalid
}

// denyDeviceAuthorization marks a still-pending request as denied.
func (h *Handler) denyDeviceAuthorization(ctx context.Context, code string) error {
	conn, err := h.deviceAuthDB()
	if err != nil {
		return err
	}
	if err := ensureDeviceAuthTable(ctx, conn); err != nil {
		return err
	}
	now := time.Now().UTC().Unix()
	hash := hashDeviceSecret(code)
	res, err := execDeviceSQL(ctx, conn,
		`UPDATE device_authorizations
		 SET denied_at = ?
		 WHERE user_code_hash = ?
		   AND approved_at IS NULL
		   AND consumed_at IS NULL`,
		now, hash)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 1 {
		return nil
	}

	row, err := getDeviceAuthByUserCodeHash(ctx, conn, hash)
	if err != nil {
		return err
	}
	if row == nil {
		return errDeviceCodeInvalid
	}
	if row.DeniedAt.Valid {
		return nil
	}
	if row.ApprovedAt.Valid {
		return errDeviceCodeInvalid
	}
	if row.ExpiresAt <= now {
		return errDeviceCodeExpired
	}
	return errDeviceCodeInvalid
}

func (h *Handler) deviceApprove(w http.ResponseWriter, r *http.Request) {
	u := UserFromContext(r.Context())
	if u == nil {
		http.Redirect(w, r, "/login?next="+url.QueryEscape(safeNextPath(r.URL.RequestURI())), http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	raw := strings.TrimSpace(r.FormValue("code"))
	key := strconv.Itoa(u.ID) + "|" + deviceClientIP(r)
	if allowed, retryAfter := h.deviceApproveLimiter.allow(key); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())+1))
		h.renderDevicePage(w, r, http.StatusTooManyRequests, devicePageData{
			State:   "error",
			Code:    raw,
			Message: "Too many failed approval attempts. Wait a few minutes before trying again.",
		})
		return
	}

	code, ok := normalizeDeviceUserCode(raw)
	if !ok {
		h.renderDevicePage(w, r, http.StatusBadRequest, devicePageData{
			State:   "invalid",
			Message: "That sign-in code is not valid. Enter the 6 characters shown on your device.",
		})
		return
	}
	data := devicePageData{Code: code, CodeDisplay: formatDeviceCodeDisplay(code)}
	if err := h.approveDeviceAuthorization(r.Context(), u.ID, code); err != nil {
		switch {
		case errors.Is(err, errDeviceCodeExpired):
			data.State = "expired"
			data.Message = "This sign-in request has expired. Start again from the app."
			h.renderDevicePage(w, r, http.StatusBadRequest, data)
		case errors.Is(err, errDeviceCodeDenied):
			data.State = "denied"
			data.Message = "This sign-in request was already cancelled."
			h.renderDevicePage(w, r, http.StatusBadRequest, data)
		case errors.Is(err, errDeviceCodeInvalid):
			data.State = "invalid"
			data.Message = "This sign-in code is no longer valid. It may have been used or approved by another account."
			h.renderDevicePage(w, r, http.StatusBadRequest, data)
		default:
			slog.Error("device auth: approve", "error", err)
			data.State = "error"
			data.Message = "The sign-in request could not be approved. Try again."
			h.renderDevicePage(w, r, http.StatusInternalServerError, data)
		}
		return
	}
	h.deviceApproveLimiter.reset(key)
	h.auditEvent(r, auditlog.Event{Action: "device.auth.approve", TargetType: "device", Target: strconv.Itoa(u.ID), Outcome: "success", Summary: auditActorLabelName(u.Username) + " approved a device pairing"})
	http.Redirect(w, r, "/auth/device?code="+url.QueryEscape(code)+"&status=approved", http.StatusSeeOther)
}

func (h *Handler) deviceDeny(w http.ResponseWriter, r *http.Request) {
	u := UserFromContext(r.Context())
	if u == nil {
		http.Redirect(w, r, "/login?next="+url.QueryEscape(safeNextPath(r.URL.RequestURI())), http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	raw := strings.TrimSpace(r.FormValue("code"))
	code, ok := normalizeDeviceUserCode(raw)
	if !ok {
		h.renderDevicePage(w, r, http.StatusBadRequest, devicePageData{
			State:   "invalid",
			Message: "That sign-in code is not valid. Enter the 6 characters shown on your device.",
		})
		return
	}
	data := devicePageData{Code: code, CodeDisplay: formatDeviceCodeDisplay(code)}
	if err := h.denyDeviceAuthorization(r.Context(), code); err != nil {
		switch {
		case errors.Is(err, errDeviceCodeExpired):
			data.State = "expired"
			data.Message = "This sign-in request has expired. Start again from the app."
			h.renderDevicePage(w, r, http.StatusBadRequest, data)
		case errors.Is(err, errDeviceCodeInvalid):
			data.State = "invalid"
			data.Message = "This sign-in request can no longer be cancelled."
			h.renderDevicePage(w, r, http.StatusBadRequest, data)
		default:
			slog.Error("device auth: deny", "error", err)
			data.State = "error"
			data.Message = "The sign-in request could not be cancelled. Try again."
			h.renderDevicePage(w, r, http.StatusInternalServerError, data)
		}
		return
	}
	h.auditEvent(r, auditlog.Event{Action: "device.auth.deny", TargetType: "device", Target: strconv.Itoa(u.ID), Outcome: "success", Summary: auditActorLabelName(u.Username) + " denied a device pairing"})
	http.Redirect(w, r, "/auth/device?code="+url.QueryEscape(code)+"&status=denied", http.StatusSeeOther)
}
