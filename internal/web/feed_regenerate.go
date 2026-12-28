package web

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
)

func generateKey() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte("fallback-key-12345"))
	}
	return hex.EncodeToString(b)
}

func (h *Handler) regenerateFeedKey(kind string, auditAction string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := generateKey()
		ctx := r.Context()
		switch kind {
		case "ical":
			h.cfg.ICalFeedKey = key
			_ = h.settingsStore.SetFeedKey(ctx, "ical", key)
		case "rss":
			h.cfg.RSSFeedKey = key
			_ = h.settingsStore.SetFeedKey(ctx, "rss", key)
		case "upcoming":
			h.cfg.UpcomingAPIKey = key
			_ = h.settingsStore.SetFeedKey(ctx, "upcoming", key)
		case "homeassistant":
			h.cfg.HomeAssistantKey = key
			_ = h.settingsStore.SetFeedKey(ctx, "homeassistant", key)
		case "trmnl":
			h.cfg.TRMNLKey = key
			_ = h.settingsStore.SetFeedKey(ctx, "trmnl", key)
		}
		h.auditOp(r, auditAction, "feed_key", kind, fmt.Sprintf("%s regenerated the %s feed key", auditActorLabel(r), kind), map[string]any{"kind": kind})
		http.Redirect(w, r, "/settings/config?success=Feed+key+regenerated", http.StatusSeeOther)
	}
}
