package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/datey/datey/ent/auditentry"
)

// Root harness coverage: a login failure through the registered router records
// extended actor/auth/IP/UA/outcome fields, and the admin JSON API returns them.
func TestAuditExtendedFieldsThroughRouter(t *testing.T) {
	form := url.Values{}
	form.Set("username", "no-such-audit-user")
	form.Set("password", "never-store-this-password")
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.RemoteAddr = "198.51.100.23:4444"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "RootHarnessAgent/3.1")
	req.Header.Set("X-Forwarded-For", "203.0.113.250")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: testCSRFToken})
	req.Header.Set("X-CSRF-Token", testCSRFToken)
	w := httptest.NewRecorder()
	testRouter.ServeHTTP(w, req)

	entries, err := testClient.AuditEntry.Query().
		Where(auditentry.ActionEQ("auth.login_failure")).
		Order(auditentry.ByCreatedAt()).
		All(context.Background())
	if err != nil {
		t.Fatalf("query audit: %v", err)
	}
	var found bool
	for _, e := range entries {
		if e.Target != "no-such-audit-user" {
			continue
		}
		found = true
		if e.Outcome != "failure" || e.AuthMethod != "password" || e.ActorType != "anonymous" {
			t.Errorf("unexpected auth failure fields: %+v", e)
		}
		if e.SourceIP != "198.51.100.23" {
			t.Errorf("spoofed XFF should be ignored without trusted proxy config, got %q", e.SourceIP)
		}
		if e.UserAgent != "RootHarnessAgent/3.1" {
			t.Errorf("user agent = %q", e.UserAgent)
		}
		if strings.Contains(e.Metadata, "never-store-this-password") {
			t.Errorf("password leaked into metadata: %q", e.Metadata)
		}
	}
	if !found {
		t.Fatalf("expected auth.login_failure entry for attempted username, got %d entries", len(entries))
	}

	apiReq := adminRequest("GET", "/api/audit?action=auth.login_failure&limit=5", nil)
	apiW := httptest.NewRecorder()
	testRouter.ServeHTTP(apiW, apiReq)
	if apiW.Code != http.StatusOK {
		t.Fatalf("GET /api/audit: status %d body=%s", apiW.Code, apiW.Body.String())
	}
	if !strings.Contains(apiW.Body.String(), "no-such-audit-user") || !strings.Contains(apiW.Body.String(), `"auth_method":"password"`) {
		t.Errorf("api response missing expected fields: %s", apiW.Body.String())
	}
}
