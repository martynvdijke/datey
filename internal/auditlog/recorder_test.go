package auditlog

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/datey/datey/ent"
	"github.com/datey/datey/ent/user"
)

type captureRepo struct {
	entries []*ent.AuditEntry
}

func (c *captureRepo) Append(ctx context.Context, e *ent.AuditEntry) (*ent.AuditEntry, error) {
	c.entries = append(c.entries, e)
	return e, nil
}

func TestRecordEventPopulatesAllFields(t *testing.T) {
	repo := &captureRepo{}
	r := New(repo)
	req := httptest.NewRequest("POST", "/people/5/gift-ideas", nil)
	req.RemoteAddr = "198.51.100.9:4321"
	req.Header.Set("User-Agent", strings.Repeat("A", 400))
	req = req.WithContext(ContextWithUser(req.Context(), &ent.User{
		ID:       12,
		Username: "alice",
		Role:     user.RoleAdmin,
	}))

	r.RecordEvent(req, Event{
		Action:     "gift_idea.create",
		TargetType: "gift_idea",
		TargetID:   "7",
		Outcome:    "success",
		Metadata: map[string]any{
			"title":    "Book",
			"password": "hunter2",
			"nested": map[string]any{
				"api_token": "tok_abcdef",
				"safe":      "ok",
			},
		},
	})

	if len(repo.entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(repo.entries))
	}
	e := repo.entries[0]
	if e.ActorUsername != "alice" || e.ActorUserID != 12 || e.ActorRole != "admin" || e.ActorType != "admin" {
		t.Errorf("actor snapshot wrong: %+v", e)
	}
	if e.AuthMethod != "session" {
		t.Errorf("auth_method = %q, want session", e.AuthMethod)
	}
	if e.SourceIP != "198.51.100.9" {
		t.Errorf("ip = %q", e.SourceIP)
	}
	if len(e.UserAgent) != maxUserAgentLen {
		t.Errorf("user agent len = %d, want %d", len(e.UserAgent), maxUserAgentLen)
	}
	if e.TargetType != "gift_idea" || e.TargetID != "7" || e.Target != "7" {
		t.Errorf("target fields wrong: %+v", e)
	}
	if e.Outcome != "success" || e.Summary == "" {
		t.Errorf("outcome/summary wrong: %+v", e)
	}
	for _, secret := range []string{"hunter2", "tok_abcdef"} {
		if strings.Contains(e.Metadata, secret) {
			t.Errorf("metadata leaked %q: %s", secret, e.Metadata)
		}
	}
	if !strings.Contains(e.Metadata, `"title":"Book"`) || !strings.Contains(e.Metadata, "[redacted]") {
		t.Errorf("metadata missing safe fields/redaction: %s", e.Metadata)
	}
}

func TestRecordEventBearerDetectionAndOutcomeDefault(t *testing.T) {
	repo := &captureRepo{}
	r := New(repo)
	req := httptest.NewRequest("POST", "/api/v1/people", nil)
	req.RemoteAddr = "192.0.2.1:1"
	req.Header.Set("Authorization", "Bearer secret-token")
	req = req.WithContext(ContextWithUser(req.Context(), &ent.User{ID: 4, Username: "bob", Role: user.RoleUser}))
	r.RecordEvent(req, Event{Action: "person.create", TargetType: "person", TargetID: "9"})
	e := repo.entries[0]
	if e.AuthMethod != "api_token" || e.ActorType != "user" || e.Outcome != "success" {
		t.Errorf("unexpected fields: auth=%q type=%q outcome=%q", e.AuthMethod, e.ActorType, e.Outcome)
	}
	if strings.Contains(e.Metadata, "secret-token") || strings.Contains(e.Summary, "secret-token") {
		t.Error("token leaked into audit entry")
	}
}

func TestRecordWithActorLegacy(t *testing.T) {
	repo := &captureRepo{}
	r := New(repo)
	r.RecordWithActor(context.Background(), "system", "10.0.0.1", "audit.pruned", "42")
	if len(repo.entries) != 1 {
		t.Fatal("expected entry")
	}
	e := repo.entries[0]
	if e.ActorUsername != "system" || e.ActorType != "system" || e.SourceIP != "10.0.0.1" || e.Action != "audit.pruned" || e.Target != "42" {
		t.Errorf("unexpected legacy entry: %+v", e)
	}
}

func TestClientIPTrustedProxyRules(t *testing.T) {
	cases := []struct {
		name    string
		proxies string
		remote  string
		xff     string
		xri     string
		want    string
	}{
		{
			name:   "default ignores forwarded headers",
			remote: "198.51.100.5:1234",
			xff:    "203.0.113.9",
			xri:    "203.0.113.10",
			want:   "198.51.100.5",
		},
		{
			name:    "trusted loopback accepts xff",
			proxies: "loopback",
			remote:  "127.0.0.1:1234",
			xff:     "203.0.113.9",
			want:    "203.0.113.9",
		},
		{
			name:    "trusted chain skips trusted hops",
			proxies: "loopback,10.0.0.0/8",
			remote:  "127.0.0.1:1234",
			xff:     "203.0.113.9, 10.0.0.2, 127.0.0.1",
			want:    "203.0.113.9",
		},
		{
			name:    "untrusted peer ignores xff and xri",
			proxies: "loopback",
			remote:  "203.0.113.50:1234",
			xff:     "198.51.100.1",
			xri:     "198.51.100.2",
			want:    "203.0.113.50",
		},
		{
			name:    "trusted peer x-real-ip fallback",
			proxies: "loopback",
			remote:  "127.0.0.1:1234",
			xri:     "203.0.113.77",
			want:    "203.0.113.77",
		},
		{
			name:    "trusted peer without headers uses remote",
			proxies: "any",
			remote:  "10.1.2.3:99",
			want:    "10.1.2.3",
		},
		{
			name:    "ipv6 trusted peer",
			proxies: "::1/128",
			remote:  "[::1]:1234",
			xff:     "2001:db8::1",
			want:    "2001:db8::1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/", nil)
			req.RemoteAddr = tc.remote
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			if tc.xri != "" {
				req.Header.Set("X-Real-IP", tc.xri)
			}
			r := NewWithTrustedProxies(&captureRepo{}, tc.proxies)
			if got := clientIP(req, r.trusted); got != tc.want {
				t.Errorf("clientIP = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseTrustedProxies(t *testing.T) {
	nets := ParseTrustedProxies("loopback, 10.0.0.0/8, 192.0.2.5, private, bogus")
	if len(nets) < 6 {
		t.Fatalf("expected parsed networks, got %d", len(nets))
	}
}

func TestSanitizeMetadataBoundsAndRedacts(t *testing.T) {
	md := sanitizeMetadata(map[string]any{
		"password":      "p",
		"cookie":        "c",
		"authorization": "Bearer x",
		"secret_key":    "s",
		"safe":          "value",
	})
	for _, leak := range []string{`"p"`, `"c"`, "Bearer x", `"s"`} {
		if strings.Contains(md, leak) {
			t.Errorf("secret %q leaked: %s", leak, md)
		}
	}
	if !strings.Contains(md, `"safe":"value"`) {
		t.Errorf("safe field missing: %s", md)
	}
	if got := sanitizeMetadata(nil); got != "" {
		t.Errorf("nil metadata = %q, want empty", got)
	}
	_ = time.Now()
}
