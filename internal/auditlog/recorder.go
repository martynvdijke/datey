package auditlog

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/datey/datey/ent"
	"github.com/datey/datey/internal/repository"
)

const (
	maxUserAgentLen = 256
	maxSummaryLen   = 512
	maxTargetLen    = 256
	maxMetadataLen  = 8192
	maxStringLen    = 512
)

type Repo interface {
	Append(ctx context.Context, e *ent.AuditEntry) (*ent.AuditEntry, error)
}

type Recorder struct {
	repo    Repo
	trusted []*net.IPNet
}

// Event is the rich audit record shape. Zero values are filled from the
// request context, headers and client address by RecordEvent.
type Event struct {
	CreatedAt     time.Time
	ActorID       int
	ActorUsername string
	ActorType     string
	ActorRole     string
	AuthMethod    string
	Action        string
	TargetType    string
	TargetID      string
	Target        string
	Summary       string
	Outcome       string
	Metadata      map[string]any
	IP            string
	UserAgent     string
}

// New creates a recorder that trusts no forwarding headers (RemoteAddr only).
func New(repo Repo) *Recorder {
	return &Recorder{repo: repo}
}

// NewWithTrustedProxies creates a recorder that accepts X-Forwarded-For /
// X-Real-IP only when the direct peer (RemoteAddr) is in the trusted list.
// The list accepts comma-separated IPs, CIDRs, "loopback", "private" and "any".
func NewWithTrustedProxies(repo Repo, proxies string) *Recorder {
	return &Recorder{repo: repo, trusted: ParseTrustedProxies(proxies)}
}

func NewFromClient(client *ent.Client) *Recorder {
	return New(repository.NewAuditEntryRepository(client))
}

func NewFromClientWithTrustedProxies(client *ent.Client, proxies string) *Recorder {
	return NewWithTrustedProxies(repository.NewAuditEntryRepository(client), proxies)
}

// ParseTrustedProxies expands the AUDIT_TRUSTED_PROXIES env syntax into nets.
func ParseTrustedProxies(spec string) []*net.IPNet {
	var nets []*net.IPNet
	for _, raw := range strings.Split(spec, ",") {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			continue
		}
		switch s {
		case "any", "*":
			nets = append(nets, mustCIDR("0.0.0.0/0"), mustCIDR("::/0"))
		case "loopback":
			nets = append(nets, mustCIDR("127.0.0.0/8"), mustCIDR("::1/128"))
		case "private":
			nets = append(nets, mustCIDR("10.0.0.0/8"), mustCIDR("172.16.0.0/12"), mustCIDR("192.168.0.0/16"), mustCIDR("fc00::/7"))
		default:
			if strings.Contains(s, "/") {
				if _, n, err := net.ParseCIDR(s); err == nil {
					nets = append(nets, n)
				}
				continue
			}
			if ip := net.ParseIP(s); ip != nil {
				if ip.To4() != nil {
					nets = append(nets, mustCIDR(ip.String()+"/32"))
				} else {
					nets = append(nets, mustCIDR(ip.String()+"/128"))
				}
			}
		}
	}
	return nets
}

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

type contextKey string

func actorUserFromContext(ctx context.Context) *ent.User {
	if u, ok := ctx.Value(contextKey("user")).(*ent.User); ok && u != nil {
		return u
	}
	if u := findUserInContext(ctx); u != nil {
		return u
	}
	return nil
}

func findUserInContext(ctx context.Context) *ent.User {
	if v := ctx.Value("user"); v != nil {
		if u, ok := v.(*ent.User); ok && u != nil {
			return u
		}
	}
	return nil
}

// ContextWithUser stores user under the auditlog key for consistent extraction.
func ContextWithUser(ctx context.Context, u *ent.User) context.Context {
	return context.WithValue(ctx, contextKey("user"), u)
}

// ContextWithAuthMethod lets auth handlers tell the recorder how the request
// (or login flow) was authenticated, e.g. "oidc" or "password".
func ContextWithAuthMethod(ctx context.Context, method string) context.Context {
	return context.WithValue(ctx, contextKey("auth_method"), method)
}

func authMethodFromContext(ctx context.Context, r *http.Request) string {
	if v, ok := ctx.Value(contextKey("auth_method")).(string); ok && v != "" {
		return v
	}
	if u := actorUserFromContext(ctx); u != nil {
		if r != nil && strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			return "api_token"
		}
		return "session"
	}
	return "none"
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// Record writes a legacy-style entry and fills the extended columns from the
// request context.
func (r *Recorder) Record(req *http.Request, action, target string) {
	if r == nil || r.repo == nil || req == nil {
		return
	}
	r.RecordEvent(req, Event{Action: action, Target: target})
}

// RecordEvent writes a full audit entry, deriving actor, IP, user agent and
// outcome defaults from the request.
func (r *Recorder) RecordEvent(req *http.Request, ev Event) {
	if r == nil || r.repo == nil || req == nil {
		return
	}
	ctx := req.Context()
	u := actorUserFromContext(ctx)
	if ev.ActorUsername == "" {
		if u != nil {
			ev.ActorUsername = u.Username
		} else {
			ev.ActorUsername = "anonymous"
		}
	}
	if ev.ActorID == 0 && u != nil && (ev.ActorUsername == u.Username || ev.ActorUsername == "") {
		ev.ActorID = u.ID
	}
	if ev.ActorRole == "" && u != nil && ev.ActorUsername == u.Username {
		ev.ActorRole = string(u.Role)
	}
	if ev.ActorType == "" {
		switch {
		case ev.ActorUsername == "system":
			ev.ActorType = "system"
		case ev.ActorUsername == "anonymous":
			ev.ActorType = "anonymous"
		case ev.ActorRole == "admin":
			ev.ActorType = "admin"
		case u != nil:
			ev.ActorType = "user"
		default:
			ev.ActorType = "user"
		}
	}
	if ev.AuthMethod == "" {
		ev.AuthMethod = authMethodFromContext(ctx, req)
	}
	if ev.Outcome == "" {
		ev.Outcome = "success"
	}
	if ev.IP == "" {
		ev.IP = clientIP(req, r.trusted)
	}
	if ev.UserAgent == "" {
		ev.UserAgent = truncate(req.UserAgent(), maxUserAgentLen)
	}
	if ev.TargetID == "" && ev.TargetType != "" && ev.Target != "" {
		ev.TargetID = ev.Target
	}
	if ev.Target == "" {
		ev.Target = ev.TargetID
	}
	if ev.Summary == "" {
		ev.Summary = truncate(fmt.Sprintf("%s %s %s", ev.ActorUsername, ev.Action, ev.Target), maxSummaryLen)
	}
	entry := buildEntry(ev, sanitizeMetadata(ev.Metadata))
	if _, err := r.repo.Append(ctx, entry); err != nil {
		slog.Warn("audit log append failed", "action", ev.Action, "actor", ev.ActorUsername, "error", err)
	}
}

// RecordWithActor keeps the old explicit-actor signature for system/background
// code paths.
func (r *Recorder) RecordWithActor(ctx context.Context, actor, ip, action, target string) {
	if r == nil || r.repo == nil {
		return
	}
	if actor == "" {
		actor = "system"
	}
	ev := Event{
		CreatedAt:     time.Now(),
		ActorUsername: actor,
		ActorType:     "user",
		AuthMethod:    "none",
		Action:        action,
		Target:        target,
		TargetID:      target,
		Outcome:       "success",
		IP:            ip,
		Summary:       truncate(fmt.Sprintf("%s %s %s", actor, action, target), maxSummaryLen),
	}
	if actor == "system" {
		ev.ActorType = "system"
	}
	if _, err := r.repo.Append(ctx, buildEntry(ev, "")); err != nil {
		slog.Warn("audit log append failed", "action", action, "actor", actor, "error", err)
	}
}

func buildEntry(ev Event, metadata string) *ent.AuditEntry {
	created := ev.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	return &ent.AuditEntry{
		CreatedAt:     created,
		ActorUsername: truncate(ev.ActorUsername, 255),
		ActorUserID:   ev.ActorID,
		ActorType:     ev.ActorType,
		ActorRole:     ev.ActorRole,
		AuthMethod:    ev.AuthMethod,
		Action:        ev.Action,
		Target:        truncate(ev.Target, maxTargetLen),
		TargetType:    ev.TargetType,
		TargetID:      truncate(ev.TargetID, maxTargetLen),
		SourceIP:      ev.IP,
		UserAgent:     truncate(ev.UserAgent, maxUserAgentLen),
		Outcome:       ev.Outcome,
		Summary:       truncate(ev.Summary, maxSummaryLen),
		Metadata:      metadata,
	}
}

// sanitizeMetadata redacts secrets and bounds the serialized JSON. Only safe
// structured values should ever be placed in audit metadata.
func sanitizeMetadata(m map[string]any) string {
	if len(m) == 0 {
		return ""
	}
	clean := sanitizeValue(m, 0)
	b, err := json.Marshal(clean)
	if err != nil {
		return ""
	}
	s := string(b)
	if len(s) > maxMetadataLen {
		return ""
	}
	return s
}

var sensitiveKeyParts = []string{
	"password", "passwd", "secret", "token", "cookie", "authorization",
	"credential", "apikey", "api_key", "api-key", "private_key", "privatekey",
	"service_account", "serviceaccount", "fcm", "session", "otp", "totp",
	"recovery_code", "backup_code", "client_secret", "refresh",
}

func isSensitiveKey(k string) bool {
	lk := strings.ToLower(k)
	for _, p := range sensitiveKeyParts {
		if strings.Contains(lk, p) {
			return true
		}
	}
	return false
}

func sanitizeValue(v any, depth int) any {
	if depth > 4 {
		return "[truncated]"
	}
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if isSensitiveKey(k) {
				out[k] = "[redacted]"
				continue
			}
			out[k] = sanitizeValue(val, depth+1)
		}
		return out
	case []any:
		if len(t) > 50 {
			t = t[:50]
		}
		out := make([]any, 0, len(t))
		for _, val := range t {
			out = append(out, sanitizeValue(val, depth+1))
		}
		return out
	case []string:
		if len(t) > 50 {
			t = t[:50]
		}
		out := make([]string, 0, len(t))
		for _, val := range t {
			out = append(out, truncate(val, maxStringLen))
		}
		return out
	case string:
		return truncate(t, maxStringLen)
	default:
		return v
	}
}

func peerIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	host = strings.TrimSpace(host)
	host = strings.Trim(host, "[]")
	// Strip zone ID from IPv6 link-local addresses.
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	return host
}

func isTrusted(ip net.IP, trusted []*net.IPNet) bool {
	if ip == nil {
		return false
	}
	for _, n := range trusted {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// clientIP resolves the client address. Forwarding headers are honoured only
// when the direct peer (RemoteAddr) is listed in trusted proxies; otherwise the
// peer host is returned. When trusted, X-Forwarded-For is walked right-to-left
// and the first address not belonging to a trusted proxy is returned.
func clientIP(r *http.Request, trusted []*net.IPNet) string {
	host := peerIP(r)
	if len(trusted) == 0 || !isTrusted(net.ParseIP(host), trusted) {
		return host
	}
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		var firstValid string
		for i := len(parts) - 1; i >= 0; i-- {
			ipStr := strings.TrimSpace(parts[i])
			ip := net.ParseIP(ipStr)
			if ip == nil {
				continue
			}
			if firstValid == "" {
				firstValid = ip.String()
			}
			if !isTrusted(ip, trusted) {
				return ip.String()
			}
		}
		if firstValid != "" {
			return firstValid
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		if ip := net.ParseIP(xri); ip != nil {
			return ip.String()
		}
	}
	return host
}

// ClientIP exposes the trusted-proxy-aware resolver using the secure default
// (RemoteAddr only).
func ClientIP(r *http.Request) string { return clientIP(r, nil) }
