package store

import (
	"context"

	"go.uber.org/fx"

	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/tx"
)

// Module provides the metadata database, its transaction runner and every repository as its domain
// interface.
var Module = fx.Module("store",
	fx.Provide(
		newDB,
		func(db *DB) tx.Runner { return db.Tx() },
		fx.Annotate(NewUserRepo, fx.As(new(domain.UserRepo))),
		fx.Annotate(NewSessionRepo, fx.As(new(domain.SessionRepo))),
		fx.Annotate(NewTokenRepo, fx.As(new(domain.TokenRepo))),
		fx.Annotate(NewProviderKeyRepo, fx.As(new(domain.ProviderKeyRepo))),
		fx.Annotate(NewWorkspaceRepo, fx.As(new(domain.WorkspaceRepo))),
		fx.Annotate(NewFolderRepo, fx.As(new(domain.FolderRepo))),
		fx.Annotate(NewNotebookRepo, fx.As(new(domain.NotebookRepo))),
		fx.Annotate(NewCellRepo, fx.As(new(domain.CellRepo))),
		fx.Annotate(NewRevisionRepo, fx.As(new(domain.RevisionRepo))),
		fx.Annotate(NewDataSourceRepo, fx.As(new(domain.DataSourceRepo))),
		fx.Annotate(NewImportDraftRepo, fx.As(new(domain.ImportDraftRepo))),
		fx.Annotate(NewConnectionRepo, fx.As(new(domain.ConnectionRepo))),
		fx.Annotate(NewAnalysisRepo, fx.As(new(domain.AnalysisRepo))),
		fx.Annotate(NewAIThreadRepo, fx.As(new(domain.AIThreadRepo))),
		fx.Annotate(NewCubeRepo, fx.As(new(domain.CubeRepo))),
		fx.Annotate(NewTableNoteRepo, fx.As(new(domain.TableNoteRepo))),
		fx.Annotate(NewMacroNoteRepo, fx.As(new(domain.MacroNoteRepo))),
		fx.Annotate(NewReferenceRepo, fx.As(new(domain.ReferenceRepo))),
		fx.Annotate(NewEntityRepo, fx.As(new(domain.EntityRepo))),
		fx.Annotate(NewCheckRepo, fx.As(new(domain.CheckRepo))),
		fx.Annotate(NewSearchIndex, fx.As(new(domain.SearchIndex))),
	),
)

// newDB opens the database at start-up and closes it at shutdown.
func newDB(lc fx.Lifecycle, cfg *config.Config) (*DB, error) {
	db, err := Open(context.Background(), cfg.DatabasePath)
	if err != nil {
		return nil, err
	}
	lc.Append(fx.StopHook(db.Close))
	return db, nil
}
