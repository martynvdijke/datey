package web

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/datey/datey/ent"
	"github.com/datey/datey/internal/age"
	"github.com/datey/datey/internal/auditlog"
	"github.com/datey/datey/internal/i18n"
	"github.com/datey/datey/internal/immich"
	"github.com/datey/datey/internal/milestone"
	personname "github.com/datey/datey/internal/person"
	"github.com/datey/datey/internal/recurring"
	"github.com/datey/datey/internal/reminderplan"
	"github.com/datey/datey/internal/tzutil"
	"github.com/go-chi/chi/v5"
)

// personTimezone returns the stored IANA zone for a person, or "" when unset.
func personTimezone(p *ent.Person) string {
	if p == nil {
		return ""
	}
	return p.Timezone
}

// occurrenceLocation returns the effective zone for an event's owner: the
// person's own timezone when set, otherwise the instance default, otherwise
// time.Local. Events owned by a group or with no owner use the default.
func occurrenceLocation(e *ent.Event) *time.Location {
	if e != nil && e.Edges.Person != nil {
		return tzutil.Resolve(personTimezone(e.Edges.Person))
	}
	return tzutil.Default()
}

// timezoneFormValue reads the timezone pair from a submitted person form. The
// select posts "__custom__" when the user typed an IANA name into the fallback
// input; everything else is used verbatim. An empty result means "inherit".
func timezoneFormValue(r *http.Request) string {
	tz := strings.TrimSpace(r.FormValue("timezone"))
	if tz == "__custom__" {
		tz = strings.TrimSpace(r.FormValue("timezone_custom"))
	}
	return tz
}

// timezoneFormData builds the template values for the timezone picker,
// including the free-text fallback's initial state.
func timezoneFormData(value string) map[string]any {
	custom := value != "" && !isCommonZone(value)
	customValue := ""
	if custom {
		customValue = value
	}
	return map[string]any{
		"TimezoneGroups":      tzutil.CommonZoneGroups(),
		"TimezoneValue":       value,
		"TimezoneIsCustom":    custom,
		"TimezoneCustomValue": customValue,
		"TimezoneDefaultName": tzutil.DefaultName(),
	}
}

// isCommonZone reports whether name appears in the curated picker list, so the
// form can select it instead of opening the free-text fallback.
func isCommonZone(name string) bool {
	for _, g := range tzutil.CommonZoneGroups() {
		for _, z := range g.Zones {
			if z == name {
				return true
			}
		}
	}
	return false
}

// stageListString renders a reminder stage list for the form input, e.g.
// []int{1, 7} -> "1, 7".
func stageListString(days []int) string {
	parts := make([]string, 0, len(days))
	for _, d := range days {
		parts = append(parts, strconv.Itoa(d))
	}
	return strings.Join(parts, ", ")
}

// personCard holds the data for a single person card in the grid.
type personCard struct {
	ID            int
	Name          string
	Notes         string
	EventCount    int
	NextEventType string
	NextEventDate string
	Initial       string
	AvatarColor   int
	Age           int // current age, shown when HasAge
	HasAge        bool
	PhotoURL      string
	Groups        []string
	Tags          []string
	// NeedsGiftIdea is set when a birthday or anniversary falls inside the
	// configured reminder window and the person has no open ("idea") gift
	// idea. It drives the "No gift idea yet" chip.
	NeedsGiftIdea bool
}

// listPeopleInGroups returns the de-duplicated union of the members of all
// given group IDs in a single query (avoids N+1).
func (h *Handler) listPeopleInGroups(r *http.Request, ids []int) ([]*ent.Person, error) {
	return h.people.ListByGroupIDs(r.Context(), ids)
}

func (h *Handler) resolvePeopleFilter(r *http.Request) (people []*ent.Person, q, groupIDStr, tagParam string, err error) {
	q = strings.TrimSpace(r.URL.Query().Get("q"))
	groupIDStr = r.URL.Query().Get("group")
	tagParam = strings.TrimSpace(r.URL.Query().Get("tag"))
	searchText := ""
	if strings.HasPrefix(q, "group:") {
		groupName := strings.TrimSpace(strings.TrimPrefix(q, "group:"))
		if idx := strings.Index(groupName, " "); idx >= 0 {
			searchText = strings.TrimSpace(groupName[idx+1:])
			groupName = groupName[:idx]
		}
		if groups, err := h.groups.List(r.Context()); err == nil {
			for _, g := range groups {
				if strings.EqualFold(g.Name, groupName) {
					groupIDStr = strconv.Itoa(g.ID)
					break
				}
			}
		}
	} else {
		searchText = q
	}
	switch {
	case groupIDStr != "":
		var ids []int
		for _, part := range strings.Split(groupIDStr, ",") {
			if id, parseErr := strconv.Atoi(strings.TrimSpace(part)); parseErr == nil && id > 0 {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			people, err = h.listPeopleInGroups(r, ids)
		} else {
			people, err = h.people.List(r.Context())
		}
		if err == nil && searchText != "" {
			people = filterPeopleByName(people, searchText)
		}
	case searchText != "":
		people, err = h.people.Search(r.Context(), searchText)
	default:
		people, err = h.people.List(r.Context())
	}
	if err != nil {
		return nil, q, groupIDStr, tagParam, err
	}
	if tagParam != "" {
		var tagNames []string
		for _, part := range strings.Split(tagParam, ",") {
			if t := strings.TrimSpace(part); t != "" {
				tagNames = append(tagNames, t)
			}
		}
		if len(tagNames) > 0 {
			tagPeople, tagErr := h.tags.ListPeopleByTags(r.Context(), tagNames)
			if tagErr != nil {
				return nil, q, groupIDStr, tagParam, tagErr
			}
			tagSet := make(map[int]bool, len(tagPeople))
			for _, tp := range tagPeople {
				tagSet[tp.ID] = true
			}
			filtered := make([]*ent.Person, 0, len(people))
			for _, p := range people {
				if tagSet[p.ID] {
					filtered = append(filtered, p)
				}
			}
			people = filtered
		}
	}
	return people, q, groupIDStr, tagParam, nil
}

func (h *Handler) listPeople(w http.ResponseWriter, r *http.Request) {
	if wantsJSON(r) {
		h.listPeopleJSON(w, r)
		return
	}
	people, q, groupIDStr, tagParam, err := h.resolvePeopleFilter(r)
	if err != nil {
		slog.Error("list people", "error", err)
		h.renderError(w, r, http.StatusInternalServerError)
		return
	}

	// Load events and build enriched card data
	// photoURL previously called immich.People() per card (N HTTP calls).
	// Fetch once per request and reuse.
	var cachedImmichPeople []immich.Person
	var immichFetched bool
	var immichFetchErr bool
	photoURLCached := func(p *ent.Person) string {
		if p.ImmichPhotoDisabled {
			return ""
		}
		if h.hasLocalPhoto(p) {
			return "/people/" + strconv.Itoa(p.ID) + "/photo"
		}
		if h.immich == nil || !h.immich.Enabled() {
			return ""
		}
		if p.ImmichPersonID != nil && *p.ImmichPersonID != "" {
			return "/people/" + strconv.Itoa(p.ID) + "/photo"
		}
		if !immichFetched {
			immichFetched = true
			if people, err := h.immich.People(r.Context()); err == nil {
				cachedImmichPeople = people
			} else {
				immichFetchErr = true
			}
		}
		if immichFetchErr {
			return ""
		}
		if immich.ExactMatch(p.Name, cachedImmichPeople) == nil {
			return ""
		}
		return "/people/" + strconv.Itoa(p.ID) + "/photo"
	}

	now := time.Now()
	cards := make([]personCard, 0, len(people))
	// celebrating[i] mirrors cards[i]: the person has a birthday or anniversary
	// occurrence inside the reminder window. Computed from the events already
	// eager-loaded with the people query, so this adds no queries per person.
	celebrating := make([]bool, 0, len(people))
	for _, p := range people {
		// Eager-loaded via WithEvents/WithGroups/WithTags — avoids 3*N queries.
		events := p.Edges.Events
		// The reminder window is a calendar window in the person's own zone,
		// so a birthday that is "tomorrow" for them is never missed because the
		// server already rolled over.
		loc := tzutil.Resolve(personTimezone(p))
		windowStart := tzutil.Today(now, loc)
		windowEnd := windowStart.AddDate(0, 0, h.cfg.ReminderDays)
		eventCount := len(events)
		var nextEventType, nextEventDate string
		cardAge, hasAge := birthdayAgeForEvents(events, now, loc)
		if eventCount > 0 {
			// Find the next upcoming event
			var nearest *ent.Event
			for _, e := range events {
				if !calendarDayBefore(e.Date, now, loc) {
					if nearest == nil || e.Date.Before(nearest.Date) {
						nearest = e
					}
				}
			}
			if nearest != nil {
				nextEventType = nearest.Type
				nextEventDate = shortDate(h.cfg.DateVariant, nearest.Date)
			}
		}
		groupNames := make([]string, 0, len(p.Edges.Groups))
		for _, g := range p.Edges.Groups {
			groupNames = append(groupNames, g.Name)
		}
		tagNames := make([]string, 0, len(p.Edges.Tags))
		for _, t := range p.Edges.Tags {
			tagNames = append(tagNames, t.Name)
		}
		cards = append(cards, personCard{
			ID:            p.ID,
			Name:          p.Name,
			Notes:         p.Notes,
			EventCount:    eventCount,
			NextEventType: nextEventType,
			NextEventDate: nextEventDate,
			Initial:       personInitial(p.Name),
			AvatarColor:   avatarColorIndex(p.Name),
			Age:           cardAge,
			HasAge:        hasAge,
			PhotoURL:      photoURLCached(p),
			Groups:        groupNames,
			Tags:          tagNames,
		})
		celebrating = append(celebrating, hasCelebrationInWindow(events, windowStart, windowEnd))
	}

	// Gift-gap hint: batched, one grouped query for every person whose
	// celebration is inside the window (never one query per person).
	needsGiftIdeaIDs := make([]int, 0, len(cards))
	for i, card := range cards {
		if celebrating[i] {
			needsGiftIdeaIDs = append(needsGiftIdeaIDs, card.ID)
		}
	}
	if len(needsGiftIdeaIDs) > 0 {
		openCounts, err := h.giftIdeas.CountOpenByPersonIDs(r.Context(), needsGiftIdeaIDs)
		if err != nil {
			slog.Error("people: count open gift ideas", "error", err)
		} else {
			for i := range cards {
				if celebrating[i] && openCounts[cards[i].ID] == 0 {
					cards[i].NeedsGiftIdea = true
				}
			}
		}
	}

	// Load all groups for the group filter dropdown
	groups, _ := h.groups.List(r.Context())

	h.render(w, r, "people.html", map[string]any{
		"Title":     "Datey - People",
		"Cards":     cards,
		"Groups":    groups,
		"GroupID":   groupIDStr,
		"Query":     q,
		"TagFilter": tagParam,
	})
}

// filterPeopleByName keeps people whose name contains the search text
// (case-insensitive), mirroring repository.Search for in-memory lists.
func filterPeopleByName(people []*ent.Person, q string) []*ent.Person {
	out := make([]*ent.Person, 0, len(people))
	for _, p := range people {
		if strings.Contains(strings.ToLower(p.Name), strings.ToLower(q)) {
			out = append(out, p)
		}
	}
	return out
}

// parseNameForm extracts the structured name parts from a form submission.
// The legacy single `name` field is the fallback display when no structured
// part is provided (backward compat for API clients).
func parseNameForm(r *http.Request) (first, middle, last, legacy string) {
	return strings.TrimSpace(r.FormValue("first_name")),
		strings.TrimSpace(r.FormValue("middle_name")),
		strings.TrimSpace(r.FormValue("last_name")),
		strings.TrimSpace(r.FormValue("name"))
}

// syncPersonGroups makes a person's group memberships match ids exactly:
// joins the groups that are missing and leaves the ones no longer selected.
// Shared by the HTML edit form (best-effort) and the JSON write API (which
// surfaces the error).
func (h *Handler) syncPersonGroups(ctx context.Context, personID int, ids []int) error {
	desired := make(map[int]bool, len(ids))
	for _, id := range ids {
		if id > 0 {
			desired[id] = true
		}
	}
	currentIDs := make(map[int]bool)
	if current, err := h.groups.ListByPerson(ctx, personID); err == nil {
		for _, g := range current {
			currentIDs[g.ID] = true
		}
	}
	for id := range desired {
		if !currentIDs[id] {
			if err := h.groups.AddPerson(ctx, id, personID); err != nil {
				return err
			}
		}
	}
	for id := range currentIDs {
		if !desired[id] {
			if err := h.groups.RemovePerson(ctx, id, personID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h *Handler) newPersonForm(w http.ResponseWriter, r *http.Request) {
	groups, _ := h.groups.List(r.Context())
	data := map[string]any{
		"Title":  "Datey - Add Person",
		"Groups": groups,
	}
	for k, v := range timezoneFormData("") {
		data[k] = v
	}
	h.render(w, r, "person_form.html", data)
}

func (h *Handler) createPerson(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	first, middle, last, legacy := parseNameForm(r)
	notes := r.FormValue("notes")
	groupIDs := r.Form["groups"]
	reminderDaysRaw := strings.TrimSpace(r.FormValue("reminder_days"))
	timezone := timezoneFormValue(r)
	displayName := personname.DisplayName(first, middle, last, legacy)

	tr := func(key string) string { return i18n.T(localeFromRequest(r), key) }

	errors := make(map[string]string)
	if displayName == "" {
		errors["first_name"] = "Name is required"
	}
	stages, stageErr := reminderplan.ParseStages(reminderDaysRaw)
	if stageErr != nil {
		errors["reminder_days"] = tr("people.reminder_stages_invalid")
	}
	if !tzutil.Valid(timezone) {
		errors["timezone"] = tr("people.timezone_invalid")
	}

	if len(errors) > 0 {
		groups, _ := h.groups.List(r.Context())
		data := map[string]any{
			"Title":  "Datey - Add Person",
			"Groups": groups,
			"Errors": errors,
			"FormData": map[string]any{
				"FirstName":    first,
				"MiddleName":   middle,
				"LastName":     last,
				"Name":         displayName,
				"Notes":        notes,
				"GroupIDs":     groupIDs,
				"ReminderDays": reminderDaysRaw,
				"Timezone":     timezone,
			},
		}
		for k, v := range timezoneFormData(timezone) {
			data[k] = v
		}
		h.render(w, r, "person_form.html", data)
		return
	}

	p, err := h.people.CreateStructured(r.Context(), displayName, first, middle, last, notes, "")
	if err != nil {
		slog.Error("create person", "error", err)
		h.renderError(w, r, http.StatusInternalServerError)
		return
	}

	if timezone != "" {
		if _, err := h.people.SetTimezone(r.Context(), p.ID, timezone); err != nil {
			slog.Error("set person timezone", "error", err)
			h.renderError(w, r, http.StatusInternalServerError)
			return
		}
	}

	if len(stages) > 0 {
		if _, err := h.people.SetReminderDays(r.Context(), p.ID, stages); err != nil {
			slog.Error("set person reminder days", "error", err)
			h.renderError(w, r, http.StatusInternalServerError)
			return
		}
	}

	// Add to selected groups
	for _, gidStr := range groupIDs {
		gid, parseErr := strconv.Atoi(gidStr)
		if parseErr == nil {
			_ = h.groups.AddPerson(r.Context(), gid, p.ID)
		}
	}

	h.auditOp(r, "person.create", "person", p.ID, fmt.Sprintf("%s created person #%d (%s)", auditActorLabel(r), p.ID, p.Name), map[string]any{"name": p.Name, "group_ids": groupIDs})

	// Notify the other users (realtime + push), never blocking this request.
	h.notifyNewItem(r, "person", p.Name,
		formatNewItemMessage(localeFromRequest(r), "notifications.new_person_added", "New person added: %s", p.Name),
		fmt.Sprintf("/people/%d", p.ID))

	http.Redirect(w, r, "/people?success=Person+created", http.StatusSeeOther)
}

func (h *Handler) editPersonForm(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}

	person, err := h.people.Get(r.Context(), id)
	if err != nil {
		if ent.IsNotFound(err) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		slog.Error("get person", "error", err)
		h.renderError(w, r, http.StatusInternalServerError)
		return
	}

	h.renderEditPersonForm(w, r, person, nil, nil)
}

// renderEditPersonForm renders person_form.html in edit mode with the
// person's current values pre-filled. formData and errors are non-nil when
// re-displaying after a validation failure.
func (h *Handler) renderEditPersonForm(w http.ResponseWriter, r *http.Request, person *ent.Person, formData map[string]any, errors map[string]string) {
	groups, _ := h.groups.List(r.Context())
	memberGroups, _ := h.groups.ListByPerson(r.Context(), person.ID)
	memberIDs := make([]string, 0, len(memberGroups))
	for _, g := range memberGroups {
		memberIDs = append(memberIDs, strconv.Itoa(g.ID))
	}
	birthday := ""
	if bd, err := h.events.FindByPersonAndType(r.Context(), person.ID, "birthday"); err == nil && bd.Date.Year() > 1 {
		birthday = bd.Date.Format("2006-01-02")
	}
	first, middle, last := structuredNameForForm(person)
	data := map[string]any{
		"Title":             "Datey - Edit Person",
		"Person":            person,
		"FirstName":         first,
		"MiddleName":        middle,
		"LastName":          last,
		"Groups":            groups,
		"MemberGroupIDs":    memberIDs,
		"Birthday":          birthday,
		"ReminderDaysValue": stageListString(person.ReminderDays),
	}
	tzValue := personTimezone(person)
	if formData != nil {
		if v, ok := formData["Timezone"].(string); ok {
			tzValue = v
		}
	}
	for k, v := range timezoneFormData(tzValue) {
		data[k] = v
	}
	if formData != nil {
		data["FormData"] = formData
	}
	if errors != nil {
		data["Errors"] = errors
	}
	h.render(w, r, "person_form.html", data)
}

// structuredNameForForm returns the structured name parts to prefill the edit
// form: the stored parts when present, otherwise a heuristic split of the
// legacy display name so nothing is lost before the user edits.
func structuredNameForForm(p *ent.Person) (first, middle, last string) {
	if p.FirstName != nil {
		first = *p.FirstName
	}
	if p.MiddleName != nil {
		middle = *p.MiddleName
	}
	if p.LastName != nil {
		last = *p.LastName
	}
	if first == "" && middle == "" && last == "" {
		first, _, last = personname.SplitDisplayName(p.Name)
	}
	return first, middle, last
}

// updatePerson saves edits to an existing person: name, notes, group
// memberships, and the birthday event (upserted when a date is submitted).
func (h *Handler) updatePerson(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}

	person, err := h.people.Get(r.Context(), id)
	if err != nil {
		if ent.IsNotFound(err) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		slog.Error("get person", "error", err)
		h.renderError(w, r, http.StatusInternalServerError)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	first, middle, last, legacy := parseNameForm(r)
	notes := r.FormValue("notes")
	groupIDs := r.Form["groups"]
	birthdayStr := r.FormValue("birthday")
	reminderDaysRaw := strings.TrimSpace(r.FormValue("reminder_days"))
	timezone := timezoneFormValue(r)
	displayName := personname.DisplayName(first, middle, last, legacy)

	tr := func(key string) string { return i18n.T(localeFromRequest(r), key) }

	errors := make(map[string]string)
	var birthday time.Time
	hasBirthday := false
	if birthdayStr != "" {
		var parseErr error
		birthday, parseErr = time.Parse("2006-01-02", birthdayStr)
		if parseErr != nil {
			errors["birthday"] = "Invalid date format"
		} else {
			hasBirthday = true
		}
	}
	if displayName == "" {
		errors["first_name"] = "Name is required"
	}
	stages, stageErr := reminderplan.ParseStages(reminderDaysRaw)
	if stageErr != nil {
		errors["reminder_days"] = tr("people.reminder_stages_invalid")
	}
	if !tzutil.Valid(timezone) {
		errors["timezone"] = tr("people.timezone_invalid")
	}

	if len(errors) > 0 {
		h.renderEditPersonForm(w, r, person, map[string]any{
			"FirstName":    first,
			"MiddleName":   middle,
			"LastName":     last,
			"Name":         displayName,
			"Notes":        notes,
			"GroupIDs":     groupIDs,
			"Birthday":     birthdayStr,
			"ReminderDays": reminderDaysRaw,
			"Timezone":     timezone,
		}, errors)
		return
	}

	if _, err := h.people.UpdateStructured(r.Context(), id, displayName, first, middle, last, notes, ""); err != nil {
		if ent.IsConstraintError(err) {
			h.renderEditPersonForm(w, r, person, map[string]any{
				"FirstName":    first,
				"MiddleName":   middle,
				"LastName":     last,
				"Name":         displayName,
				"Notes":        notes,
				"GroupIDs":     groupIDs,
				"Birthday":     birthdayStr,
				"ReminderDays": reminderDaysRaw,
				"Timezone":     timezone,
			}, map[string]string{"first_name": "A person with this name already exists"})
			return
		}
		slog.Error("update person", "error", err)
		h.renderError(w, r, http.StatusInternalServerError)
		return
	}

	if _, err := h.people.SetTimezone(r.Context(), id, timezone); err != nil {
		slog.Error("set person timezone", "error", err)
		h.renderError(w, r, http.StatusInternalServerError)
		return
	}

	// A blank reminder_days field clears the override so the global stages
	// apply again; a non-empty list replaces them.
	if _, err := h.people.SetReminderDays(r.Context(), id, stages); err != nil {
		slog.Error("set person reminder days", "error", err)
		h.renderError(w, r, http.StatusInternalServerError)
		return
	}

	// Sync group memberships to the submitted checkbox state. Group edits are
	// best-effort here: the person save above already succeeded.
	ids := make([]int, 0, len(groupIDs))
	for _, gidStr := range groupIDs {
		if gid, parseErr := strconv.Atoi(strings.TrimSpace(gidStr)); parseErr == nil && gid > 0 {
			ids = append(ids, gid)
		}
	}
	_ = h.syncPersonGroups(r.Context(), id, ids)

	// Upsert the birthday event. An empty field is a no-op so year-less
	// birthdays are never clobbered.
	if hasBirthday {
		existing, findErr := h.events.FindByPersonAndType(r.Context(), id, "birthday")
		switch {
		case ent.IsNotFound(findErr):
			if _, createErr := h.events.CreateForPerson(r.Context(), id, "birthday", birthday, ""); createErr != nil {
				slog.Error("create birthday event", "error", createErr)
				h.renderError(w, r, http.StatusInternalServerError)
				return
			}
		case findErr != nil:
			slog.Error("find birthday event", "error", findErr)
			h.renderError(w, r, http.StatusInternalServerError)
			return
		case !existing.Date.Equal(birthday):
			if _, updateErr := h.events.Update(r.Context(), existing.ID, "birthday", birthday, existing.Description); updateErr != nil {
				slog.Error("update birthday event", "error", updateErr)
				h.renderError(w, r, http.StatusInternalServerError)
				return
			}
		}
	}

	h.auditOp(r, "person.update", "person", id, fmt.Sprintf("%s updated person #%d (%s)", auditActorLabel(r), id, displayName), map[string]any{"name": displayName, "has_birthday": hasBirthday, "group_ids": groupIDs})
	http.Redirect(w, r, "/people/"+strconv.Itoa(id)+"?success=Person+updated", http.StatusSeeOther)
}

func (h *Handler) viewPerson(w http.ResponseWriter, r *http.Request) {
	if wantsJSON(r) {
		h.viewPersonJSON(w, r)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}

	person, err := h.people.Get(r.Context(), id)
	if err != nil {
		if ent.IsNotFound(err) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		slog.Error("get person", "error", err)
		h.renderError(w, r, http.StatusInternalServerError)
		return
	}

	events, err := h.events.ListByPerson(r.Context(), id)
	if err != nil {
		slog.Error("list events by person", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	groups, err := h.groups.ListByPerson(r.Context(), id)
	if err != nil {
		groups = nil
	}

	// Split events into upcoming and past using calendar days in the person's
	// own timezone, not elapsed 24-hour periods. This avoids midnight/timezone
	// boundary errors for people who live in a different zone than the server.
	now := time.Now()
	loc := tzutil.Resolve(personTimezone(person))
	today := tzutil.Today(now, loc)
	type eventRow struct {
		ID             int
		Type           string
		Date           string
		EventDate      time.Time
		RelativeLabel  string
		Description    string
		IsUpcoming     bool
		MilestoneLabel string
		LunarNotation  string
	}
	eventRows := make([]eventRow, 0, len(events))
	for _, e := range events {
		var occDate time.Time
		var lunarNote string
		if e.CalendarSystem != "" && e.CalendarSystem != "gregorian" && e.LunarMonth != nil && e.LunarDay != nil {
			lunarNote = formatCalendarNotation(e)
			occDate, _ = displayDateForEvent(e, now)
		} else {
			occDate = time.Date(now.Year(), e.Date.Month(), e.Date.Day(), 0, 0, 0, 0, time.UTC)
			if e.Date.Month() == time.February && e.Date.Day() == 29 && !isLeapYear(now.Year()) {
				occDate = time.Date(now.Year(), time.February, 28, 0, 0, 0, 0, time.UTC)
			}
		}
		_ = occDate
		// For upcoming checks use occurrence date
		occForCheck := occDate
		days := tzutil.DaysBetween(today, occForCheck)
		var rel string
		switch {
		case days == 0:
			rel = "Today"
		case days == 1:
			rel = "Tomorrow"
		case days <= 7:
			rel = "In " + strconv.Itoa(days) + " days"
		}
		var msLabel string
		if ok, label := milestone.IsMilestone(e.Type, e.Date, occDate); ok {
			msLabel = label
		}
		var dateStr string
		if lunarNote != "" {
			dateStr = formatEventDate(h.cfg.DateVariant, occDate) + " · " + lunarNote
		} else {
			dateStr = formatEventDate(h.cfg.DateVariant, e.Date)
		}
		eventRows = append(eventRows, eventRow{
			ID:             e.ID,
			Type:           e.Type,
			Date:           dateStr,
			EventDate:      e.Date,
			RelativeLabel:  rel,
			Description:    e.Description,
			IsUpcoming:     days >= 0,
			MilestoneLabel: msLabel,
			LunarNotation:  lunarNote,
		})
	}

	tags, _ := h.tags.ListByPerson(r.Context(), id)
	showPurchased := r.URL.Query().Get("show_purchased") == "1"
	giftIdeas, _ := h.giftIdeas.ListByPersonFiltered(r.Context(), id, showPurchased)
	if u := UserFromContext(r.Context()); u != nil && u.LinkedPersonID != nil && *u.LinkedPersonID == id {
		giftIdeas = nil
	}
	relEntries, _ := h.relationships.ListForPerson(r.Context(), id)
	// allPeople is loaded once and reused for the relationship picker and for
	// resolving each related person's timezone (no per-relationship query).
	allPeople, _ := h.people.List(r.Context())
	peopleByID := make(map[int]*ent.Person, len(allPeople))
	for _, p := range allPeople {
		peopleByID[p.ID] = p
	}
	// Group relationships by EffectiveTypeLabel
	// Build related people upcoming info
	type relatedView struct {
		ID          int
		OtherID     int
		OtherName   string
		Label       string
		NextDate    string
		DaysUntil   int
		HasUpcoming bool
	}
	// Group map
	grouped := make(map[string][]relatedView)
	for _, e := range relEntries {
		rv := relatedView{
			ID:        e.ID,
			OtherID:   e.OtherPersonID,
			OtherName: e.OtherPersonName,
			Label:     e.EffectiveTypeLabel,
		}
		// Related people are counted in their own zone too: their birthday is
		// "today" for them, wherever the server happens to be.
		otherLoc := tzutil.Resolve(personTimezone(peopleByID[e.OtherPersonID]))
		otherToday := tzutil.Today(now, otherLoc)
		// Find next upcoming date for other person
		if otherEvents, err := h.events.ListByPerson(r.Context(), e.OtherPersonID); err == nil {
			bestDays := 99999
			for _, ev := range otherEvents {
				occDate, _ := displayDateForEvent(ev, now)
				// displayDateForEvent may return a past date when the event's
				// anniversary this year has already passed; find the next one.
				if tzutil.DaysBetween(otherToday, occDate) < 0 {
					nonGregorian := ev.CalendarSystem != "" && ev.CalendarSystem != "gregorian" && ev.LunarMonth != nil && ev.LunarDay != nil
					if nonGregorian {
						if next, ok := nextOccurrenceAfter(ev, now); ok {
							occDate = next
						} else {
							continue
						}
					} else {
						occDate = time.Date(now.Year()+1, ev.Date.Month(), ev.Date.Day(), 0, 0, 0, 0, time.UTC)
						if ev.Date.Month() == time.February && ev.Date.Day() == 29 && !isLeapYear(now.Year()+1) {
							occDate = time.Date(now.Year()+1, time.February, 28, 0, 0, 0, 0, time.UTC)
						}
					}
					if tzutil.DaysBetween(otherToday, occDate) < 0 {
						continue
					}
				}
				days := tzutil.DaysBetween(otherToday, occDate)
				if days < bestDays {
					bestDays = days
					rv.NextDate = formatEventDate(h.cfg.DateVariant, occDate)
					rv.DaysUntil = days
					rv.HasUpcoming = true
				}
			}
		}
		key := e.EffectiveTypeLabel
		// Normalize grouping: parent/child etc. Use label as key so custom labels group themselves.
		grouped[key] = append(grouped[key], rv)
	}
	var pickerPeople []*ent.Person
	for _, p := range allPeople {
		if p.ID != id {
			pickerPeople = append(pickerPeople, p)
		}
	}
	// Check for inline relationship error from query param or passed via context
	relErr := r.URL.Query().Get("rel_error")
	immichPersonName := ""
	if person.ImmichPersonID != nil && *person.ImmichPersonID != "" && h.immich != nil && h.immich.Enabled() {
		if ip, err := h.immich.People(r.Context()); err == nil {
			for _, p := range ip {
				if p.ID == *person.ImmichPersonID {
					immichPersonName = p.Name
					break
				}
			}
			if immichPersonName == "" {
				immichPersonName = *person.ImmichPersonID
			}
		} else {
			immichPersonName = *person.ImmichPersonID
		}
	}
	// Timezone label for the detail page: the person's own zone, else the
	// instance default (marked as inherited), else the server's local zone.
	tzLabel := personTimezone(person)
	tzInherited := false
	if tzLabel == "" {
		tzInherited = true
		tzLabel = tzutil.DefaultName()
	}
	if tzLabel == "" {
		tzLabel = "Local"
	}
	h.render(w, r, "person_detail.html", map[string]any{
		"Title":             "Datey - " + person.Name,
		"Person":            person,
		"Initial":           personInitial(person.Name),
		"AvatarColor":       avatarColorIndex(person.Name),
		"PhotoURL":          h.photoURL(r, person),
		"EventRows":         eventRows,
		"Notes":             h.loadPersonNoteRows(r, id),
		"Groups":            groups,
		"Tags":              tags,
		"GiftIdeas":         giftIdeas,
		"ShowPurchased":     showPurchased,
		"Now":               now,
		"TimezoneLabel":     tzLabel,
		"TimezoneInherited": tzInherited,
		"Relationships":     relEntries,
		"GroupedRelations":  grouped,
		"PickerPeople":      pickerPeople,
		"RelationshipError": relErr,
		"ImmichEnabled":     h.immich != nil && h.immich.Enabled(),
		"ImmichPersonName":  immichPersonName,
	})
}

func (h *Handler) renderPersonDetailWithError(w http.ResponseWriter, r *http.Request, id int, errMsg string) {
	// Redirect with error query param so viewPerson picks it up, but also directly render to keep inline error
	// Use redirect with rel_error to keep GET semantics
	http.Redirect(w, r, "/people/"+strconv.Itoa(id)+"?rel_error="+urlQueryEscape(errMsg), http.StatusSeeOther)
}

func urlQueryEscape(s string) string {
	// minimal escape for query param
	return strings.ReplaceAll(strings.ReplaceAll(s, " ", "+"), "&", "%26")
}

func dateOnly(t time.Time, loc *time.Location) time.Time {
	local := t.In(loc)
	// Use UTC for date arithmetic so daylight-saving transitions do not turn a
	// calendar day into a 23- or 25-hour duration.
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

func calendarDayDelta(from, to time.Time) int {
	return int(to.Sub(from).Hours() / 24)
}

func calendarDayBefore(event, reference time.Time, loc *time.Location) bool {
	return dateOnly(event, loc).Before(dateOnly(reference, loc))
}

// toggleNotifyBirthdays updates the per-person birthday notification
// opt-out. The checkbox posts the form value "on" when enabled.
func (h *Handler) toggleNotifyBirthdays(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}

	enabled := r.FormValue("notify_birthdays") == "on"

	if _, err := h.people.SetNotifyBirthdays(r.Context(), id, enabled); err != nil {
		if ent.IsNotFound(err) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		slog.Error("set notify birthdays", "error", err)
		h.renderError(w, r, http.StatusInternalServerError)
		return
	}

	h.auditOp(r, "person.notify_birthdays", "person", id, fmt.Sprintf("%s set birthday notifications for person #%d to %t", auditActorLabel(r), id, enabled), map[string]any{"enabled": enabled})
	http.Redirect(w, r, "/people/"+strconv.Itoa(id), http.StatusSeeOther)
}

func (h *Handler) deletePerson(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}

	if err := h.people.Delete(r.Context(), id); err != nil {
		slog.Error("delete person", "error", err)
		h.renderError(w, r, http.StatusInternalServerError)
		return
	}

	// Best-effort cleanup of any stored profile photo files.
	if h.photoStore != nil {
		if err := h.photoStore.DeletePerson(id); err != nil {
			slog.Warn("delete person photo files", "person_id", id, "error", err)
		}
	}

	h.auditEvent(r, auditlog.Event{Action: "person.delete", TargetType: "person", TargetID: strconv.Itoa(id), Target: strconv.Itoa(id), Summary: fmt.Sprintf("%s deleted person #%d", auditActorLabel(r), id)})
	if isHTMX(r) {
		htmxRedirect(w, "/people?success=Person+deleted")
		return
	}
	http.Redirect(w, r, "/people?success=Person+deleted", http.StatusSeeOther)
}

// --- Redirect handlers for legacy /contacts routes ---
func (h *Handler) redirectContactsList(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/people", http.StatusMovedPermanently)
}

func (h *Handler) redirectContactsNew(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/people/new", http.StatusMovedPermanently)
}

func (h *Handler) redirectContactsView(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	http.Redirect(w, r, "/people/"+id, http.StatusMovedPermanently)
}

// hasCelebrationInWindow reports whether the person has a birthday or
// anniversary occurrence inside [from, to]. It reuses the same occurrence
// expansion the dashboard and scheduler use, so lunar/Hebrew/Hijri dates and
// annual series behave identically everywhere.
func hasCelebrationInWindow(events []*ent.Event, from, to time.Time) bool {
	for _, e := range events {
		if e.Type != "birthday" && e.Type != "anniversary" {
			continue
		}
		if len(recurring.OccurrencesInForEvent(e, from, to)) > 0 {
			return true
		}
	}
	return false
}

// birthdayAgeForEvents derives the current age from a person's birthday
// events. For lunar birthdays age counts completed lunar years (one per
// anniversary of the stored lunar month/day), documented in code.
func birthdayAgeForEvents(events []*ent.Event, now time.Time, loc *time.Location) (currentAge int, ok bool) {
	var latest *ent.Event
	for _, e := range events {
		if e.Type != "birthday" {
			continue
		}
		if latest == nil || e.Date.After(latest.Date) {
			latest = e
		}
	}
	if latest == nil {
		return 0, false
	}
	if latest.CalendarSystem != "" && latest.CalendarSystem != "gregorian" && latest.LunarMonth != nil && latest.LunarDay != nil {
		if latest.Date.Year() <= 1 {
			return 0, false
		}
		years := tzutil.Today(now, loc).Year() - latest.Date.Year()
		display, _ := displayDateForEvent(latest, now)
		// Still-to-come this year in the person's own zone means one fewer
		// completed year.
		if tzutil.DaysUntil(display, loc, now) > 0 {
			years--
		}
		if years < 0 {
			return 0, false
		}
		return years, true
	}
	// AgeAt reads the calendar date off the given instant, so hand it "now"
	// already converted into the person's zone.
	return age.AgeAt(latest.Date, now.In(loc))
}

func isLeapYear(y int) bool { return y%4 == 0 && (y%100 != 0 || y%400 == 0) }

// formatEventDate renders an event date for display in the configured date
// variant. Dates without a usable year (year <= 1, e.g. year-less vCard
// birthdays parsed to year 0) show as month/day only ("Jun 8") instead of the
// misleading "Jun 8, 1".
func formatEventDate(variant string, t time.Time) string {
	if t.Year() <= 1 {
		return shortDate(variant, t)
	}
	return longDate(variant, t)
}
