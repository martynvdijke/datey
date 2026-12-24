package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/datey/datey/ent/user"
	"github.com/go-chi/chi/v5"
)

func TestStyleCSS_PolishFixes(t *testing.T) {
	data, err := staticFS.ReadFile("static/style.css")
	if err != nil {
		t.Fatalf("read style.css: %v", err)
	}
	css := string(data)

	idx := strings.Index(css, ".person-hero-actions {")
	if idx == -1 {
		t.Fatal("style.css missing .person-hero-actions")
	}
	end := strings.Index(css[idx:], "}")
	if end == -1 {
		t.Fatal("unterminated .person-hero-actions rule")
	}
	if block := css[idx : idx+end]; !strings.Contains(block, "flex-wrap: wrap") {
		t.Errorf(".person-hero-actions must wrap on narrow screens, got:\n%s", block)
	}

	for _, want := range []string{
		`[data-bs-theme="dark"] .card-hover:hover`,
		`[data-bs-theme="dark"] .person-card:hover`,
		"--event-anniversary: #b45309;",
		"--bs-success: #047857;",
		"--bs-info: #0e7490;",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css missing %q", want)
		}
	}
}

func TestTemplates_ConfirmDestructiveActions(t *testing.T) {
	checks := map[string][]string{
		"templates/person_detail.html": {
			"Archive this gift idea?",
			"Delete this gift idea?",
			"Remove this relationship?",
		},
		"templates/recurring_rule_list.html": {
			"Delete this recurring rule?",
		},
	}
	for file, wants := range checks {
		data, err := templateFS.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		text := string(data)
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s missing confirmation %q", file, want)
			}
		}
	}
}

func TestForgotPasswordTemplate_RequestWording(t *testing.T) {
	data, err := os.ReadFile("templates/forgot_password.html")
	if err != nil {
		t.Fatalf("read forgot_password.html: %v", err)
	}
	body := string(data)
	for _, want := range []string{"Request a password reset", "Send Reset Link"} {
		if !strings.Contains(body, want) {
			t.Errorf("forgot_password.html missing %q", want)
		}
	}
}

func TestAdminMiddleware_NonAdminRendersStyledForbidden(t *testing.T) {
	h := newTestWebHandler(t)
	u := seedNavbarTestUser(t, h, "non-admin-403", user.RoleUser)
	router := chi.NewRouter()
	router.Use(h.Admin)
	router.Get("/admin-only", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest("GET", "/admin-only", nil)
	req = req.WithContext(context.WithValue(req.Context(), userContextKey, u))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "don't have permission") {
		t.Errorf("expected styled 403 message, got: %s", w.Body.String())
	}
}
