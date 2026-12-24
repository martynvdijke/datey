package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDeletePerson_HTMXUsesRedirectHeader(t *testing.T) {
	h := newTestWebHandler(t)
	p := seedPerson(t, h, "HTMX Delete Person")

	req := withRouteParams(httptest.NewRequest("POST", "/people/"+itoa(p.ID)+"/delete", nil), map[string]string{"id": itoa(p.ID)})
	req.Header.Set("HX-Request", "true")
	req = req.WithContext(withUserContext(req.Context()))
	w := httptest.NewRecorder()
	h.deletePerson(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for HTMX delete, got %d", w.Code)
	}
	if got := w.Header().Get("HX-Redirect"); got != "/people?success=Person+deleted" {
		t.Errorf("HX-Redirect = %q, want /people?success=Person+deleted", got)
	}
	if loc := w.Header().Get("Location"); loc != "" {
		t.Errorf("HTMX delete must not send Location redirect, got %q", loc)
	}
	if _, err := h.people.Get(context.Background(), p.ID); err == nil {
		t.Error("person still exists after delete")
	}
}

func TestDeletePerson_NonHTMXKeepsRedirect(t *testing.T) {
	h := newTestWebHandler(t)
	p := seedPerson(t, h, "Normal Delete Person")

	req := withRouteParams(httptest.NewRequest("POST", "/people/"+itoa(p.ID)+"/delete", nil), map[string]string{"id": itoa(p.ID)})
	req = req.WithContext(withUserContext(req.Context()))
	w := httptest.NewRecorder()
	h.deletePerson(w, req)

	if w.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 for normal delete, got %d", w.Code)
	}
	if got := w.Header().Get("Location"); got != "/people?success=Person+deleted" {
		t.Errorf("Location = %q, want /people?success=Person+deleted", got)
	}
	if got := w.Header().Get("HX-Redirect"); got != "" {
		t.Errorf("normal delete must not set HX-Redirect, got %q", got)
	}
}

func TestDeleteGroup_HTMXRefresh(t *testing.T) {
	h := newTestWebHandler(t)
	g := seedGroup(t, h, "HTMX Delete Group")

	req := withRouteParams(httptest.NewRequest("POST", "/groups/"+itoa(g.ID)+"/delete", nil), map[string]string{"id": itoa(g.ID)})
	req.Header.Set("HX-Request", "true")
	req = req.WithContext(withUserContext(req.Context()))
	w := httptest.NewRecorder()
	h.deleteGroup(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for HTMX delete, got %d", w.Code)
	}
	if got := w.Header().Get("HX-Refresh"); got != "true" {
		t.Errorf("HX-Refresh = %q, want true", got)
	}
	if !strings.Contains(w.Header().Get("HX-Trigger"), "Group deleted") {
		t.Errorf("HX-Trigger missing success toast, got %q", w.Header().Get("HX-Trigger"))
	}
	if loc := w.Header().Get("Location"); loc != "" {
		t.Errorf("HTMX delete must not send Location redirect, got %q", loc)
	}
	if _, err := h.groups.GetByID(context.Background(), g.ID); err == nil {
		t.Error("group still exists after delete")
	}
}

func TestDeleteGroup_NonHTMXKeepsRedirect(t *testing.T) {
	h := newTestWebHandler(t)
	g := seedGroup(t, h, "Normal Delete Group")

	req := withRouteParams(httptest.NewRequest("POST", "/groups/"+itoa(g.ID)+"/delete", nil), map[string]string{"id": itoa(g.ID)})
	req = req.WithContext(withUserContext(req.Context()))
	w := httptest.NewRecorder()
	h.deleteGroup(w, req)

	if w.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 for normal delete, got %d", w.Code)
	}
	if got := w.Header().Get("Location"); got != "/groups?success=Group+deleted" {
		t.Errorf("Location = %q, want /groups?success=Group+deleted", got)
	}
}

func TestRemoveGroupMember_HTMXRefresh(t *testing.T) {
	h := newTestWebHandler(t)
	g := seedGroup(t, h, "HTMX Members")
	p := seedPerson(t, h, "Member To Remove")
	if err := h.groups.AddPerson(context.Background(), g.ID, p.ID); err != nil {
		t.Fatalf("add member: %v", err)
	}

	req := withRouteParams(httptest.NewRequest("POST", "/groups/"+itoa(g.ID)+"/members/"+itoa(p.ID)+"/remove", nil), map[string]string{"id": itoa(g.ID), "personID": itoa(p.ID)})
	req.Header.Set("HX-Request", "true")
	req = req.WithContext(withUserContext(req.Context()))
	w := httptest.NewRecorder()
	h.removeGroupMember(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for HTMX member remove, got %d", w.Code)
	}
	if got := w.Header().Get("HX-Refresh"); got != "true" {
		t.Errorf("HX-Refresh = %q, want true", got)
	}
	if !strings.Contains(w.Header().Get("HX-Trigger"), "Member removed") {
		t.Errorf("HX-Trigger missing success toast, got %q", w.Header().Get("HX-Trigger"))
	}
	if loc := w.Header().Get("Location"); loc != "" {
		t.Errorf("HTMX member remove must not send Location redirect, got %q", loc)
	}
	members, _ := h.groups.ListPeopleInGroup(context.Background(), g.ID)
	if len(members) != 0 {
		t.Errorf("expected member removed, got %d remaining", len(members))
	}
}

func TestRemoveGroupMember_NonHTMXKeepsRedirect(t *testing.T) {
	h := newTestWebHandler(t)
	g := seedGroup(t, h, "Normal Members")
	p := seedPerson(t, h, "Normal Member To Remove")
	if err := h.groups.AddPerson(context.Background(), g.ID, p.ID); err != nil {
		t.Fatalf("add member: %v", err)
	}

	req := withRouteParams(httptest.NewRequest("POST", "/groups/"+itoa(g.ID)+"/members/"+itoa(p.ID)+"/remove", nil), map[string]string{"id": itoa(g.ID), "personID": itoa(p.ID)})
	req = req.WithContext(withUserContext(req.Context()))
	w := httptest.NewRecorder()
	h.removeGroupMember(w, req)

	if w.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 for normal member remove, got %d", w.Code)
	}
	if got := w.Header().Get("Location"); got != "/groups/"+itoa(g.ID)+"?success=Member+removed" {
		t.Errorf("Location = %q", got)
	}
}

func TestDeleteGroupNote_HTMXRefresh(t *testing.T) {
	h := newTestWebHandler(t)
	g := seedGroup(t, h, "HTMX Notes")
	note, err := h.groupNotes.Create(context.Background(), g.ID, "note to delete", time.Now())
	if err != nil {
		t.Fatalf("create note: %v", err)
	}

	req := withRouteParams(httptest.NewRequest("POST", "/groups/"+itoa(g.ID)+"/notes/"+itoa(note.ID)+"/delete", nil), map[string]string{"id": itoa(g.ID), "noteID": itoa(note.ID)})
	req.Header.Set("HX-Request", "true")
	req = req.WithContext(withUserContext(req.Context()))
	w := httptest.NewRecorder()
	h.deleteGroupNote(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for HTMX note delete, got %d", w.Code)
	}
	if got := w.Header().Get("HX-Refresh"); got != "true" {
		t.Errorf("HX-Refresh = %q, want true", got)
	}
	if !strings.Contains(w.Header().Get("HX-Trigger"), "Note deleted") {
		t.Errorf("HX-Trigger missing success toast, got %q", w.Header().Get("HX-Trigger"))
	}
	if loc := w.Header().Get("Location"); loc != "" {
		t.Errorf("HTMX note delete must not send Location redirect, got %q", loc)
	}
	notes, _ := h.groupNotes.ListByGroup(context.Background(), g.ID)
	if len(notes) != 0 {
		t.Errorf("expected note deleted, got %d remaining", len(notes))
	}
}

func TestDeleteGroupNote_NonHTMXKeepsRedirect(t *testing.T) {
	h := newTestWebHandler(t)
	g := seedGroup(t, h, "Normal Notes")
	note, err := h.groupNotes.Create(context.Background(), g.ID, "normal note to delete", time.Now())
	if err != nil {
		t.Fatalf("create note: %v", err)
	}

	req := withRouteParams(httptest.NewRequest("POST", "/groups/"+itoa(g.ID)+"/notes/"+itoa(note.ID)+"/delete", nil), map[string]string{"id": itoa(g.ID), "noteID": itoa(note.ID)})
	req = req.WithContext(withUserContext(req.Context()))
	w := httptest.NewRecorder()
	h.deleteGroupNote(w, req)

	if w.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 for normal note delete, got %d", w.Code)
	}
	if got := w.Header().Get("Location"); got != "/groups/"+itoa(g.ID)+"?success=Note+deleted" {
		t.Errorf("Location = %q", got)
	}
}
