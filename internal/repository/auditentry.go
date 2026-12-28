package repository

import (
	"context"
	"time"

	"github.com/datey/datey/ent"
	"github.com/datey/datey/ent/auditentry"
)

type AuditEntryRepository struct {
	client *ent.Client
}

func NewAuditEntryRepository(client *ent.Client) *AuditEntryRepository {
	return &AuditEntryRepository{client: client}
}

func (r *AuditEntryRepository) Append(ctx context.Context, e *ent.AuditEntry) (*ent.AuditEntry, error) {
	c := r.client.AuditEntry.Create().
		SetCreatedAt(e.CreatedAt).
		SetActorUsername(e.ActorUsername).
		SetAction(e.Action).
		SetTarget(e.Target).
		SetSourceIP(e.SourceIP).
		SetActorUserID(e.ActorUserID).
		SetActorType(e.ActorType).
		SetActorRole(e.ActorRole).
		SetAuthMethod(e.AuthMethod).
		SetTargetType(e.TargetType).
		SetTargetID(e.TargetID).
		SetUserAgent(e.UserAgent).
		SetOutcome(e.Outcome).
		SetSummary(e.Summary).
		SetMetadata(e.Metadata)
	return c.Save(ctx)
}

type AuditFilter struct {
	Actor      string
	ActorID    int
	Action     string
	TargetType string
	TargetID   string
	SourceIP   string
	Outcome    string
	From       *time.Time
	To         *time.Time
	Limit      int
	Offset     int
}

func (f AuditFilter) apply(q *ent.AuditEntryQuery) *ent.AuditEntryQuery {
	if f.Actor != "" {
		q = q.Where(auditentry.ActorUsernameEQ(f.Actor))
	}
	if f.ActorID > 0 {
		q = q.Where(auditentry.ActorUserIDEQ(f.ActorID))
	}
	if f.Action != "" {
		q = q.Where(auditentry.ActionEQ(f.Action))
	}
	if f.TargetType != "" {
		q = q.Where(auditentry.TargetTypeEQ(f.TargetType))
	}
	if f.TargetID != "" {
		q = q.Where(auditentry.TargetIDEQ(f.TargetID))
	}
	if f.SourceIP != "" {
		q = q.Where(auditentry.SourceIPEQ(f.SourceIP))
	}
	if f.Outcome != "" {
		q = q.Where(auditentry.OutcomeEQ(f.Outcome))
	}
	if f.From != nil {
		q = q.Where(auditentry.CreatedAtGTE(*f.From))
	}
	if f.To != nil {
		q = q.Where(auditentry.CreatedAtLTE(*f.To))
	}
	return q
}

func (r *AuditEntryRepository) List(ctx context.Context, f AuditFilter) ([]*ent.AuditEntry, error) {
	q := f.apply(r.client.AuditEntry.Query())
	q = q.Order(ent.Desc(auditentry.FieldCreatedAt), ent.Desc(auditentry.FieldID))
	if f.Limit > 0 {
		q = q.Limit(f.Limit).Offset(f.Offset)
	} else if f.Offset > 0 {
		q = q.Offset(f.Offset)
	}
	return q.All(ctx)
}

func (r *AuditEntryRepository) Count(ctx context.Context, f AuditFilter) (int, error) {
	return f.apply(r.client.AuditEntry.Query()).Count(ctx)
}

func (r *AuditEntryRepository) PruneToCap(ctx context.Context, cap int) (int, error) {
	if cap < 1 {
		return 0, nil
	}
	total, err := r.client.AuditEntry.Query().Count(ctx)
	if err != nil {
		return 0, err
	}
	if total <= cap {
		return 0, nil
	}
	toDelete := total - cap
	olds, err := r.client.AuditEntry.Query().Order(ent.Asc(auditentry.FieldCreatedAt), ent.Asc(auditentry.FieldID)).Limit(toDelete).All(ctx)
	if err != nil {
		return 0, err
	}
	for _, e := range olds {
		if err := r.client.AuditEntry.DeleteOneID(e.ID).Exec(ctx); err != nil {
			return 0, err
		}
	}
	return toDelete, nil
}
