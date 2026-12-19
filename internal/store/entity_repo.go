package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/store/sqlcdb"
)

// EntityRepo implements domain.EntityRepo: the entity registry in SQLite.
type EntityRepo struct{ db *DB }

var _ domain.EntityRepo = (*EntityRepo)(nil)

// NewEntityRepo returns the repository on db.
func NewEntityRepo(db *DB) *EntityRepo { return &EntityRepo{db: db} }

func (r *EntityRepo) Registry(ctx context.Context, workspaceID int64) (entities.EntityRegistry, error) {
	var out entities.EntityRegistry
	c := r.db.conn(ctx)
	es, err := queries.ListEntities(ctx, c, workspaceID)
	if out.Entities, err = all(es, err, func(e sqlcdb.Entity) entities.Entity {
		return entities.Entity{Code: e.Code, Name: e.Name, Kind: entities.EntityKind(e.Kind)}
	}); err != nil {
		return out, err
	}
	as, err := queries.ListEntityAliases(ctx, c, workspaceID)
	if out.Aliases, err = all(as, err, func(a sqlcdb.EntityAlias) entities.EntityAlias {
		return entities.EntityAlias{Code: a.Code, Alias: a.Alias, Source: a.Source}
	}); err != nil {
		return out, err
	}
	gs, err := queries.ListEntityGroups(ctx, c, workspaceID)
	if out.Groups, err = all(gs, err, func(g sqlcdb.EntityGroup) entities.EntityGroup {
		return entities.EntityGroup{Name: g.Name, Title: g.Title}
	}); err != nil {
		return out, err
	}
	ms, err := queries.ListGroupMembers(ctx, c, workspaceID)
	if out.Members, err = all(ms, err, func(m sqlcdb.GroupMember) entities.GroupMember {
		return entities.GroupMember{Group: m.GroupName, Code: m.Code, From: m.FromYear, To: m.ToYear}
	}); err != nil {
		return out, err
	}
	out.Revision, err = r.Revision(ctx, workspaceID)
	return out, err
}

func (r *EntityRepo) Revision(ctx context.Context, workspaceID int64) (int64, error) {
	n, err := queries.GetEntityRegistryRevision(ctx, r.db.conn(ctx), workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return n, err
}

func (r *EntityRepo) PutEntity(ctx context.Context, workspaceID int64, e entities.Entity) error {
	return queries.PutEntity(ctx, r.db.conn(ctx), sqlcdb.PutEntityParams{WorkspaceID: workspaceID, Code: e.Code, Name: e.Name, Kind: string(e.Kind)})
}

func (r *EntityRepo) DeleteEntity(ctx context.Context, workspaceID int64, code string) (bool, error) {
	n, err := queries.DeleteEntity(ctx, r.db.conn(ctx), sqlcdb.DeleteEntityParams{WorkspaceID: workspaceID, Code: code})
	return n > 0, err
}

func (r *EntityRepo) AddAlias(ctx context.Context, workspaceID int64, a entities.EntityAlias) error {
	return queries.AddEntityAlias(ctx, r.db.conn(ctx), sqlcdb.AddEntityAliasParams{
		WorkspaceID: workspaceID, Code: a.Code, Alias: a.Alias, AliasKey: entities.AliasKey(a.Alias), Source: a.Source,
	})
}

func (r *EntityRepo) DeleteAlias(ctx context.Context, workspaceID int64, alias string, source null.String) (bool, error) {
	n, err := queries.DeleteEntityAlias(ctx, r.db.conn(ctx), sqlcdb.DeleteEntityAliasParams{
		WorkspaceID: workspaceID, AliasKey: entities.AliasKey(alias), Source: source,
	})
	return n > 0, err
}

func (r *EntityRepo) PutGroup(ctx context.Context, workspaceID int64, g entities.EntityGroup) error {
	return queries.PutEntityGroup(ctx, r.db.conn(ctx), sqlcdb.PutEntityGroupParams{WorkspaceID: workspaceID, Name: g.Name, Title: g.Title})
}

func (r *EntityRepo) DeleteGroup(ctx context.Context, workspaceID int64, name string) (bool, error) {
	n, err := queries.DeleteEntityGroup(ctx, r.db.conn(ctx), sqlcdb.DeleteEntityGroupParams{WorkspaceID: workspaceID, Name: name})
	return n > 0, err
}

func (r *EntityRepo) AddMember(ctx context.Context, workspaceID int64, m entities.GroupMember) error {
	return queries.AddGroupMember(ctx, r.db.conn(ctx), sqlcdb.AddGroupMemberParams{
		WorkspaceID: workspaceID, GroupName: m.Group, Code: m.Code, FromYear: m.From, ToYear: m.To,
	})
}

func (r *EntityRepo) DeleteMember(ctx context.Context, workspaceID int64, group, code string) (int64, error) {
	return queries.DeleteGroupMember(ctx, r.db.conn(ctx), sqlcdb.DeleteGroupMemberParams{WorkspaceID: workspaceID, GroupName: group, Code: code})
}
