package store

import "github.com/IEP/workbench/internal/domain"

// Each repository satisfies its domain contract.
var (
	_ domain.UserRepo        = (*UserRepo)(nil)
	_ domain.SessionRepo     = (*SessionRepo)(nil)
	_ domain.TokenRepo       = (*TokenRepo)(nil)
	_ domain.ProviderKeyRepo = (*ProviderKeyRepo)(nil)
	_ domain.WorkspaceRepo   = (*WorkspaceRepo)(nil)
	_ domain.FolderRepo      = (*FolderRepo)(nil)
	_ domain.NotebookRepo    = (*NotebookRepo)(nil)
	_ domain.CellRepo        = (*CellRepo)(nil)
	_ domain.RevisionRepo    = (*RevisionRepo)(nil)
	_ domain.DataSourceRepo  = (*DataSourceRepo)(nil)
	_ domain.ImportDraftRepo = (*ImportDraftRepo)(nil)
	_ domain.ConnectionRepo  = (*ConnectionRepo)(nil)
	_ domain.AnalysisRepo    = (*AnalysisRepo)(nil)
	_ domain.AIThreadRepo    = (*AIThreadRepo)(nil)
	_ domain.CubeRepo        = (*CubeRepo)(nil)
	_ domain.TableNoteRepo   = (*TableNoteRepo)(nil)
	_ domain.MacroNoteRepo   = (*MacroNoteRepo)(nil)
	_ domain.ReferenceRepo   = (*ReferenceRepo)(nil)
	_ domain.EntityRepo      = (*EntityRepo)(nil)
)
