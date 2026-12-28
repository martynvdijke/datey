package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/datey/datey/ent/user"
	"github.com/datey/datey/internal/auditlog"
	"github.com/go-chi/chi/v5"
)

type auditMarker struct {
	recorded atomic.Bool
}

type auditMarkerKeyType struct{}

var auditMarkerKey auditMarkerKeyType

func (h *Handler) markAudited(r *http.Request) {
	if r == nil {
		return
	}
	if m, ok := r.Context().Value(auditMarkerKey).(*auditMarker); ok && m != nil {
		m.recorded.Store(true)
	}
}

// auditEvent records a rich audit entry and marks the request as audited so
// the fallback middleware does not write a duplicate generic row.
func (h *Handler) auditEvent(r *http.Request, ev auditlog.Event) {
	if r == nil {
		return
	}
	h.markAudited(r)
	if h.audit == nil {
		return
	}
	h.audit.RecordEvent(r, ev)
}

// auditOp records a successful mutating operation with typed target and safe
// metadata.
func (h *Handler) auditOp(r *http.Request, action, targetType string, targetID any, summary string, meta map[string]any) {
	h.auditOutcome(r, "success", action, targetType, targetID, summary, meta)
}

func (h *Handler) auditOutcome(r *http.Request, outcome, action, targetType string, targetID any, summary string, meta map[string]any) {
	id := ""
	if targetID != nil {
		id = fmt.Sprint(targetID)
		if id == "0" {
			id = ""
		}
	}
	h.auditEvent(r, auditlog.Event{
		Action:     action,
		TargetType: targetType,
		TargetID:   id,
		Target:     id,
		Summary:    summary,
		Outcome:    outcome,
		Metadata:   meta,
	})
}

// auditDenied records an attempted but rejected operation.
func (h *Handler) auditDenied(r *http.Request, action, targetType string, targetID any, summary string, meta map[string]any) {
	h.auditOutcome(r, "denied", action, targetType, targetID, summary, meta)
}

// auditFailure records a failed operation (validation, upstream error, etc).
func (h *Handler) auditFailure(r *http.Request, action, targetType string, targetID any, summary string, meta map[string]any) {
	h.auditOutcome(r, "failure", action, targetType, targetID, summary, meta)
}

// AuditFallback guarantees that every mutating HTTP request produces at least
// one audit entry. Handlers with rich context call auditEvent/auditOp first,
// marking the request so no generic duplicate is written.
func (h *Handler) AuditFallback(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := &auditMarker{}
		r = r.WithContext(context.WithValue(r.Context(), auditMarkerKey, m))
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			next.ServeHTTP(w, r)
			return
		}
		sw := &auditStatusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		if m.recorded.Load() {
			return
		}
		route := ""
		if rctx := chi.RouteContext(r.Context()); rctx != nil {
			route = rctx.RoutePattern()
		}
		if route == "" {
			route = r.URL.Path
		}
		action := "http." + strings.ToLower(r.Method) + "." + auditRouteSlug(route)
		outcome := auditOutcomeForStatus(sw.status)
		h.auditEvent(r, auditlog.Event{
			Action:     action,
			TargetType: "route",
			TargetID:   route,
			Target:     route,
			Outcome:    outcome,
			Summary:    fmt.Sprintf("%s %s %s -> %d", auditActorLabel(r), r.Method, route, sw.status),
			Metadata: map[string]any{
				"route":  route,
				"method": r.Method,
				"status": sw.status,
			},
		})
	})
}

type auditStatusWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *auditStatusWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *auditStatusWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(b)
}

func (w *auditStatusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *auditStatusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func auditRouteSlug(route string) string {
	var b strings.Builder
	for _, r := range route {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		case r == '{' || r == '}':
			// drop braces; parameter name remains
		default:
			b.WriteByte('.')
		}
	}
	s := strings.Trim(b.String(), ".")
	for strings.Contains(s, "..") {
		s = strings.ReplaceAll(s, "..", ".")
	}
	if s == "" {
		return "root"
	}
	return s
}

func auditOutcomeForStatus(status int) string {
	switch {
	case status >= 200 && status < 400:
		return "success"
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return "denied"
	default:
		return "failure"
	}
}

func auditActorLabelName(name string) string {
	if name == "" {
		return "anonymous"
	}
	return name
}

func auditActorTypeForRole(role user.Role) string {
	if role == user.RoleAdmin {
		return "admin"
	}
	return "user"
}

func auditActorLabel(r *http.Request) string {
	if u := UserFromContext(r.Context()); u != nil {
		return u.Username
	}
	return "anonymous"
}
