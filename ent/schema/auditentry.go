package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type AuditEntry struct {
	ent.Schema
}

func (AuditEntry) Fields() []ent.Field {
	return []ent.Field{
		field.Time("created_at"),
		// Actor snapshot. actor_username/target/source_ip are kept for
		// backward compatibility with existing rows and callers.
		field.String("actor_username").NotEmpty(),
		field.Int("actor_user_id").Optional().Default(0),
		field.String("actor_type").Optional().Default(""),
		field.String("actor_role").Optional().Default(""),
		field.String("auth_method").Optional().Default(""),
		field.String("action").NotEmpty(),
		field.String("target").NotEmpty().Default(""),
		field.String("target_type").Optional().Default(""),
		field.String("target_id").Optional().Default(""),
		field.String("source_ip").Optional().Default(""),
		field.String("user_agent").Optional().Default(""),
		field.String("outcome").Optional().Default("success"),
		field.String("summary").Optional().Default(""),
		field.Text("metadata").Optional().Default(""),
	}
}

func (AuditEntry) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("created_at"),
		index.Fields("action"),
		index.Fields("actor_username"),
		index.Fields("actor_user_id"),
		index.Fields("target_type", "target_id"),
		index.Fields("source_ip"),
	}
}

func (AuditEntry) Edges() []ent.Edge {
	return nil
}
