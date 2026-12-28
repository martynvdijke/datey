package web

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/datey/datey/internal/age"
	"github.com/datey/datey/internal/i18n"
	"github.com/datey/datey/internal/milestone"
	"github.com/datey/datey/internal/tzutil"
)

func wantsJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json")
}

func writeAPIJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeAPIError(w http.ResponseWriter, status int, code, message string) {
	writeAPIJSON(w, status, map[string]string{"error": code, "message": message})
}

// DTOs

type UserDTO struct {
	ID             int    `json:"id"`
	Username       string `json:"username"`
	Role           string `json:"role"`
	LinkedPersonID *int   `json:"linked_person_id"`
}

type UpcomingEventDTO struct {
	ID             int     `json:"id"`
	PersonID       *int    `json:"person_id"`
	PersonName     string  `json:"person_name"`
	PersonPhotoURL *string `json:"person_photo_url"`
	GroupID        *int    `json:"group_id"`
	GroupName      *string `json:"group_name"`
	Type           string  `json:"type"`
	Description    string  `json:"description"`
	Date           string  `json:"date"`
	DaysRemaining  int     `json:"days_remaining"`
	TurningAge     *int    `json:"turning_age"`
	YearsTogether  *int    `json:"years_together"`
	YearsSince     *int    `json:"years_since"`
	YearsSinceText *string `json:"years_since_text"`
	CalendarSystem string  `json:"calendar_system"`
	LunarLabel     *string `json:"lunar_label"`
	IsLeapMonth    bool    `json:"is_leap_month"`
	IsMilestone    bool    `json:"is_milestone"`
	MilestoneLabel *string `json:"milestone_label"`
}

type PersonCardDTO struct {
	ID        int           `json:"id"`
	Name      string        `json:"name"`
	FirstName string        `json:"first_name"`
	LastName  string        `json:"last_name"`
	PhotoURL  *string       `json:"photo_url"`
	Tags      []string      `json:"tags"`
	Groups    []GroupRefDTO `json:"groups"`
	NextEvent *NextEventDTO `json:"next_event"`
}

type GroupRefDTO struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type NextEventDTO struct {
	Type          string `json:"type"`
	Date          string `json:"date"`
	DaysRemaining int    `json:"days_remaining"`
}

type GiftIdeaDTO struct {
	ID         int    `json:"id"`
	Title      string `json:"title"`
	Notes      string `json:"notes"`
	PriceCents *int   `json:"price_cents"`
	URL        string `json:"url"`
	Status     string `json:"status"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

type PersonNoteDTO struct {
	ID        int    `json:"id"`
	Note      string `json:"note"`
	NoteDate  string `json:"note_date"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type EventDTO struct {
	ID             int    `json:"id"`
	Type           string `json:"type"`
	Date           string `json:"date"`
	Description    string `json:"description"`
	CalendarSystem string `json:"calendar_system"`
	LunarMonth     *int   `json:"lunar_month"`
	LunarDay       *int   `json:"lunar_day"`
	LunarLeap      bool   `json:"lunar_leap"`
}

type RelationshipDTO struct {
	ID              int     `json:"id"`
	Type            string  `json:"type"`
	Label           *string `json:"label"`
	OtherPersonID   int     `json:"other_person_id"`
	OtherPersonName string  `json:"other_person_name"`
	Direction       string  `json:"direction"`
}

func (h *Handler) apiMe(w http.ResponseWriter, r *http.Request) {
	u := UserFromContext(r.Context())
	if u == nil {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "Not authenticated")
		return
	}
	writeAPIJSON(w, http.StatusOK, UserDTO{ID: u.ID, Username: u.Username, Role: string(u.Role), LinkedPersonID: u.LinkedPersonID})
}

func (h *Handler) oidcStatus(w http.ResponseWriter, r *http.Request) {
	writeAPIJSON(w, http.StatusOK, map[string]bool{"enabled": h.oidcEnabled()})
}

func (h *Handler) setLinkedPerson(w http.ResponseWriter, r *http.Request) {
	u := UserFromContext(r.Context())
	if u == nil {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "Not authenticated")
		return
	}
	var body struct {
		PersonID *int `json:"person_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "Invalid JSON")
		return
	}
	if body.PersonID != nil {
		if _, err := h.people.Get(r.Context(), *body.PersonID); err != nil {
			writeAPIError(w, http.StatusNotFound, "not_found", "Person not found")
			return
		}
	}
	updated, err := h.users.SetLinkedPerson(r.Context(), u.ID, body.PersonID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Failed to update")
		return
	}
	var linkedID any
	if updated.LinkedPersonID != nil {
		linkedID = *updated.LinkedPersonID
	}
	h.auditOp(r, "user.linked_person", "user", u.ID, fmt.Sprintf("%s updated linked person for user #%d", auditActorLabel(r), u.ID), map[string]any{"linked_person_id": linkedID})
	writeAPIJSON(w, http.StatusOK, UserDTO{ID: updated.ID, Username: updated.Username, Role: string(updated.Role), LinkedPersonID: updated.LinkedPersonID})
}

func (h *Handler) dashboardJSON(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	reminderDays := h.cfg.ReminderDays
	if daysStr := r.URL.Query().Get("days"); daysStr != "" {
		if days, err := strconv.Atoi(daysStr); err == nil && days >= 1 && days <= 365 {
			reminderDays = days
		}
	}
	end := now.AddDate(0, 0, reminderDays)
	occurrences, err := h.events.ListUpcomingOccurrences(r.Context(), todayStartUTC().AddDate(0, 0, -1), end.AddDate(0, 0, 1))
	if err != nil {
		slog.Error("dashboard json: list upcoming", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "failed")
		return
	}
	// Keep only occurrences that fall inside the window measured in their
	// owner's own timezone (the query above is padded by a day on each side to
	// cover zones ahead of and behind the server).
	inWindow := occurrences[:0]
	for _, occ := range occurrences {
		d := tzutil.DaysUntil(occ.Date, occurrenceLocation(occ.Event), now)
		if d < 0 || d > reminderDays {
			continue
		}
		inWindow = append(inWindow, occ)
	}
	occurrences = inWindow
	hasBirthday := false
	for _, occ := range occurrences {
		if occ.Event.Type == "birthday" {
			hasBirthday = true
			break
		}
	}
	if !hasBirthday {
		if nb, err := h.events.NextBirthdayOccurrence(r.Context(), now); err == nil && nb != nil {
			occurrences = append(occurrences, *nb)
		}
	}

	var todayEvents, weekEvents, monthEvents, laterEvents []UpcomingEventDTO
	for _, occ := range occurrences {
		e := occ.Event
		occDate := occ.Date
		// Days remaining is a calendar count in the owner's zone: an event
		// dated "tomorrow" for a person in Auckland is not "today" because the
		// server in UTC just passed midnight.
		loc := occurrenceLocation(e)
		days := tzutil.DaysUntil(occDate, loc, now)
		if days < 0 {
			days = 0
		}
		dto := UpcomingEventDTO{
			ID:             e.ID,
			Type:           e.Type,
			Description:    e.Description,
			Date:           occDate.Format("2006-01-02"),
			DaysRemaining:  days,
			CalendarSystem: e.CalendarSystem,
			IsLeapMonth:    e.LunarLeap,
		}
		if dto.CalendarSystem == "" {
			dto.CalendarSystem = "gregorian"
		}
		switch {
		case e.Edges.Person != nil:
			pid := e.Edges.Person.ID
			dto.PersonID = &pid
			dto.PersonName = e.Edges.Person.Name
			if url := h.photoURL(r, e.Edges.Person); url != "" {
				dto.PersonPhotoURL = &url
			}
		case e.Edges.Group != nil:
			gid := e.Edges.Group.ID
			gname := e.Edges.Group.Name
			dto.GroupID = &gid
			dto.GroupName = &gname
		default:
			dto.PersonName = eventOwnerName(e)
		}
		if e.Type == "birthday" && e.Date.Year() > 1 {
			if e.CalendarSystem != "" && e.CalendarSystem != "gregorian" && e.LunarMonth != nil && e.LunarDay != nil {
				years := now.Year() - e.Date.Year()
				disp, _ := displayDateForEvent(e, now)
				if tzutil.DaysUntil(disp, loc, now) > 0 {
					years--
				}
				if years >= 0 {
					ta := years + 1
					dto.TurningAge = &ta
				}
			} else {
				info := age.InfoFor(e.Date, now)
				if info.HasAge {
					ta := info.Next
					dto.TurningAge = &ta
				}
			}
		}
		if e.Type == "anniversary" && e.Date.Year() > 1 {
			yt := occDate.Year() - e.Date.Year()
			if yt >= 0 {
				dto.YearsTogether = &yt
			}
		}
		if e.Type == "memorial" && e.Date.Year() > 1 {
			if ys, ok := age.YearsSince(e.Date, occDate); ok {
				dto.YearsSince = &ys
				key := "age.years_since"
				if ys == 1 {
					key = "age.year_since"
				}
				text := fmt.Sprintf(i18n.T(localeFromRequest(r), key), ys)
				dto.YearsSinceText = &text
			}
		}
		if e.CalendarSystem != "" && e.CalendarSystem != "gregorian" && e.LunarMonth != nil && e.LunarDay != nil {
			lbl := formatCalendarNotation(e)
			dto.LunarLabel = &lbl
		}
		if ok, label := milestone.IsMilestone(e.Type, e.Date, occDate); ok {
			dto.IsMilestone = true
			dto.MilestoneLabel = &label
		}
		switch {
		case days <= 1:
			todayEvents = append(todayEvents, dto)
		case days <= 7:
			weekEvents = append(weekEvents, dto)
		case days <= 30:
			monthEvents = append(monthEvents, dto)
		default:
			laterEvents = append(laterEvents, dto)
		}
	}
	if todayEvents == nil {
		todayEvents = []UpcomingEventDTO{}
	}
	if weekEvents == nil {
		weekEvents = []UpcomingEventDTO{}
	}
	if monthEvents == nil {
		monthEvents = []UpcomingEventDTO{}
	}
	if laterEvents == nil {
		laterEvents = []UpcomingEventDTO{}
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"today":      todayEvents,
		"this_week":  weekEvents,
		"this_month": monthEvents,
		"later":      laterEvents,
	})
}
