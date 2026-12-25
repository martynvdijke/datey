package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/datey/datey/ent"
	"github.com/datey/datey/ent/giftidea"
	"github.com/datey/datey/ent/user"
	"github.com/datey/datey/internal/i18n"
	personname "github.com/datey/datey/internal/person"
	"github.com/datey/datey/internal/recurring"
	"github.com/datey/datey/internal/repository"
	"github.com/datey/datey/internal/sharedlink"
)

// mcpWritesEnabled reports whether the opt-in write tools are exposed. Read
// tools are always available; mutations require MCP_WRITES to be truthy
// (1, true, yes or enabled, case-insensitive).
func mcpWritesEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MCP_WRITES"))) {
	case "1", "true", "yes", "enabled":
		return true
	default:
		return false
	}
}

// decodeMCPWriteArgs decodes write-tool arguments strictly: unknown fields,
// wrong types and trailing data are rejected. An absent/null argument object is
// treated as empty so required-field validation produces the clear error.
func decodeMCPWriteArgs(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		raw = json.RawMessage("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid tool arguments: %v", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("invalid tool arguments: unexpected trailing data")
	}
	return nil
}

func mcpValidationError(fields map[string]string) error {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+": "+fields[k])
	}
	return errors.New("validation failed: " + strings.Join(parts, "; "))
}

func mcpRequireID(field string, id int) error {
	if id <= 0 {
		return fmt.Errorf("%s is required and must be a positive integer", field)
	}
	return nil
}

func (h *Handler) mcpAudit(ctx context.Context, actor *ent.User, action, target string) {
	if h.audit == nil || actor == nil {
		return
	}
	h.audit.RecordWithActor(ctx, actor.Username, "", action, target)
}

func (h *Handler) mcpNotifyNewItem(r *http.Request, user *ent.User, kind, title, message, url string) {
	if h == nil || h.newItems == nil || user == nil {
		return
	}
	h.newItems.NotifyNewItem(r.Context(), user.ID, kind, title, message, url)
}

func mcpRequireAdmin(u *ent.User) error {
	if u == nil || u.Role != user.RoleAdmin {
		return errors.New("forbidden: this tool requires an admin account")
	}
	return nil
}

// ── Payload helpers ──────────────────────────────────────────────────────

func (h *Handler) mcpPersonPayload(ctx context.Context, p *ent.Person) map[string]any {
	first, middle, last := existingNameParts(p)
	groups := []string{}
	if gs, err := h.groups.ListByPerson(ctx, p.ID); err == nil {
		for _, g := range gs {
			groups = append(groups, g.Name)
		}
	}
	tags := []string{}
	if ts, err := h.tags.ListByPerson(ctx, p.ID); err == nil {
		for _, t := range ts {
			tags = append(tags, t.Name)
		}
	}
	sort.Strings(groups)
	sort.Strings(tags)
	return map[string]any{
		"id":               p.ID,
		"name":             p.Name,
		"first_name":       first,
		"middle_name":      middle,
		"last_name":        last,
		"notes":            p.Notes,
		"notify_birthdays": p.NotifyBirthdays,
		"groups":           groups,
		"tags":             tags,
	}
}

func mcpGiftIdeaPayload(g *ent.GiftIdea) map[string]any {
	out := map[string]any{
		"id":          g.ID,
		"title":       g.Title,
		"notes":       g.Notes,
		"price_cents": g.PriceCents,
		"url":         g.URL,
		"status":      string(g.Status),
		"created_at":  mcpTimeString(g.CreatedAt),
		"updated_at":  mcpTimeString(g.UpdatedAt),
	}
	if g.Edges.Person != nil {
		out["person_id"] = g.Edges.Person.ID
		out["person_name"] = g.Edges.Person.Name
	}
	return out
}

// mcpGroupPayload renders a group with its sorted member names, matching the
// list_groups read tool shape.
func mcpGroupPayload(g *ent.Group) map[string]any {
	members := make([]string, 0, len(g.Edges.People))
	memberIDs := make([]int, 0, len(g.Edges.People))
	for _, p := range g.Edges.People {
		members = append(members, p.Name)
		memberIDs = append(memberIDs, p.ID)
	}
	sort.Strings(members)
	sort.Ints(memberIDs)
	return map[string]any{
		"id":           g.ID,
		"name":         g.Name,
		"description":  g.Description,
		"member_count": len(members),
		"members":      members,
		"member_ids":   memberIDs,
	}
}

func (h *Handler) mcpValidateTagNames(names []string) ([]string, error) {
	normalized, code := validateTagNames(names)
	if code != "" {
		return nil, errors.New("tags: invalid tag name (use 1-30 lowercase letters, digits, '_' or '-')")
	}
	return normalized, nil
}

func (h *Handler) mcpValidateGroupIDs(ctx context.Context, ids []int) error {
	for _, id := range ids {
		if err := mcpRequireID("groups", id); err != nil {
			return errors.New("groups: every group id must be a positive integer")
		}
		if _, err := h.groups.GetByID(ctx, id); err != nil {
			if ent.IsNotFound(err) {
				return fmt.Errorf("groups: group %d not found", id)
			}
			return fmt.Errorf("groups: failed to load group %d", id)
		}
	}
	return nil
}

func (h *Handler) mcpMustPerson(ctx context.Context, id int) (*ent.Person, error) {
	if err := mcpRequireID("id", id); err != nil {
		return nil, err
	}
	p, err := h.people.Get(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("person %d not found", id)
		}
		return nil, errors.New("failed to load person")
	}
	return p, nil
}

func (h *Handler) mcpMustGroup(ctx context.Context, id int) (*ent.Group, error) {
	if err := mcpRequireID("group_id", id); err != nil {
		return nil, err
	}
	g, err := h.groups.GetWithRelations(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("group %d not found", id)
		}
		return nil, errors.New("failed to load group")
	}
	return g, nil
}

// ── Tool definitions ─────────────────────────────────────────────────────

func mcpIntProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "minimum": 1, "description": desc}
}

func mcpStrProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func mcpBoolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func mcpWriteToolDefinitions() []map[string]any {
	eventProps := func(includePerson bool) map[string]any {
		props := map[string]any{
			"type":             mcpStrProp("Event type, e.g. birthday, anniversary, holiday."),
			"date":             mcpStrProp("Reference date as YYYY-MM-DD."),
			"description":      mcpStrProp("Event description."),
			"notes":            mcpStrProp("Free-form notes."),
			"calendar_system":  map[string]any{"type": "string", "enum": []string{"gregorian", "lunar", "hebrew", "hijri"}, "description": "Calendar system (default gregorian)."},
			"lunar_month":      map[string]any{"type": "integer", "minimum": 1, "maximum": 13, "description": "Calendar month for non-Gregorian dates."},
			"lunar_day":        map[string]any{"type": "integer", "minimum": 1, "maximum": 30, "description": "Calendar day for non-Gregorian dates."},
			"lunar_leap":       mcpBoolProp("Leap month flag for the lunar calendar."),
			"frequency":        map[string]any{"type": "string", "enum": []string{"once", "annual", "monthly", "weekly", "every_n"}, "description": "Recurrence frequency (default annual)."},
			"interval":         map[string]any{"type": "integer", "minimum": 1, "maximum": 120, "description": "Interval for every_n frequency (default 1)."},
			"end_date":         mcpStrProp("Optional end date as YYYY-MM-DD; empty clears the bound."),
			"occurrence_count": map[string]any{"type": "integer", "minimum": 1, "description": "Optional maximum number of occurrences; 0 clears the bound on update."},
			"reminder_days":    map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "Optional reminder day offsets overriding the global stages; an empty array clears the override."},
		}
		if includePerson {
			props["person_id"] = mcpIntProp("Person who owns the event (required).")
		}
		return props
	}

	eventUpdateProps := eventProps(false)
	eventUpdateProps["id"] = mcpIntProp("Event ID to update (required).")

	personProps := map[string]any{
		"name":             mcpStrProp("Display name (legacy single-field form)."),
		"first_name":       mcpStrProp("First name."),
		"middle_name":      mcpStrProp("Middle name."),
		"last_name":        mcpStrProp("Last name."),
		"notes":            mcpStrProp("Free-form notes."),
		"groups":           map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "Group IDs; replaces memberships when provided."},
		"tags":             map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Tag names; replaces tags when provided."},
		"notify_birthdays": mcpBoolProp("Whether birthday notifications are enabled for this person."),
	}
	personUpdateProps := map[string]any{"id": mcpIntProp("Person ID to update (required).")}
	for k, v := range personProps {
		personUpdateProps[k] = v
	}

	return []map[string]any{
		{
			"name":        "create_person",
			"description": "Create a person in the shared address book. Give a display name or structured name parts; groups and tags are validated. Rejects a duplicate display name.",
			"inputSchema": mcpInputSchema(personProps),
		},
		{
			"name":        "update_person",
			"description": "Partially update a person's name parts, notes, groups, tags or birthday-notification opt-in. Only supplied fields change; groups/tags replace the existing set when provided.",
			"inputSchema": mcpInputSchema(personUpdateProps, "id"),
		},
		{
			"name":        "delete_person",
			"description": "Delete a person, cascading their gift ideas, relationships, events, notes and tags, and removing stored profile photo files.",
			"inputSchema": mcpInputSchema(map[string]any{"id": mcpIntProp("Person ID to delete (required).")}, "id"),
		},
		{
			"name":        "create_event",
			"description": "Create an event for a person using the same validation as the web form: type, date, calendar system, lunar/Hebrew/Hijri fields, frequency and end bounds.",
			"inputSchema": mcpInputSchema(eventProps(true), "person_id", "type", "date"),
		},
		{
			"name":        "update_event",
			"description": "Partially update an event. Omitted fields keep their stored values; the merged result is validated with the shared event validator.",
			"inputSchema": mcpInputSchema(eventUpdateProps, "id"),
		},
		{
			"name":        "delete_event",
			"description": "Delete an event by ID.",
			"inputSchema": mcpInputSchema(map[string]any{"id": mcpIntProp("Event ID to delete (required).")}, "id"),
		},
		{
			"name":        "add_person_tag",
			"description": "Add a normalized tag (lowercase letters, digits, '_' or '-') to a person.",
			"inputSchema": mcpInputSchema(map[string]any{"person_id": mcpIntProp("Person ID (required)."), "tag": mcpStrProp("Tag name.")}, "person_id", "tag"),
		},
		{
			"name":        "remove_person_tag",
			"description": "Remove a tag from a person. Fails when the person or tag does not exist.",
			"inputSchema": mcpInputSchema(map[string]any{"person_id": mcpIntProp("Person ID (required)."), "tag": mcpStrProp("Tag name.")}, "person_id", "tag"),
		},
		{
			"name":        "add_relationship",
			"description": "Add a typed relationship between two people. Enforces the existing self-link, parent-loop and duplicate guards.",
			"inputSchema": mcpInputSchema(map[string]any{
				"person_id": mcpIntProp("Source person ID (required)."),
				"to_id":     mcpIntProp("Related person ID (required)."),
				"type":      map[string]any{"type": "string", "enum": []string{"partner", "parent", "sibling", "custom"}, "description": "Relationship type."},
				"label":     mcpStrProp("Optional label (max 50 characters)."),
			}, "person_id", "to_id", "type"),
		},
		{
			"name":        "remove_relationship",
			"description": "Remove a relationship by its ID.",
			"inputSchema": mcpInputSchema(map[string]any{"id": mcpIntProp("Relationship ID (required).")}, "id"),
		},
		{
			"name":        "create_person_note",
			"description": "Create a dated note on a person.",
			"inputSchema": mcpInputSchema(map[string]any{
				"person_id": mcpIntProp("Person ID (required)."),
				"note":      mcpStrProp("Note text (required)."),
				"note_date": mcpStrProp("Note date as YYYY-MM-DD (default today)."),
			}, "person_id", "note"),
		},
		{
			"name":        "delete_person_note",
			"description": "Delete a note from a person. The note must belong to that person.",
			"inputSchema": mcpInputSchema(map[string]any{"person_id": mcpIntProp("Person ID (required)."), "note_id": mcpIntProp("Note ID (required).")}, "person_id", "note_id"),
		},
		{
			"name":        "create_gift_idea",
			"description": "Create a gift idea for a person. Validates title, http(s) URL, non-negative price in cents and status; sets the status lifecycle when not 'idea'.",
			"inputSchema": mcpInputSchema(map[string]any{
				"person_id":   mcpIntProp("Person ID (required)."),
				"title":       mcpStrProp("Gift title (required)."),
				"notes":       mcpStrProp("Notes."),
				"price_cents": map[string]any{"type": "integer", "minimum": 0, "description": "Price in cents (non-negative)."},
				"url":         mcpStrProp("Product URL starting with http:// or https://."),
				"status":      map[string]any{"type": "string", "enum": []string{"idea", "purchased", "given", "archived"}, "description": "Status (default idea)."},
			}, "person_id", "title"),
		},
		{
			"name":        "update_gift_idea",
			"description": "Partially update a gift idea's title, notes, price, URL or status. Omitted fields keep their stored values; status changes keep lifecycle timestamps consistent.",
			"inputSchema": mcpInputSchema(map[string]any{
				"id":          mcpIntProp("Gift idea ID (required)."),
				"title":       mcpStrProp("Gift title."),
				"notes":       mcpStrProp("Notes."),
				"price_cents": map[string]any{"type": "integer", "minimum": 0, "description": "Price in cents (non-negative)."},
				"clear_price": mcpBoolProp("Clear the stored price."),
				"url":         mcpStrProp("Product URL starting with http:// or https://."),
				"status":      map[string]any{"type": "string", "enum": []string{"idea", "purchased", "given", "archived"}, "description": "Status."},
			}, "id"),
		},
		{
			"name":        "set_gift_idea_status",
			"description": "Change a gift idea's status, keeping purchase/given/archive lifecycle timestamps consistent.",
			"inputSchema": mcpInputSchema(map[string]any{
				"id":     mcpIntProp("Gift idea ID (required)."),
				"status": map[string]any{"type": "string", "enum": []string{"idea", "purchased", "given", "archived"}, "description": "New status."},
			}, "id", "status"),
		},
		{
			"name":        "delete_gift_idea",
			"description": "Delete a gift idea by ID.",
			"inputSchema": mcpInputSchema(map[string]any{"id": mcpIntProp("Gift idea ID (required).")}, "id"),
		},
		{
			"name":        "create_recurring_rule",
			"description": "Create a recurring calendar rule (nth_weekday, last_weekday, fixed or an Easter-based rule) using the same validation as the web form.",
			"inputSchema": mcpInputSchema(map[string]any{
				"name":         mcpStrProp("Rule name (required)."),
				"pattern_type": map[string]any{"type": "string", "description": "nth_weekday, last_weekday, fixed, easter_sunday, good_friday, easter_monday, ash_wednesday or pentecost."},
				"month":        map[string]any{"type": "integer", "minimum": 1, "maximum": 12, "description": "Month (required for nth_weekday, last_weekday and fixed)."},
				"nth":          map[string]any{"type": "integer", "minimum": 1, "maximum": 5, "description": "Ordinal (required for nth_weekday)."},
				"weekday":      map[string]any{"type": "integer", "minimum": 0, "maximum": 6, "description": "Weekday 0=Sunday..6=Saturday (required for nth_weekday and last_weekday)."},
				"day":          map[string]any{"type": "integer", "minimum": 1, "maximum": 31, "description": "Day (required for fixed)."},
			}, "name", "pattern_type"),
		},
		{
			"name":        "delete_recurring_rule",
			"description": "Delete a recurring rule by ID (accepts a legacy rule row or a rule-backed event). Never deletes ordinary events.",
			"inputSchema": mcpInputSchema(map[string]any{"id": mcpIntProp("Recurring rule ID (required).")}, "id"),
		},
		{
			"name":        "create_group",
			"description": "Admin only. Create a group with a unique name and optional description.",
			"inputSchema": mcpInputSchema(map[string]any{"name": mcpStrProp("Group name (required, unique)."), "description": mcpStrProp("Description.")}, "name"),
		},
		{
			"name":        "delete_group",
			"description": "Admin only. Delete a group after clearing its memberships.",
			"inputSchema": mcpInputSchema(map[string]any{"id": mcpIntProp("Group ID (required).")}, "id"),
		},
		{
			"name":        "set_group_members",
			"description": "Admin only. Replace a group's entire membership with the given person IDs.",
			"inputSchema": mcpInputSchema(map[string]any{
				"group_id":   mcpIntProp("Group ID (required)."),
				"person_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "Person IDs that should be members; empty clears the group."},
			}, "group_id", "person_ids"),
		},
		{
			"name":        "add_group_member",
			"description": "Admin only. Add one person to a group.",
			"inputSchema": mcpInputSchema(map[string]any{"group_id": mcpIntProp("Group ID (required)."), "person_id": mcpIntProp("Person ID (required).")}, "group_id", "person_id"),
		},
		{
			"name":        "remove_group_member",
			"description": "Admin only. Remove one person from a group.",
			"inputSchema": mcpInputSchema(map[string]any{"group_id": mcpIntProp("Group ID (required)."), "person_id": mcpIntProp("Person ID (required).")}, "group_id", "person_id"),
		},
		{
			"name":        "create_share_link",
			"description": "Create an expiring, HMAC-signed public share link for a person or group. Returns the URL; the link is the only capability it grants.",
			"inputSchema": mcpInputSchema(map[string]any{
				"kind": map[string]any{"type": "string", "enum": []string{"person", "group"}, "description": "What the link shares."},
				"id":   mcpIntProp("Person or group ID (required)."),
				"days": map[string]any{"type": "integer", "minimum": 1, "maximum": 90, "description": "Lifetime in days (default 30, clamped to 1-90)."},
			}, "kind", "id"),
		},
		{
			"name":        "register_device",
			"description": "Register an Android FCM device token for the resolved MCP user. The token is stored and never echoed.",
			"inputSchema": mcpInputSchema(map[string]any{"token": mcpStrProp("FCM device token (required)."), "platform": mcpStrProp("Client platform (optional, default android).")}, "token"),
		},
		{
			"name":        "unregister_device",
			"description": "Remove an Android FCM device token from the resolved MCP user.",
			"inputSchema": mcpInputSchema(map[string]any{"token": mcpStrProp("FCM device token (required).")}, "token"),
		},
		{
			"name":        "set_eink_mode",
			"description": "Set the resolved user's e-ink display mode.",
			"inputSchema": mcpInputSchema(map[string]any{"enabled": mcpBoolProp("Whether e-ink mode is enabled (required).")}, "enabled"),
		},
		{
			"name":        "set_locale",
			"description": "Set the resolved user's interface locale. An empty string clears it back to Accept-Language/en.",
			"inputSchema": mcpInputSchema(map[string]any{"locale": mcpStrProp("Locale code such as en, nl or de (empty clears).")}, "locale"),
		},
		{
			"name":        "update_notification_settings",
			"description": "Update the resolved user's notification channel targets/enabled state and optional notification scope (all or selected groups). Targets are validated and never echoed.",
			"inputSchema": mcpInputSchema(map[string]any{
				"channels": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"channel": map[string]any{"type": "string", "enum": notificationChannelOrder, "description": "Channel name."},
							"enabled": mcpBoolProp("Whether the channel is enabled."),
							"target":  mcpStrProp("Destination (email address, webhook URL, chat id, etc.); omit for switch-only channels."),
						},
						"required":             []string{"channel", "enabled"},
						"additionalProperties": false,
					},
					"description": "Channel settings to upsert.",
				},
				"notification_scope_mode":      map[string]any{"type": "string", "enum": []string{"all", "selected"}, "description": "Notification scope mode."},
				"notification_scope_group_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "Group IDs when scope mode is selected."},
			}),
		},
	}
}

// mcpIsWriteTool reports whether name is one of the opt-in write tools,
// regardless of whether writes are currently enabled.
func mcpIsWriteTool(name string) bool {
	for _, t := range mcpWriteToolDefinitions() {
		if t["name"] == name {
			return true
		}
	}
	return false
}

// ── Dispatch ─────────────────────────────────────────────────────────────

func (h *Handler) mcpCallWriteTool(r *http.Request, user *ent.User, name string, rawArgs json.RawMessage) (any, error) {
	// Admin-only tools are checked before any argument work so a non-admin can
	// never probe validation details of admin operations.
	switch name {
	case "create_group", "delete_group", "set_group_members", "add_group_member", "remove_group_member":
		if err := mcpRequireAdmin(user); err != nil {
			return nil, err
		}
	}

	switch name {
	case "create_person":
		return h.mcpCreatePerson(r, user, rawArgs)
	case "update_person":
		return h.mcpUpdatePerson(r, user, rawArgs)
	case "delete_person":
		return h.mcpDeletePerson(r, user, rawArgs)
	case "create_event":
		return h.mcpCreateEvent(r, user, rawArgs)
	case "update_event":
		return h.mcpUpdateEvent(r, user, rawArgs)
	case "delete_event":
		return h.mcpDeleteEvent(r, user, rawArgs)
	case "add_person_tag":
		return h.mcpAddPersonTag(r, user, rawArgs)
	case "remove_person_tag":
		return h.mcpRemovePersonTag(r, user, rawArgs)
	case "add_relationship":
		return h.mcpAddRelationship(r, user, rawArgs)
	case "remove_relationship":
		return h.mcpRemoveRelationship(r, user, rawArgs)
	case "create_person_note":
		return h.mcpCreatePersonNote(r, user, rawArgs)
	case "delete_person_note":
		return h.mcpDeletePersonNote(r, user, rawArgs)
	case "create_gift_idea":
		return h.mcpCreateGiftIdea(r, user, rawArgs)
	case "update_gift_idea":
		return h.mcpUpdateGiftIdea(r, user, rawArgs)
	case "set_gift_idea_status":
		return h.mcpSetGiftIdeaStatus(r, user, rawArgs)
	case "delete_gift_idea":
		return h.mcpDeleteGiftIdea(r, user, rawArgs)
	case "create_recurring_rule":
		return h.mcpCreateRecurringRule(r, user, rawArgs)
	case "delete_recurring_rule":
		return h.mcpDeleteRecurringRule(r, user, rawArgs)
	case "create_group":
		return h.mcpCreateGroup(r, user, rawArgs)
	case "delete_group":
		return h.mcpDeleteGroup(r, user, rawArgs)
	case "set_group_members":
		return h.mcpSetGroupMembers(r, user, rawArgs)
	case "add_group_member":
		return h.mcpAddGroupMember(r, user, rawArgs)
	case "remove_group_member":
		return h.mcpRemoveGroupMember(r, user, rawArgs)
	case "create_share_link":
		return h.mcpCreateShareLink(r, user, rawArgs)
	case "register_device":
		return h.mcpRegisterDevice(r, user, rawArgs)
	case "unregister_device":
		return h.mcpUnregisterDevice(r, user, rawArgs)
	case "set_eink_mode":
		return h.mcpSetEinkMode(r, user, rawArgs)
	case "set_locale":
		return h.mcpSetLocale(r, user, rawArgs)
	case "update_notification_settings":
		return h.mcpUpdateNotificationSettings(r, user, rawArgs)
	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}

// ── People ───────────────────────────────────────────────────────────────

type mcpPersonWriteArgs struct {
	Name            *string   `json:"name"`
	FirstName       *string   `json:"first_name"`
	MiddleName      *string   `json:"middle_name"`
	LastName        *string   `json:"last_name"`
	Notes           *string   `json:"notes"`
	Groups          *[]int    `json:"groups"`
	Tags            *[]string `json:"tags"`
	NotifyBirthdays *bool     `json:"notify_birthdays"`
}

func (req mcpPersonWriteArgs) nameParts() (first, middle, last, legacy string) {
	if req.FirstName != nil {
		first = strings.TrimSpace(*req.FirstName)
	}
	if req.MiddleName != nil {
		middle = strings.TrimSpace(*req.MiddleName)
	}
	if req.LastName != nil {
		last = strings.TrimSpace(*req.LastName)
	}
	if req.Name != nil {
		legacy = strings.TrimSpace(*req.Name)
	}
	return first, middle, last, legacy
}

func (req mcpPersonWriteArgs) empty() bool {
	return req.Name == nil && req.FirstName == nil && req.MiddleName == nil &&
		req.LastName == nil && req.Notes == nil && req.Groups == nil &&
		req.Tags == nil && req.NotifyBirthdays == nil
}

func (h *Handler) mcpCreatePerson(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args mcpPersonWriteArgs
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	first, middle, last, legacy := args.nameParts()
	display := personname.DisplayName(first, middle, last, legacy)
	if display == "" {
		return nil, errors.New("validation failed: name: a display name or at least one name part is required")
	}
	var tagNames []string
	if args.Groups != nil {
		if err := h.mcpValidateGroupIDs(ctx, *args.Groups); err != nil {
			return nil, err
		}
	}
	if args.Tags != nil {
		normalized, err := h.mcpValidateTagNames(*args.Tags)
		if err != nil {
			return nil, err
		}
		tagNames = normalized
	}
	notes := ""
	if args.Notes != nil {
		notes = *args.Notes
	}

	if existing, err := h.people.FindByName(ctx, display); err == nil && existing != nil {
		return nil, fmt.Errorf("conflict: a person named %q already exists", display)
	}

	p, err := h.people.CreateStructured(ctx, display, first, middle, last, notes, "")
	if err != nil {
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("conflict: a person named %q already exists", display)
		}
		return nil, errors.New("failed to create person")
	}
	if args.Groups != nil {
		if err := h.syncPersonGroups(ctx, p.ID, *args.Groups); err != nil {
			return nil, errors.New("failed to update person groups")
		}
	}
	if args.Tags != nil {
		if err := h.syncPersonTags(ctx, p.ID, tagNames); err != nil {
			return nil, errors.New("failed to update person tags")
		}
	}
	if args.NotifyBirthdays != nil && *args.NotifyBirthdays != p.NotifyBirthdays {
		updated, err := h.people.SetNotifyBirthdays(ctx, p.ID, *args.NotifyBirthdays)
		if err != nil {
			return nil, errors.New("failed to update notify_birthdays")
		}
		p = updated
	}

	h.mcpAudit(ctx, user, "person.create", strconv.Itoa(p.ID))
	h.mcpNotifyNewItem(r, user, "person", p.Name,
		formatNewItemMessage(localeFromRequest(r), "notifications.new_person_added", "New person added: %s", p.Name),
		fmt.Sprintf("/people/%d", p.ID))

	return map[string]any{
		"user":   mcpUserSummary(user),
		"person": h.mcpPersonPayload(ctx, p),
	}, nil
}

func (h *Handler) mcpUpdatePerson(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		ID int `json:"id"`
		mcpPersonWriteArgs
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if err := mcpRequireID("id", args.ID); err != nil {
		return nil, err
	}
	if args.mcpPersonWriteArgs.empty() {
		return nil, errors.New("no fields to update")
	}
	person, err := h.mcpMustPerson(ctx, args.ID)
	if err != nil {
		return nil, err
	}

	first, middle, last := existingNameParts(person)
	display := person.Name
	legacy := person.Name
	structuredChanged := args.FirstName != nil || args.MiddleName != nil || args.LastName != nil
	nameChanged := args.Name != nil
	if args.FirstName != nil {
		first = strings.TrimSpace(*args.FirstName)
	}
	if args.MiddleName != nil {
		middle = strings.TrimSpace(*args.MiddleName)
	}
	if args.LastName != nil {
		last = strings.TrimSpace(*args.LastName)
	}
	if nameChanged {
		legacy = strings.TrimSpace(*args.Name)
	}
	switch {
	case structuredChanged:
		display = personname.DisplayName(first, middle, last, legacy)
	case nameChanged:
		display = legacy
	}
	if display == "" {
		return nil, errors.New("validation failed: name: a person name must not be empty")
	}
	notes := person.Notes
	if args.Notes != nil {
		notes = *args.Notes
	}
	var tagNames []string
	if args.Groups != nil {
		if err := h.mcpValidateGroupIDs(ctx, *args.Groups); err != nil {
			return nil, err
		}
	}
	if args.Tags != nil {
		normalized, err := h.mcpValidateTagNames(*args.Tags)
		if err != nil {
			return nil, err
		}
		tagNames = normalized
	}

	updated, err := h.people.UpdateStructured(ctx, args.ID, display, first, middle, last, notes, "")
	if err != nil {
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("conflict: a person named %q already exists", display)
		}
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("person %d not found", args.ID)
		}
		return nil, errors.New("failed to update person")
	}
	if args.Groups != nil {
		if err := h.syncPersonGroups(ctx, args.ID, *args.Groups); err != nil {
			return nil, errors.New("failed to update person groups")
		}
	}
	if args.Tags != nil {
		if err := h.syncPersonTags(ctx, args.ID, tagNames); err != nil {
			return nil, errors.New("failed to update person tags")
		}
	}
	if args.NotifyBirthdays != nil {
		updated, err = h.people.SetNotifyBirthdays(ctx, args.ID, *args.NotifyBirthdays)
		if err != nil {
			return nil, errors.New("failed to update notify_birthdays")
		}
	}

	h.mcpAudit(ctx, user, "person.update", strconv.Itoa(args.ID))
	return map[string]any{
		"user":   mcpUserSummary(user),
		"person": h.mcpPersonPayload(ctx, updated),
	}, nil
}

func (h *Handler) mcpDeletePerson(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		ID int `json:"id"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if _, err := h.mcpMustPerson(ctx, args.ID); err != nil {
		return nil, err
	}
	if err := h.people.Delete(ctx, args.ID); err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("person %d not found", args.ID)
		}
		return nil, errors.New("failed to delete person")
	}
	if h.photoStore != nil {
		if err := h.photoStore.DeletePerson(args.ID); err != nil {
			// Photo cleanup is best-effort, matching the web/REST delete path.
			_ = err
		}
	}
	h.mcpAudit(ctx, user, "person.delete", strconv.Itoa(args.ID))
	return map[string]any{
		"user":    mcpUserSummary(user),
		"deleted": true,
		"id":      args.ID,
	}, nil
}

// ── Events ───────────────────────────────────────────────────────────────

type mcpEventArgs struct {
	PersonID        *int    `json:"person_id"`
	Type            *string `json:"type"`
	Date            *string `json:"date"`
	Description     *string `json:"description"`
	Notes           *string `json:"notes"`
	CalendarSystem  *string `json:"calendar_system"`
	LunarMonth      *int    `json:"lunar_month"`
	LunarDay        *int    `json:"lunar_day"`
	LunarLeap       *bool   `json:"lunar_leap"`
	Frequency       *string `json:"frequency"`
	Interval        *int    `json:"interval"`
	EndDate         *string `json:"end_date"`
	OccurrenceCount *int    `json:"occurrence_count"`
	ReminderDays    *[]int  `json:"reminder_days"`
}

func intListToCSV(items []int) string {
	parts := make([]string, 0, len(items))
	for _, v := range items {
		parts = append(parts, strconv.Itoa(v))
	}
	return strings.Join(parts, ",")
}

// apply overlays supplied event fields onto base. It mirrors eventWriteRequest
// applied to the shared event validator input.
func (args mcpEventArgs) apply(base eventFormInput) eventFormInput {
	if args.Type != nil {
		base.Type = *args.Type
	}
	if args.Date != nil {
		base.Date = *args.Date
	}
	if args.Description != nil {
		base.Description = *args.Description
	}
	if args.Notes != nil {
		base.Notes = *args.Notes
	}
	if args.CalendarSystem != nil {
		base.CalendarSystem = *args.CalendarSystem
	}
	if args.LunarMonth != nil {
		base.LunarMonth = strconv.Itoa(*args.LunarMonth)
	}
	if args.LunarDay != nil {
		base.LunarDay = strconv.Itoa(*args.LunarDay)
	}
	if args.LunarLeap != nil {
		base.LunarLeap = *args.LunarLeap
	}
	if args.Frequency != nil {
		base.Frequency = *args.Frequency
	}
	if args.Interval != nil {
		base.Interval = strconv.Itoa(*args.Interval)
	}
	if args.EndDate != nil {
		base.EndDate = *args.EndDate
	}
	if args.OccurrenceCount != nil {
		if *args.OccurrenceCount == 0 {
			base.OccurrenceCount = ""
		} else {
			base.OccurrenceCount = strconv.Itoa(*args.OccurrenceCount)
		}
	}
	if args.ReminderDays != nil {
		base.ReminderDays = intListToCSV(*args.ReminderDays)
	}
	return base
}

func (h *Handler) mcpCreateEvent(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args mcpEventArgs
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if args.PersonID == nil || *args.PersonID <= 0 {
		return nil, errors.New("validation failed: person_id is required and must be a positive integer")
	}
	person, err := h.mcpMustPerson(ctx, *args.PersonID)
	if err != nil {
		return nil, err
	}
	in := args.apply(eventFormInput{})
	validated, codes := validateEventInput(in)
	if len(codes) > 0 {
		return nil, mcpValidationError(codes)
	}
	schedule := repository.NewEventSchedule(validated.Frequency, validated.Interval, validated.EndDate, validated.OccurrenceCount)
	created, err := h.events.CreateForPersonWithSchedule(ctx, person.ID, validated.Type, validated.Date, in.Description, validated.CalendarSystem, validated.StoredMonth, validated.LunarDay, validated.StoredLeap, schedule)
	if err != nil {
		return nil, errors.New("failed to create event")
	}
	if in.Notes != "" {
		updated, err := h.events.SetNotes(ctx, created.ID, in.Notes)
		if err != nil {
			return nil, errors.New("failed to save event notes")
		}
		created = updated
	}
	if args.ReminderDays != nil {
		updated, err := h.events.SetReminderDays(ctx, created.ID, validated.ReminderDays)
		if err != nil {
			return nil, errors.New("failed to save event reminder days")
		}
		created = updated
	}
	if withOwner, err := h.events.GetWithOwner(ctx, created.ID); err == nil {
		created = withOwner
	}

	h.mcpAudit(ctx, user, "event.create", strconv.Itoa(created.ID))
	title := strings.TrimSpace(person.Name + " - " + validated.Type)
	if person.Name == "" {
		title = validated.Type
	}
	h.mcpNotifyNewItem(r, user, "event", title,
		formatNewItemMessage(localeFromRequest(r), "notifications.new_event_added", "New event added: %s", title),
		fmt.Sprintf("/people/%d", person.ID))

	return map[string]any{
		"user":  mcpUserSummary(user),
		"event": eventWriteDTO(created),
	}, nil
}

func (h *Handler) mcpUpdateEvent(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		ID int `json:"id"`
		mcpEventArgs
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if err := mcpRequireID("id", args.ID); err != nil {
		return nil, err
	}
	if args.PersonID != nil {
		return nil, errors.New(`invalid tool arguments: json: unknown field "person_id"`)
	}
	existing, err := h.events.Get(ctx, args.ID)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("event %d not found", args.ID)
		}
		return nil, errors.New("failed to load event")
	}
	in := args.apply(eventInputFromStored(existing))
	validated, codes := validateEventInput(in)
	if len(codes) > 0 {
		return nil, mcpValidationError(codes)
	}
	schedule := repository.NewEventSchedule(validated.Frequency, validated.Interval, validated.EndDate, validated.OccurrenceCount)
	updated, err := h.events.UpdateWithSchedule(ctx, args.ID, validated.Type, validated.Date, in.Description, validated.CalendarSystem, validated.StoredMonth, validated.LunarDay, validated.StoredLeap, schedule)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("event %d not found", args.ID)
		}
		return nil, errors.New("failed to update event")
	}
	if in.Notes != existing.Notes {
		updated, err = h.events.SetNotes(ctx, args.ID, in.Notes)
		if err != nil {
			return nil, errors.New("failed to update event notes")
		}
	}
	if args.ReminderDays != nil {
		updated, err = h.events.SetReminderDays(ctx, args.ID, validated.ReminderDays)
		if err != nil {
			return nil, errors.New("failed to update event reminder days")
		}
	}
	if withOwner, err := h.events.GetWithOwner(ctx, args.ID); err == nil {
		updated = withOwner
	}
	h.mcpAudit(ctx, user, "event.update", strconv.Itoa(args.ID))
	return map[string]any{
		"user":  mcpUserSummary(user),
		"event": eventWriteDTO(updated),
	}, nil
}

func (h *Handler) mcpDeleteEvent(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		ID int `json:"id"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if err := mcpRequireID("id", args.ID); err != nil {
		return nil, err
	}
	if _, err := h.events.Get(ctx, args.ID); err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("event %d not found", args.ID)
		}
		return nil, errors.New("failed to load event")
	}
	if err := h.events.Delete(ctx, args.ID); err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("event %d not found", args.ID)
		}
		return nil, errors.New("failed to delete event")
	}
	h.mcpAudit(ctx, user, "event.delete", strconv.Itoa(args.ID))
	return map[string]any{
		"user":    mcpUserSummary(user),
		"deleted": true,
		"id":      args.ID,
	}, nil
}

// ── Tags ─────────────────────────────────────────────────────────────────

type mcpPersonTagArgs struct {
	PersonID int    `json:"person_id"`
	Tag      string `json:"tag"`
}

func (h *Handler) mcpPersonTagsPayload(ctx context.Context, user *ent.User, personID int) (map[string]any, error) {
	tags := []string{}
	if ts, err := h.tags.ListByPerson(ctx, personID); err == nil {
		for _, t := range ts {
			tags = append(tags, t.Name)
		}
	}
	sort.Strings(tags)
	return map[string]any{
		"user":      mcpUserSummary(user),
		"person_id": personID,
		"tags":      tags,
	}, nil
}

func (h *Handler) mcpAddPersonTag(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args mcpPersonTagArgs
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if _, err := h.mcpMustPerson(ctx, args.PersonID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Tag) == "" {
		return nil, errors.New("validation failed: tag is required")
	}
	normalized, err := h.mcpValidateTagNames([]string{args.Tag})
	if err != nil {
		return nil, err
	}
	if err := h.tags.AddToPerson(ctx, args.PersonID, normalized[0]); err != nil {
		return nil, errors.New("failed to add tag")
	}
	return h.mcpPersonTagsPayload(ctx, user, args.PersonID)
}

func (h *Handler) mcpRemovePersonTag(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args mcpPersonTagArgs
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if _, err := h.mcpMustPerson(ctx, args.PersonID); err != nil {
		return nil, err
	}
	name := repository.NormalizeTag(args.Tag)
	if name == "" {
		return nil, errors.New("validation failed: tag is required")
	}
	if err := h.tags.RemoveFromPerson(ctx, args.PersonID, name); err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("tag %q not found", name)
		}
		return nil, errors.New("failed to remove tag")
	}
	return h.mcpPersonTagsPayload(ctx, user, args.PersonID)
}

// ── Relationships ────────────────────────────────────────────────────────

func (h *Handler) mcpAddRelationship(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		PersonID int     `json:"person_id"`
		ToID     int     `json:"to_id"`
		Type     string  `json:"type"`
		Label    *string `json:"label"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if err := mcpRequireID("person_id", args.PersonID); err != nil {
		return nil, err
	}
	if err := mcpRequireID("to_id", args.ToID); err != nil {
		return nil, err
	}
	if _, err := h.mcpMustPerson(ctx, args.PersonID); err != nil {
		return nil, err
	}
	if _, err := h.mcpMustPerson(ctx, args.ToID); err != nil {
		return nil, err
	}
	relType := strings.TrimSpace(args.Type)
	switch relType {
	case "partner", "parent", "sibling", "custom":
	default:
		return nil, fmt.Errorf("validation failed: type must be partner, parent, sibling or custom (got %q)", args.Type)
	}
	label := ""
	if args.Label != nil {
		label = strings.TrimSpace(*args.Label)
	}
	if len([]rune(label)) > 50 {
		return nil, errors.New("validation failed: label must be at most 50 characters")
	}
	rel, err := h.relationships.Add(ctx, args.PersonID, args.ToID, relType, label)
	if err != nil {
		var self *repository.SelfLinkError
		var loop *repository.ParentLoopError
		var dup *repository.DuplicateRelationshipError
		switch {
		case errors.As(err, &self), errors.As(err, &loop), errors.As(err, &dup):
			return nil, errors.New(err.Error())
		default:
			if ent.IsConstraintError(err) {
				return nil, errors.New("conflict: relationship already exists")
			}
			return nil, errors.New("failed to add relationship")
		}
	}
	out := map[string]any{
		"id":      rel.ID,
		"from_id": rel.FromID,
		"to_id":   rel.ToID,
		"type":    string(rel.Type),
	}
	if rel.Label != nil {
		out["label"] = *rel.Label
	}
	return map[string]any{
		"user":         mcpUserSummary(user),
		"relationship": out,
	}, nil
}

func (h *Handler) mcpRemoveRelationship(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		ID int `json:"id"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if err := mcpRequireID("id", args.ID); err != nil {
		return nil, err
	}
	if _, err := h.client.Relationship.Get(ctx, args.ID); err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("relationship %d not found", args.ID)
		}
		return nil, errors.New("failed to load relationship")
	}
	if err := h.relationships.Remove(ctx, args.ID); err != nil {
		return nil, errors.New("failed to remove relationship")
	}
	return map[string]any{
		"user":    mcpUserSummary(user),
		"deleted": true,
		"id":      args.ID,
	}, nil
}

// ── Person notes ─────────────────────────────────────────────────────────

func (h *Handler) mcpCreatePersonNote(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		PersonID int     `json:"person_id"`
		Note     string  `json:"note"`
		NoteDate *string `json:"note_date"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if _, err := h.mcpMustPerson(ctx, args.PersonID); err != nil {
		return nil, err
	}
	text := strings.TrimSpace(args.Note)
	if text == "" {
		return nil, errors.New("validation failed: note is required")
	}
	noteDate := time.Now()
	if args.NoteDate != nil && strings.TrimSpace(*args.NoteDate) != "" {
		parsed, err := time.Parse("2006-01-02", strings.TrimSpace(*args.NoteDate))
		if err != nil {
			return nil, errors.New("validation failed: note_date must be YYYY-MM-DD")
		}
		noteDate = parsed
	}
	note, err := h.personNotes.Create(ctx, args.PersonID, text, noteDate)
	if err != nil {
		return nil, errors.New("failed to save note")
	}
	return map[string]any{
		"user": mcpUserSummary(user),
		"note": personNoteDTO(note),
	}, nil
}

func (h *Handler) mcpDeletePersonNote(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		PersonID int `json:"person_id"`
		NoteID   int `json:"note_id"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if _, err := h.mcpMustPerson(ctx, args.PersonID); err != nil {
		return nil, err
	}
	if err := mcpRequireID("note_id", args.NoteID); err != nil {
		return nil, err
	}
	if _, err := h.personNotes.Get(ctx, args.PersonID, args.NoteID); err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("note %d not found for person %d", args.NoteID, args.PersonID)
		}
		return nil, errors.New("failed to load note")
	}
	if err := h.personNotes.Delete(ctx, args.PersonID, args.NoteID); err != nil {
		return nil, errors.New("failed to delete note")
	}
	return map[string]any{
		"user":    mcpUserSummary(user),
		"deleted": true,
		"id":      args.NoteID,
	}, nil
}

// ── Gift ideas ───────────────────────────────────────────────────────────

func (h *Handler) mcpLoadGiftWithPerson(ctx context.Context, id int) (*ent.GiftIdea, error) {
	g, err := h.client.GiftIdea.Query().Where(giftidea.IDEQ(id)).WithPerson().Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("gift idea %d not found", id)
		}
		return nil, errors.New("failed to load gift idea")
	}
	return g, nil
}

func mcpValidateGiftURL(raw string) (string, error) {
	u := strings.TrimSpace(raw)
	if u != "" && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return "", errors.New("validation failed: url must start with http:// or https://")
	}
	return u, nil
}

func mcpValidateGiftPrice(v *int) error {
	if v != nil && *v < 0 {
		return errors.New("validation failed: price_cents must be >= 0")
	}
	return nil
}

func mcpParseGiftStatus(raw string) (giftidea.Status, error) {
	status := giftidea.Status(strings.TrimSpace(strings.ToLower(raw)))
	if err := giftidea.StatusValidator(status); err != nil {
		return "", fmt.Errorf("validation failed: status must be idea, purchased, given or archived (got %q)", raw)
	}
	return status, nil
}

func (h *Handler) mcpCreateGiftIdea(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		PersonID   int     `json:"person_id"`
		Title      string  `json:"title"`
		Notes      *string `json:"notes"`
		PriceCents *int    `json:"price_cents"`
		URL        *string `json:"url"`
		Status     *string `json:"status"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if _, err := h.mcpMustPerson(ctx, args.PersonID); err != nil {
		return nil, err
	}
	title := strings.TrimSpace(args.Title)
	if title == "" {
		return nil, errors.New("validation failed: title is required")
	}
	if err := mcpValidateGiftPrice(args.PriceCents); err != nil {
		return nil, err
	}
	urlStr := ""
	if args.URL != nil {
		u, err := mcpValidateGiftURL(*args.URL)
		if err != nil {
			return nil, err
		}
		urlStr = u
	}
	status := giftidea.StatusIdea
	if args.Status != nil {
		s, err := mcpParseGiftStatus(*args.Status)
		if err != nil {
			return nil, err
		}
		status = s
	}
	notes := ""
	if args.Notes != nil {
		notes = strings.TrimSpace(*args.Notes)
	}
	g, err := h.giftIdeas.Create(ctx, args.PersonID, title, notes, args.PriceCents, urlStr)
	if err != nil {
		return nil, errors.New("failed to create gift idea")
	}
	if status != g.Status {
		if updated, err := h.giftIdeas.SetStatus(ctx, g.ID, status); err == nil {
			g = updated
		} else {
			return nil, errors.New("failed to set gift idea status")
		}
		if withPerson, err := h.mcpLoadGiftWithPerson(ctx, g.ID); err == nil {
			g = withPerson
		}
	} else if withPerson, err := h.mcpLoadGiftWithPerson(ctx, g.ID); err == nil {
		g = withPerson
	}
	return map[string]any{
		"user":      mcpUserSummary(user),
		"gift_idea": mcpGiftIdeaPayload(g),
	}, nil
}

func (h *Handler) mcpUpdateGiftIdea(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		ID         int     `json:"id"`
		Title      *string `json:"title"`
		Notes      *string `json:"notes"`
		PriceCents *int    `json:"price_cents"`
		ClearPrice *bool   `json:"clear_price"`
		URL        *string `json:"url"`
		Status     *string `json:"status"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if err := mcpRequireID("id", args.ID); err != nil {
		return nil, err
	}
	if args.Title == nil && args.Notes == nil && args.PriceCents == nil && args.ClearPrice == nil && args.URL == nil && args.Status == nil {
		return nil, errors.New("no fields to update")
	}
	current, err := h.mcpLoadGiftWithPerson(ctx, args.ID)
	if err != nil {
		return nil, err
	}
	if user != nil && user.LinkedPersonID != nil && current.Edges.Person != nil && *user.LinkedPersonID == current.Edges.Person.ID {
		return nil, errors.New("forbidden: cannot edit gift ideas for your own linked profile")
	}
	title := current.Title
	if args.Title != nil {
		title = strings.TrimSpace(*args.Title)
	}
	if title == "" {
		return nil, errors.New("validation failed: title is required")
	}
	notes := current.Notes
	if args.Notes != nil {
		notes = strings.TrimSpace(*args.Notes)
	}
	urlStr := current.URL
	if args.URL != nil {
		u, err := mcpValidateGiftURL(*args.URL)
		if err != nil {
			return nil, err
		}
		urlStr = u
	}
	price := current.PriceCents
	if args.PriceCents != nil {
		if err := mcpValidateGiftPrice(args.PriceCents); err != nil {
			return nil, err
		}
		price = args.PriceCents
	}
	if args.ClearPrice != nil && *args.ClearPrice {
		price = nil
	}
	status := current.Status
	if args.Status != nil {
		s, err := mcpParseGiftStatus(*args.Status)
		if err != nil {
			return nil, err
		}
		status = s
	}
	updated, err := h.giftIdeas.Update(ctx, args.ID, title, notes, price, urlStr, status)
	if err != nil {
		return nil, errors.New("failed to update gift idea")
	}
	if withPerson, err := h.mcpLoadGiftWithPerson(ctx, updated.ID); err == nil {
		updated = withPerson
	}
	return map[string]any{
		"user":      mcpUserSummary(user),
		"gift_idea": mcpGiftIdeaPayload(updated),
	}, nil
}

func (h *Handler) mcpSetGiftIdeaStatus(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		ID     int    `json:"id"`
		Status string `json:"status"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if err := mcpRequireID("id", args.ID); err != nil {
		return nil, err
	}
	status, err := mcpParseGiftStatus(args.Status)
	if err != nil {
		return nil, err
	}
	current, err := h.mcpLoadGiftWithPerson(ctx, args.ID)
	if err != nil {
		return nil, err
	}
	if user != nil && user.LinkedPersonID != nil && current.Edges.Person != nil && *user.LinkedPersonID == current.Edges.Person.ID {
		return nil, errors.New("forbidden: cannot edit gift ideas for your own linked profile")
	}
	updated, err := h.giftIdeas.SetStatus(ctx, args.ID, status)
	if err != nil {
		return nil, errors.New("failed to update gift idea status")
	}
	if withPerson, err := h.mcpLoadGiftWithPerson(ctx, updated.ID); err == nil {
		updated = withPerson
	}
	return map[string]any{
		"user":      mcpUserSummary(user),
		"gift_idea": mcpGiftIdeaPayload(updated),
	}, nil
}

func (h *Handler) mcpDeleteGiftIdea(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		ID int `json:"id"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if err := mcpRequireID("id", args.ID); err != nil {
		return nil, err
	}
	if _, err := h.mcpLoadGiftWithPerson(ctx, args.ID); err != nil {
		return nil, err
	}
	if err := h.giftIdeas.Delete(ctx, args.ID); err != nil {
		return nil, errors.New("failed to delete gift idea")
	}
	return map[string]any{
		"user":    mcpUserSummary(user),
		"deleted": true,
		"id":      args.ID,
	}, nil
}

// ── Recurring rules ──────────────────────────────────────────────────────

func (h *Handler) mcpCreateRecurringRule(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		Name        string `json:"name"`
		PatternType string `json:"pattern_type"`
		Month       *int   `json:"month"`
		Nth         *int   `json:"nth"`
		Weekday     *int   `json:"weekday"`
		Day         *int   `json:"day"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	str := func(v *int) string {
		if v == nil {
			return ""
		}
		return strconv.Itoa(*v)
	}
	event, errs := h.createRecurringRuleCore(ctx, args.Name, args.PatternType, str(args.Month), str(args.Nth), str(args.Weekday), str(args.Day), time.Now().Year())
	if len(errs) > 0 {
		return nil, mcpValidationError(errs)
	}
	out := map[string]any{
		"id":        event.ID,
		"name":      event.Description,
		"event_id":  event.ID,
		"type":      event.Type,
		"date":      event.Date.Format("2006-01-02"),
		"rule_kind": event.RuleKind,
		"frequency": event.Frequency,
	}
	if event.RuleOrdinal != nil {
		out["rule_ordinal"] = *event.RuleOrdinal
	}
	if event.RuleWeekday != nil {
		out["rule_weekday"] = *event.RuleWeekday
	}
	return map[string]any{
		"user": mcpUserSummary(user),
		"rule": out,
	}, nil
}

func (h *Handler) mcpDeleteRecurringRule(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		ID int `json:"id"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if err := mcpRequireID("id", args.ID); err != nil {
		return nil, err
	}
	// Prefer a legacy recurring-rule row (what list_recurring_rules reads),
	// otherwise fall back to a rule-backed event (what the web form creates).
	if _, err := h.recurringRules.Get(ctx, args.ID); err == nil {
		if err := h.recurringRules.Delete(ctx, args.ID); err != nil {
			return nil, errors.New("failed to delete recurring rule")
		}
		return map[string]any{
			"user":     mcpUserSummary(user),
			"deleted":  true,
			"id":       args.ID,
			"rule_ref": "legacy_rule",
		}, nil
	}
	event, err := h.events.Get(ctx, args.ID)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("recurring rule %d not found", args.ID)
		}
		return nil, errors.New("failed to load recurring rule")
	}
	if !recurring.IsRuleEvent(event) {
		return nil, fmt.Errorf("event %d is not a recurring rule", args.ID)
	}
	if err := h.events.Delete(ctx, args.ID); err != nil {
		return nil, errors.New("failed to delete recurring rule")
	}
	return map[string]any{
		"user":     mcpUserSummary(user),
		"deleted":  true,
		"id":       args.ID,
		"rule_ref": "event",
	}, nil
}

// ── Groups (admin only) ──────────────────────────────────────────────────

func (h *Handler) mcpGroupByID(ctx context.Context, id int) (map[string]any, error) {
	g, err := h.mcpMustGroup(ctx, id)
	if err != nil {
		return nil, err
	}
	return mcpGroupPayload(g), nil
}

func (h *Handler) mcpCreateGroup(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		Name        string  `json:"name"`
		Description *string `json:"description"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return nil, errors.New("validation failed: name is required")
	}
	description := ""
	if args.Description != nil {
		description = *args.Description
	}
	if existing, err := h.groups.FindByName(ctx, name); err == nil && existing != nil {
		return nil, fmt.Errorf("conflict: a group named %q already exists", name)
	}
	g, err := h.groups.Create(ctx, name, description)
	if err != nil {
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("conflict: a group named %q already exists", name)
		}
		return nil, errors.New("failed to create group")
	}
	g, err = h.groups.GetWithRelations(ctx, g.ID)
	if err != nil {
		return nil, errors.New("failed to load group")
	}
	return map[string]any{
		"user":  mcpUserSummary(user),
		"group": mcpGroupPayload(g),
	}, nil
}

func (h *Handler) mcpDeleteGroup(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		ID int `json:"id"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if err := mcpRequireID("id", args.ID); err != nil {
		return nil, err
	}
	if _, err := h.mcpMustGroup(ctx, args.ID); err != nil {
		return nil, err
	}
	if err := h.groups.Delete(ctx, args.ID); err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("group %d not found", args.ID)
		}
		return nil, errors.New("failed to delete group")
	}
	h.mcpAudit(ctx, user, "group.delete", strconv.Itoa(args.ID))
	return map[string]any{
		"user":    mcpUserSummary(user),
		"deleted": true,
		"id":      args.ID,
	}, nil
}

func (h *Handler) mcpSetGroupMembers(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		GroupID   int   `json:"group_id"`
		PersonIDs []int `json:"person_ids"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if _, err := h.mcpMustGroup(ctx, args.GroupID); err != nil {
		return nil, err
	}
	if args.PersonIDs == nil {
		return nil, errors.New("validation failed: person_ids is required (use an empty array to clear the group)")
	}
	seen := make(map[int]bool, len(args.PersonIDs))
	ids := make([]int, 0, len(args.PersonIDs))
	for _, pid := range args.PersonIDs {
		if err := mcpRequireID("person_ids", pid); err != nil {
			return nil, errors.New("validation failed: person_ids must contain positive integers")
		}
		if seen[pid] {
			continue
		}
		seen[pid] = true
		if _, err := h.mcpMustPerson(ctx, pid); err != nil {
			return nil, err
		}
		ids = append(ids, pid)
	}
	if err := h.groups.SetMembers(ctx, args.GroupID, ids); err != nil {
		return nil, errors.New("failed to set group members")
	}
	group, err := h.mcpGroupByID(ctx, args.GroupID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"user":  mcpUserSummary(user),
		"group": group,
	}, nil
}

func (h *Handler) mcpAddGroupMember(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		GroupID  int `json:"group_id"`
		PersonID int `json:"person_id"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if _, err := h.mcpMustGroup(ctx, args.GroupID); err != nil {
		return nil, err
	}
	if _, err := h.mcpMustPerson(ctx, args.PersonID); err != nil {
		return nil, err
	}
	if err := h.groups.AddPerson(ctx, args.GroupID, args.PersonID); err != nil {
		return nil, errors.New("failed to add group member")
	}
	group, err := h.mcpGroupByID(ctx, args.GroupID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"user":  mcpUserSummary(user),
		"group": group,
	}, nil
}

func (h *Handler) mcpRemoveGroupMember(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		GroupID  int `json:"group_id"`
		PersonID int `json:"person_id"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	group, err := h.mcpMustGroup(ctx, args.GroupID)
	if err != nil {
		return nil, err
	}
	if _, err := h.mcpMustPerson(ctx, args.PersonID); err != nil {
		return nil, err
	}
	member := false
	for _, p := range group.Edges.People {
		if p.ID == args.PersonID {
			member = true
			break
		}
	}
	if !member {
		return nil, fmt.Errorf("person %d is not a member of group %d", args.PersonID, args.GroupID)
	}
	if err := h.groups.RemovePerson(ctx, args.GroupID, args.PersonID); err != nil {
		return nil, errors.New("failed to remove group member")
	}
	updated, err := h.mcpGroupByID(ctx, args.GroupID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"user":  mcpUserSummary(user),
		"group": updated,
	}, nil
}

// ── Share links ──────────────────────────────────────────────────────────

func (h *Handler) mcpCreateShareLink(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		Kind string `json:"kind"`
		ID   int    `json:"id"`
		Days *int   `json:"days"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	kind := strings.TrimSpace(args.Kind)
	if kind != sharedlink.KindPerson && kind != sharedlink.KindGroup {
		return nil, fmt.Errorf("validation failed: kind must be person or group (got %q)", args.Kind)
	}
	if err := mcpRequireID("id", args.ID); err != nil {
		return nil, err
	}
	switch kind {
	case sharedlink.KindPerson:
		if _, err := h.mcpMustPerson(ctx, args.ID); err != nil {
			return nil, err
		}
	case sharedlink.KindGroup:
		if _, err := h.groups.GetByID(ctx, args.ID); err != nil {
			if ent.IsNotFound(err) {
				return nil, fmt.Errorf("group %d not found", args.ID)
			}
			return nil, errors.New("failed to load group")
		}
	}
	ttl := sharedlink.DefaultTTL
	if args.Days != nil {
		days := *args.Days
		if days < shareDaysMin {
			days = shareDaysMin
		}
		if days > shareDaysMax {
			days = shareDaysMax
		}
		ttl = time.Duration(days) * 24 * time.Hour
	}
	now := time.Now()
	token, err := sharedlink.NewSigner(h.shareSecret()).Sign(kind, args.ID, ttl, now)
	if err != nil {
		if errors.Is(err, sharedlink.ErrNoSecret) {
			return nil, errors.New("share links are unavailable: no signing key is configured")
		}
		return nil, errors.New("failed to create share link")
	}
	link := h.absoluteShareURL(r, token)
	return map[string]any{
		"user":       mcpUserSummary(user),
		"kind":       kind,
		"id":         args.ID,
		"url":        link,
		"expires_at": now.Add(ttl).UTC().Format(time.RFC3339),
	}, nil
}

// ── Devices ──────────────────────────────────────────────────────────────

func (h *Handler) mcpRegisterDevice(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		Token    string  `json:"token"`
		Platform *string `json:"platform"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	token := strings.TrimSpace(args.Token)
	if token == "" {
		return nil, errors.New("validation failed: token is required")
	}
	if len(token) > 4096 {
		return nil, errors.New("validation failed: token is too long")
	}
	platform := "android"
	if args.Platform != nil && strings.TrimSpace(*args.Platform) != "" {
		platform = strings.TrimSpace(*args.Platform)
		if len(platform) > 32 {
			return nil, errors.New("validation failed: platform is too long")
		}
	}
	if h.pushSubs == nil {
		return nil, errors.New("device registration is unavailable")
	}
	if _, err := h.pushSubs.Upsert(ctx, user.ID, fcmDeviceEndpointPrefix+token, "fcm", "fcm"); err != nil {
		return nil, errors.New("failed to register device")
	}
	return map[string]any{
		"user":       mcpUserSummary(user),
		"registered": true,
		"platform":   platform,
	}, nil
}

func (h *Handler) mcpUnregisterDevice(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		Token string `json:"token"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	token := strings.TrimSpace(args.Token)
	if token == "" {
		return nil, errors.New("validation failed: token is required")
	}
	if len(token) > 4096 {
		return nil, errors.New("validation failed: token is too long")
	}
	if h.pushSubs == nil {
		return nil, errors.New("device registration is unavailable")
	}
	if err := h.pushSubs.DeleteByUserAndEndpoint(ctx, user.ID, fcmDeviceEndpointPrefix+token); err != nil {
		return nil, errors.New("failed to unregister device")
	}
	return map[string]any{
		"user":         mcpUserSummary(user),
		"unregistered": true,
	}, nil
}

// ── User settings ────────────────────────────────────────────────────────

func (h *Handler) mcpSetEinkMode(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if args.Enabled == nil {
		return nil, errors.New("validation failed: enabled is required")
	}
	if err := h.users.SetEinkMode(ctx, user.ID, *args.Enabled); err != nil {
		return nil, errors.New("failed to set e-ink mode")
	}
	return map[string]any{
		"user":      mcpUserSummary(user),
		"eink_mode": *args.Enabled,
	}, nil
}

func (h *Handler) mcpSetLocale(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		Locale string `json:"locale"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	locale := strings.TrimSpace(args.Locale)
	if locale != "" {
		norm := i18n.NormalizeLocale(locale)
		if norm == "" || !i18n.Supported(norm) {
			return nil, fmt.Errorf("validation failed: unsupported locale %q", args.Locale)
		}
		locale = norm
	}
	if err := h.users.SetLocale(ctx, user.ID, locale); err != nil {
		return nil, errors.New("failed to save locale")
	}
	return map[string]any{
		"user":   mcpUserSummary(user),
		"locale": locale,
	}, nil
}

func (h *Handler) mcpUpdateNotificationSettings(r *http.Request, user *ent.User, rawArgs json.RawMessage) (any, error) {
	ctx := r.Context()
	var args struct {
		Channels []struct {
			Channel string `json:"channel"`
			Enabled bool   `json:"enabled"`
			Target  string `json:"target"`
		} `json:"channels"`
		ScopeMode     *string `json:"notification_scope_mode"`
		ScopeGroupIDs *[]int  `json:"notification_scope_group_ids"`
	}
	if err := decodeMCPWriteArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if args.Channels == nil && args.ScopeMode == nil && args.ScopeGroupIDs == nil {
		return nil, errors.New("no settings to update")
	}
	allowed := make(map[string]bool, len(notificationChannelOrder))
	for _, ch := range notificationChannelOrder {
		allowed[ch] = true
	}
	for _, ch := range args.Channels {
		if !allowed[ch.Channel] {
			return nil, fmt.Errorf("validation failed: unknown channel %q", ch.Channel)
		}
	}
	repo := repository.NewUserNotificationChannelRepository(h.client)
	type channelSummary struct {
		Channel string `json:"channel"`
		Enabled bool   `json:"enabled"`
	}
	summary := make([]channelSummary, 0, len(args.Channels))
	for _, ch := range args.Channels {
		target := strings.TrimSpace(ch.Target)
		// Match the settings form: a plain off entry without a target for a
		// target-backed channel leaves the stored row untouched.
		if target == "" && !ch.Enabled && !notificationChannelWithoutTarget(ch.Channel) {
			continue
		}
		if notificationChannelWithoutTarget(ch.Channel) && target != "" {
			return nil, fmt.Errorf("validation failed: channel %q does not take a target", ch.Channel)
		}
		if err := repository.ValidateTarget(ch.Channel, target); err != nil {
			return nil, fmt.Errorf("validation failed: channel %q: %v", ch.Channel, err)
		}
		if _, err := repo.Upsert(ctx, user.ID, ch.Channel, target, ch.Enabled); err != nil {
			return nil, fmt.Errorf("failed to save notification channel %q", ch.Channel)
		}
		summary = append(summary, channelSummary{Channel: ch.Channel, Enabled: ch.Enabled})
	}

	mode := string(user.NotificationScopeMode)
	groupIDs := user.NotificationScopeGroupIds
	if args.ScopeMode != nil {
		mode = strings.TrimSpace(*args.ScopeMode)
		if mode != "all" && mode != "selected" {
			return nil, fmt.Errorf("validation failed: notification_scope_mode must be all or selected (got %q)", *args.ScopeMode)
		}
		if mode == "all" {
			groupIDs = ""
		} else {
			groupIDs = ""
		}
	}
	scopeIDs := []int{}
	if args.ScopeGroupIDs != nil {
		if mode != "selected" {
			return nil, errors.New("validation failed: notification_scope_group_ids requires notification_scope_mode=selected")
		}
		seen := map[int]bool{}
		parts := make([]string, 0, len(*args.ScopeGroupIDs))
		for _, gid := range *args.ScopeGroupIDs {
			if err := mcpRequireID("notification_scope_group_ids", gid); err != nil {
				return nil, errors.New("validation failed: notification_scope_group_ids must contain positive integers")
			}
			if _, err := h.groups.GetByID(ctx, gid); err != nil {
				if ent.IsNotFound(err) {
					return nil, fmt.Errorf("validation failed: group %d not found", gid)
				}
				return nil, errors.New("failed to load group")
			}
			if seen[gid] {
				continue
			}
			seen[gid] = true
			scopeIDs = append(scopeIDs, gid)
			parts = append(parts, strconv.Itoa(gid))
		}
		groupIDs = strings.Join(parts, ",")
	}
	if args.ScopeMode != nil || args.ScopeGroupIDs != nil {
		if err := h.client.User.UpdateOneID(user.ID).
			SetNotificationScopeMode(userpkgNotificationScopeMode(mode)).
			SetNotificationScopeGroupIds(groupIDs).
			Exec(ctx); err != nil {
			return nil, errors.New("failed to save notification scope")
		}
	}
	out := map[string]any{
		"user":                    mcpUserSummary(user),
		"channels":                summary,
		"notification_scope_mode": mode,
	}
	if mode == "selected" {
		out["notification_scope_group_ids"] = scopeIDs
	}
	return out, nil
}

// userpkgNotificationScopeMode is a tiny alias helper so this file does not
// need to spread the ent user enum import across expressions.
func userpkgNotificationScopeMode(mode string) user.NotificationScopeMode {
	return user.NotificationScopeMode(mode)
}
