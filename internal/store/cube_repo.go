package store

import (
	"context"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/store/sqlcdb"
)

// CubeRepo implements domain.CubeRepo: cubes (semantic models) in SQLite.
type CubeRepo struct{ db *DB }

// NewCubeRepo returns the repository on db.
func NewCubeRepo(db *DB) *CubeRepo { return &CubeRepo{db: db} }

func toCube(r sqlcdb.Cube) entities.Cube {
	return entities.Cube{
		ID: r.ID, WorkspaceID: r.WorkspaceID, Name: r.Name, YAML: r.Yaml, DependsOn: decodeStrings(r.DependsOn),
		BuildError: r.BuildError, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func (r *CubeRepo) SetBuildError(ctx context.Context, id int64, msg null.String) error {
	return queries.SetCubeBuildError(ctx, r.db.conn(ctx), sqlcdb.SetCubeBuildErrorParams{BuildError: msg, ID: id})
}

func (r *CubeRepo) Get(ctx context.Context, workspaceID, id int64) (entities.Cube, error) {
	row, err := queries.GetCube(ctx, r.db.conn(ctx), sqlcdb.GetCubeParams{WorkspaceID: workspaceID, ID: id})
	return one(row, err, toCube)
}

func (r *CubeRepo) ByName(ctx context.Context, workspaceID int64, name string) (entities.Cube, error) {
	row, err := queries.GetCubeByName(ctx, r.db.conn(ctx), sqlcdb.GetCubeByNameParams{WorkspaceID: workspaceID, Name: name})
	return one(row, err, toCube)
}

func (r *CubeRepo) List(ctx context.Context, workspaceID int64) ([]entities.Cube, error) {
	rows, err := queries.ListCubes(ctx, r.db.conn(ctx), workspaceID)
	return all(rows, err, toCube)
}

func (r *CubeRepo) Create(ctx context.Context, c entities.Cube) (int64, error) {
	return queries.CreateCube(ctx, r.db.conn(ctx), sqlcdb.CreateCubeParams{
		WorkspaceID: c.WorkspaceID, Name: c.Name, Yaml: c.YAML, DependsOn: encodeStrings(c.DependsOn),
		CreatedBy: c.CreatedBy, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	})
}

func (r *CubeRepo) Update(ctx context.Context, c entities.Cube) error {
	return queries.UpdateCube(ctx, r.db.conn(ctx), sqlcdb.UpdateCubeParams{
		Yaml: c.YAML, DependsOn: encodeStrings(c.DependsOn), UpdatedAt: c.UpdatedAt, ID: c.ID,
	})
}

func (r *CubeRepo) Delete(ctx context.Context, id int64) error {
	return queries.DeleteCube(ctx, r.db.conn(ctx), id)
}

func (r *CubeRepo) Cells(ctx context.Context, workspaceID int64) ([]entities.CubeCell, error) {
	rows, err := queries.ListCubeCells(ctx, r.db.conn(ctx), workspaceID)
	return all(rows, err, func(r sqlcdb.ListCubeCellsRow) entities.CubeCell {
		return entities.CubeCell{ID: r.ID, NotebookID: r.NotebookID, NotebookTitle: r.NotebookTitle, Content: r.Content}
	})
}
