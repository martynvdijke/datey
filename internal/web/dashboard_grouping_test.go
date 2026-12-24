package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/datey/datey/ent/user"
)

func TestDashboardGrouping_TodayTomorrowAndPast(t *testing.T) {
	h := newTestWebHandler(t)
	router := setupNavbarRouter(h)
	u := seedNavbarTestUser(t, h, "groupuser", user.RoleUser)

	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	yesterdayID := newTestPerson(t, h, "Yesterday Birthday")
	todayID := newTestPerson(t, h, "Today Birthday")
	tomorrowID := newTestPerson(t, h, "Tomorrow Birthday")
	newTestEvent(t, h, yesterdayID, "birthday", today.AddDate(0, 0, -1))
	newTestEvent(t, h, todayID, "birthday", today)
	newTestEvent(t, h, tomorrowID, "birthday", today.AddDate(0, 0, 1))

	req := httptest.NewRequest("GET", "/", nil)
	req = req.WithContext(context.WithValue(req.Context(), userContextKey, u))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	body := w.Body.String()

	if strings.Contains(body, "Yesterday Birthday") {
		t.Error("past occurrence must not be rendered on the dashboard")
	}
	todayIdx := strings.Index(body, ">Today</h2>")
	weekIdx := strings.Index(body, ">This Week</h2>")
	if todayIdx == -1 || weekIdx == -1 || weekIdx < todayIdx {
		t.Fatalf("expected Today then This Week sections, todayIdx=%d weekIdx=%d", todayIdx, weekIdx)
	}
	todaySection := body[todayIdx:weekIdx]
	if !strings.Contains(todaySection, "Today Birthday") {
		t.Error("today's birthday missing from Today section")
	}
	if strings.Contains(todaySection, "Tomorrow Birthday") {
		t.Error("tomorrow's birthday must not be grouped into Today")
	}
	if !strings.Contains(todaySection, "<strong>Today</strong>") {
		t.Error("today event missing Today relative label")
	}
	if !strings.Contains(todaySection, `href="/people/`+itoa(todayID)+`"`) {
		t.Error("dashboard event card missing link to the person")
	}
	if !strings.Contains(todaySection, `href="/events/`) {
		t.Error("dashboard event card missing link to the event edit page")
	}
	weekSection := body[weekIdx:]
	if !strings.Contains(weekSection, "Tomorrow Birthday") {
		t.Error("tomorrow's birthday missing from This Week section")
	}
	if !strings.Contains(weekSection, "<strong>Tomorrow</strong>") {
		t.Error("tomorrow event missing Tomorrow relative label")
	}
}
