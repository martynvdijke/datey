package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/datey/datey/ent"
	"github.com/datey/datey/internal/repository"
)

type auditQuery struct {
	Actor      string
	ActorID    int
	Action     string
	TargetType string
	TargetID   string
	IP         string
	Outcome    string
	From       string
	To         string
	Page       int
	Limit      int
	Offset     int
	Filter     repository.AuditFilter
}

func parseAuditQuery(r *http.Request) auditQuery {
	q := r.URL.Query()
	aq := auditQuery{
		Actor:      q.Get("actor"),
		Action:     q.Get("action"),
		TargetType: q.Get("target_type"),
		TargetID:   q.Get("target_id"),
		IP:         q.Get("ip"),
		Outcome:    q.Get("status"),
		From:       q.Get("from"),
		To:         q.Get("to"),
	}
	if aq.Outcome == "" {
		aq.Outcome = q.Get("outcome")
	}
	if v, err := strconv.Atoi(q.Get("actor_id")); err == nil && v > 0 {
		aq.ActorID = v
	}
	if p, err := strconv.Atoi(q.Get("page")); err == nil && p > 0 {
		aq.Page = p
	}
	aq.Limit = 50
	if l, err := strconv.Atoi(q.Get("limit")); err == nil && l > 0 {
		if l > 200 {
			l = 200
		}
		aq.Limit = l
	}
	if o, err := strconv.Atoi(q.Get("offset")); err == nil && o >= 0 {
		aq.Offset = o
	} else {
		aq.Offset = aq.Page * aq.Limit
	}
	var from, to *time.Time
	if aq.From != "" {
		if t, err := time.Parse("2006-01-02", aq.From); err == nil {
			from = &t
		}
	}
	if aq.To != "" {
		if t, err := time.Parse("2006-01-02", aq.To); err == nil {
			end := t.Add(24*time.Hour - time.Nanosecond)
			to = &end
		}
	}
	aq.Filter = repository.AuditFilter{
		Actor:      aq.Actor,
		ActorID:    aq.ActorID,
		Action:     aq.Action,
		TargetType: aq.TargetType,
		TargetID:   aq.TargetID,
		SourceIP:   aq.IP,
		Outcome:    aq.Outcome,
		From:       from,
		To:         to,
		Limit:      aq.Limit,
		Offset:     aq.Offset,
	}
	return aq
}

func (aq auditQuery) values(page int) string {
	v := url.Values{}
	if aq.Actor != "" {
		v.Set("actor", aq.Actor)
	}
	if aq.ActorID > 0 {
		v.Set("actor_id", strconv.Itoa(aq.ActorID))
	}
	if aq.Action != "" {
		v.Set("action", aq.Action)
	}
	if aq.TargetType != "" {
		v.Set("target_type", aq.TargetType)
	}
	if aq.TargetID != "" {
		v.Set("target_id", aq.TargetID)
	}
	if aq.IP != "" {
		v.Set("ip", aq.IP)
	}
	if aq.Outcome != "" {
		v.Set("status", aq.Outcome)
	}
	if aq.From != "" {
		v.Set("from", aq.From)
	}
	if aq.To != "" {
		v.Set("to", aq.To)
	}
	v.Set("page", strconv.Itoa(page))
	if aq.Limit > 0 && aq.Limit != 50 {
		v.Set("limit", strconv.Itoa(aq.Limit))
	}
	return "?" + v.Encode()
}

func (h *Handler) auditLog(w http.ResponseWriter, r *http.Request) {
	aq := parseAuditQuery(r)
	repo := repository.NewAuditEntryRepository(h.client)
	entries, err := repo.List(r.Context(), aq.Filter)
	if err != nil {
		h.renderError(w, r, http.StatusInternalServerError)
		return
	}
	countFilter := aq.Filter
	countFilter.Limit, countFilter.Offset = 0, 0
	total, _ := repo.Count(r.Context(), countFilter)
	hasNext := (aq.Offset + aq.Limit) < total
	hasPrev := aq.Offset > 0
	prevPage := aq.Page - 1
	if prevPage < 0 {
		prevPage = 0
	}
	h.render(w, r, "audit.html", map[string]any{
		"Title":       "Datey - Audit Log",
		"SettingsTab": "audit",
		"Entries":     entries,
		"Total":       total,
		"Page":        aq.Page,
		"HasNext":     hasNext,
		"HasPrev":     hasPrev,
		"PrevURL":     aq.values(prevPage),
		"NextURL":     aq.values(aq.Page + 1),
		"Actor":       aq.Actor,
		"ActorID":     aq.ActorID,
		"Action":      aq.Action,
		"TargetType":  aq.TargetType,
		"TargetID":    aq.TargetID,
		"IP":          aq.IP,
		"Status":      aq.Outcome,
		"From":        aq.From,
		"To":          aq.To,
	})
}

type auditEntryDTO struct {
	ID            int             `json:"id"`
	CreatedAt     time.Time       `json:"created_at"`
	ActorUserID   int             `json:"actor_id"`
	ActorUsername string          `json:"actor_username"`
	ActorType     string          `json:"actor_type"`
	ActorRole     string          `json:"actor_role"`
	AuthMethod    string          `json:"auth_method"`
	Action        string          `json:"action"`
	Target        string          `json:"target"`
	TargetType    string          `json:"target_type"`
	TargetID      string          `json:"target_id"`
	SourceIP      string          `json:"ip"`
	UserAgent     string          `json:"user_agent"`
	Outcome       string          `json:"outcome"`
	Summary       string          `json:"summary"`
	Metadata      json.RawMessage `json:"metadata,omitempty"`
}

func auditDTO(e *ent.AuditEntry) auditEntryDTO {
	dto := auditEntryDTO{
		ID:            e.ID,
		CreatedAt:     e.CreatedAt.UTC(),
		ActorUserID:   e.ActorUserID,
		ActorUsername: e.ActorUsername,
		ActorType:     e.ActorType,
		ActorRole:     e.ActorRole,
		AuthMethod:    e.AuthMethod,
		Action:        e.Action,
		Target:        e.Target,
		TargetType:    e.TargetType,
		TargetID:      e.TargetID,
		SourceIP:      e.SourceIP,
		UserAgent:     e.UserAgent,
		Outcome:       e.Outcome,
		Summary:       e.Summary,
	}
	if e.Metadata != "" && json.Valid([]byte(e.Metadata)) {
		dto.Metadata = json.RawMessage(e.Metadata)
	}
	return dto
}

// auditLogAPI is the admin-only JSON query API: GET /api/audit.
func (h *Handler) auditLogAPI(w http.ResponseWriter, r *http.Request) {
	aq := parseAuditQuery(r)
	repo := repository.NewAuditEntryRepository(h.client)
	entries, err := repo.List(r.Context(), aq.Filter)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not query audit log")
		return
	}
	countFilter := aq.Filter
	countFilter.Limit, countFilter.Offset = 0, 0
	total, _ := repo.Count(r.Context(), countFilter)
	out := make([]auditEntryDTO, 0, len(entries))
	for _, e := range entries {
		out = append(out, auditDTO(e))
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"entries": out,
		"total":   total,
		"limit":   aq.Limit,
		"offset":  aq.Offset,
		"count":   len(out),
	})
}
