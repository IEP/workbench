package analysis

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/query"
	"github.com/IEP/workbench/internal/tx"
	"github.com/IEP/workbench/internal/workspace"
)

// Service manages named analyses: a SELECT saved as a view, a table or (with placeholders) a table
// macro in the workspace database, so other SQL can use it by name. Dependencies come from DuckDB's
// parse tree (Dependencies) and are stored for lineage, loop checks and the rename/delete guards
// (DuckDB lets a rename or drop silently break dependent views).
type Service struct {
	engine   *duck.Engine
	cfg      *config.Config
	deps     *Dependencies
	catalog  *Catalog
	tx       tx.Runner
	analyses domain.AnalysisRepo
	sources  domain.DataSourceRepo
	cells    domain.CellRepo
	locks    *workspace.TableLocks
	cellRead atomic.Pointer[CellReads]
}

// CellReads finds the earlier notebook cells SQL reads by name when it is a cell's text (notebook.Chains).
type CellReads interface {
	Reads(ctx context.Context, access entities.WorkspaceAccess, cellID int64, sql string) ([]string, error)
}

// UseCells has analyses made from a cell refuse SQL that reads other cells. Call it while the app is
// assembled.
func (s *Service) UseCells(c CellReads) { s.cellRead.Store(&c) }

// requireStandalone refuses sql, the text of notebook cell cellID, when there it reads cells above it:
// saved as an analysis those names would be tables, or nothing, and the analysis would silently differ
// from the cell.
func (s *Service) requireStandalone(ctx context.Context, access entities.WorkspaceAccess, cellID int64, sql string) error {
	c := s.cellRead.Load()
	if c == nil {
		return nil
	}
	reads, err := (*c).Reads(ctx, access, cellID, sql)
	if err != nil || len(reads) == 0 {
		return err
	}
	return apperr.Invalid("This SQL reads %s of its notebook, which an analysis can't: an analysis reads tables only. "+
		"Put what it reads in its WITH first, or save those cells as analyses", strings.Join(reads, " and "))
}

// NewService is the analysis service; table rebuilds are serialized per table through locks, and take
// at most the engine's job time limit (cfg.DuckDB.MaxExecutionTimeSeconds).
func NewService(engine *duck.Engine, cfg *config.Config, deps *Dependencies, catalog *Catalog, tx tx.Runner,
	analyses domain.AnalysisRepo, sources domain.DataSourceRepo, cells domain.CellRepo, locks *workspace.TableLocks,
) *Service {
	return &Service{
		engine: engine, cfg: cfg, deps: deps, catalog: catalog, tx: tx, analyses: analyses, sources: sources,
		cells: cells, locks: locks,
	}
}

// NewAnalysis is an analysis to create.
type NewAnalysis struct {
	Name string
	// May be empty when CellID is set: the cell's SQL is used.
	SQL string
	// "" means view.
	Materialization entities.Materialization
	// The notebook cell it comes from, linked to it.
	CellID null.Int
	// Set by the cube service only: the analysis is that cube's pre-aggregation.
	CubeID null.Int
}

// Saved is a created or updated analysis with warnings: each deprecated analysis it reads and, after
// an update, each dependent analysis that stopped working.
type Saved struct {
	Analysis entities.Analysis
	Warnings []string
}

// List is every analysis of the caller's workspace.
func (s *Service) List(ctx context.Context, access entities.WorkspaceAccess) ([]entities.Analysis, error) {
	return s.analyses.List(ctx, access.WorkspaceID())
}

// Get is an analysis of the caller's workspace, or a not-found error.
func (s *Service) Get(ctx context.Context, access entities.WorkspaceAccess, id int64) (entities.Analysis, error) {
	a, err := s.analyses.Get(ctx, access.WorkspaceID(), id)
	if errors.Is(err, entities.ErrNotFound) {
		return a, apperr.NotFound("Analysis not found")
	}
	return a, err
}

// FindByName is the analysis called name; ok is false when there's none.
func (s *Service) FindByName(ctx context.Context, access entities.WorkspaceAccess, name string) (a entities.Analysis, ok bool, err error) {
	a, err = s.analyses.ByName(ctx, access.WorkspaceID(), name)
	if errors.Is(err, entities.ErrNotFound) {
		return a, false, nil
	}
	return a, err == nil, err
}

// ByName is the analysis called name, or not found.
func (s *Service) ByName(ctx context.Context, access entities.WorkspaceAccess, name string) (entities.Analysis, error) {
	a, ok, err := s.FindByName(ctx, access, strings.TrimSpace(name))
	if err == nil && !ok {
		err = apperr.NotFound("No analysis named '%s'", name)
	}
	return a, err
}

// LinkedCell is the notebook cell linked to the analysis; ok is false when there's none.
func (s *Service) LinkedCell(ctx context.Context, analysisID int64) (c entities.Cell, ok bool, err error) {
	cs, err := s.cells.ByAnalysis(ctx, analysisID)
	if err != nil || len(cs) == 0 {
		return entities.Cell{}, false, err
	}
	return cs[0], true, nil
}

// Create saves SQL (or the SQL of in.CellID's cell) as a view or table under a new name, after
// checking it reads only this workspace and makes no dependency loop. The cell, if any, is linked to it.
// Reading a deprecated analysis is allowed, with a warning.
func (s *Service) Create(ctx context.Context, access entities.WorkspaceAccess, in NewAnalysis) (Saved, error) {
	a, err := s.create(ctx, access, in)
	if err != nil {
		return Saved{}, err
	}
	warnings, err := s.deprecatedReads(ctx, access, a.DependsOn)
	return Saved{Analysis: a, Warnings: warnings}, err
}

func (s *Service) create(ctx context.Context, access entities.WorkspaceAccess, in NewAnalysis) (entities.Analysis, error) {
	if err := requireEditor(access); err != nil {
		return entities.Analysis{}, err
	}
	name, err := s.catalog.RequireNewName(ctx, access, in.Name)
	if err != nil {
		return entities.Analysis{}, err
	}
	mat, err := materialization(in.Materialization)
	if err != nil {
		return entities.Analysis{}, err
	}
	raw := in.SQL
	if in.CellID.Valid {
		c, err := s.cells.InWorkspace(ctx, access.WorkspaceID(), in.CellID.Int64)
		if errors.Is(err, entities.ErrNotFound) {
			return entities.Analysis{}, apperr.NotFound("Cell not found")
		} else if err != nil {
			return entities.Analysis{}, err
		}
		if strings.TrimSpace(raw) == "" {
			raw = c.Content
		}
	}
	sql, err := requireSQL(raw)
	if err != nil {
		return entities.Analysis{}, err
	}
	if in.CellID.Valid {
		if err := s.requireStandalone(ctx, access, in.CellID.Int64, raw); err != nil {
			return entities.Analysis{}, err
		}
	}
	if err := checkParams(sql, mat); err != nil {
		return entities.Analysis{}, err
	}
	found, err := s.deps.Of(ctx, access, sql)
	if err != nil {
		return entities.Analysis{}, err
	}
	if err := s.rejectLoop(ctx, access, name, found.Tables); err != nil {
		return entities.Analysis{}, err
	}

	engine := engineFor(sql, mat)
	// One statement: an interrupted build leaves nothing behind.
	if err := s.ddl(ctx, access, sql, engine == EngineTable, func(ctx context.Context, ses *duck.Session) error {
		return exec(ctx, ses, createSQL(engine, name, sql, false))
	}); err != nil {
		return entities.Analysis{}, err
	}
	// The object exists now: record it even if the caller has gone.
	ctx = context.WithoutCancel(ctx)
	now := entities.Now()
	a := entities.Analysis{
		WorkspaceID: access.WorkspaceID(), Name: name, SQL: sql, Materialization: mat, DependsOn: found.Tables,
		External: found.Functions, CreatedBy: null.IntFrom(access.UserID), CreatedAt: now, UpdatedAt: now,
		CubeID: in.CubeID,
	}
	if mat == entities.MaterializeTable {
		a.RefreshedAt = null.TimeFrom(now)
	}
	err = s.tx.Execute(ctx, func(ctx context.Context) error {
		id, err := s.analyses.Create(ctx, a)
		if err != nil {
			return err
		}
		a.ID = id
		if in.CellID.Valid {
			return s.cells.SetAnalysis(ctx, in.CellID.Int64, null.IntFrom(id))
		}
		return nil
	})
	if err != nil {
		s.drop(ctx, access, engine, name)
		return entities.Analysis{}, err
	}
	return s.Get(ctx, access, a.ID)
}

// Update changes the SQL (unset: unchanged) and/or materialization (""; unchanged). Views are replaced
// in place; tables are rebuilt and swapped. One rebuild per table at a time.
func (s *Service) Update(ctx context.Context, access entities.WorkspaceAccess, id int64, sql null.String, mat entities.Materialization) (Saved, error) {
	return s.change(ctx, access, id, sql, mat, false)
}

// UpdateFromCell is Update with SQL from notebook cell cellID (its editor text), refused when there it
// reads other cells.
func (s *Service) UpdateFromCell(ctx context.Context, access entities.WorkspaceAccess, id, cellID int64, sql string, mat entities.Materialization) (Saved, error) {
	if err := requireEditor(access); err != nil {
		return Saved{}, err
	}
	if err := s.requireStandalone(ctx, access, cellID, sql); err != nil {
		return Saved{}, err
	}
	return s.change(ctx, access, id, null.StringFrom(sql), mat, false)
}

// UpdateOwned rebuilds a cube's pre-aggregation with new SQL: only the cube service, reconciling the
// cube's YAML, may.
func (s *Service) UpdateOwned(ctx context.Context, access entities.WorkspaceAccess, id int64, sql string) (Saved, error) {
	return s.change(ctx, access, id, null.StringFrom(sql), entities.MaterializeTable, true)
}

// errOwned refuses changing a cube's pre-aggregation directly.
func errOwned(name string) error {
	return apperr.Conflict("'%s' is a cube's pre-aggregation: change the cube's YAML instead", name)
}

func (s *Service) change(ctx context.Context, access entities.WorkspaceAccess, id int64, sql null.String, mat entities.Materialization, owned bool) (Saved, error) {
	if err := requireEditor(access); err != nil {
		return Saved{}, err
	}
	a, err := s.Get(ctx, access, id)
	if err != nil {
		return Saved{}, err
	}
	if a.CubeID.Valid && !owned {
		return Saved{}, errOwned(a.Name)
	}
	release, err := s.locks.Acquire(access.WorkspaceID(), a.Name)
	if err != nil {
		return Saved{}, err
	}
	defer release()
	return s.update(ctx, access, a, sql, mat)
}

func (s *Service) update(ctx context.Context, access entities.WorkspaceAccess, a entities.Analysis, rawSQL null.String, rawMat entities.Materialization) (Saved, error) {
	// If the view was dropped outside the workbench and an import took the name, never swap over its
	// data.
	if _, err := s.sources.ByTable(ctx, access.WorkspaceID(), a.Name); err == nil {
		return Saved{}, apperr.Conflict("'%s' is now an imported table; delete this analysis and save it under another name", a.Name)
	} else if !errors.Is(err, entities.ErrNotFound) {
		return Saved{}, err
	}
	sql := a.SQL
	if rawSQL.Valid {
		var err error
		if sql, err = requireSQL(rawSQL.String); err != nil {
			return Saved{}, err
		}
	}
	mat := a.Materialization
	if rawMat != "" {
		var err error
		if mat, err = materialization(rawMat); err != nil {
			return Saved{}, err
		}
	}
	if err := checkParams(sql, mat); err != nil {
		return Saved{}, err
	}
	found, err := s.deps.Of(ctx, access, sql)
	if err != nil {
		return Saved{}, err
	}
	if err := s.rejectLoop(ctx, access, a.Name, found.Tables); err != nil {
		return Saved{}, err
	}

	old, err := s.catalog.Engine(ctx, access, a.Name)
	if err != nil {
		return Saved{}, err
	}
	neu := engineFor(sql, mat)
	// Views and macros are replaced in place when they stay what they are (never OR REPLACE over
	// another kind: a view would silently replace a table's data); anything else is built and swapped
	// in one transaction.
	if err := s.ddl(ctx, access, sql, neu == EngineTable, func(ctx context.Context, ses *duck.Session) error {
		return rebuild(ctx, ses, a.Name, old, neu, sql)
	}); err != nil {
		return Saved{}, err
	}
	// Swapped in: the bookkeeping finishes even if the caller goes away.
	ctx = context.WithoutCancel(ctx)

	var saved entities.Analysis
	err = s.tx.Execute(ctx, func(ctx context.Context) error {
		x, err := s.analyses.Get(ctx, access.WorkspaceID(), a.ID)
		if err != nil {
			return err
		}
		// Certification vouches for the SQL that was reviewed; a refresh re-runs that same SQL.
		if sql != x.SQL && x.Trust.Status == entities.StatusCertified {
			x.Trust = entities.Trust{}
		}
		x.SQL, x.Materialization, x.DependsOn, x.External = sql, mat, found.Tables, found.Functions
		x.UpdatedAt = entities.Now()
		if mat == entities.MaterializeTable {
			x.RefreshedAt = null.TimeFrom(x.UpdatedAt)
		}
		saved = x
		return s.analyses.Update(ctx, x)
	})
	if err != nil {
		return Saved{}, err
	}
	warnings, err := s.deprecatedReads(ctx, access, saved.DependsOn)
	if err != nil {
		return Saved{}, err
	}
	broken, err := s.checkDependents(ctx, access, a.Name)
	if err != nil {
		return Saved{}, err
	}
	return Saved{Analysis: saved, Warnings: append(warnings, broken...)}, nil
}

// SetStatus certifies or deprecates an analysis, or clears its status (StatusNone). Owners only: a
// certification anyone could give would vouch for nothing. A cube's pre-aggregation follows its cube
// and takes no status of its own.
func (s *Service) SetStatus(ctx context.Context, access entities.WorkspaceAccess, id int64, status entities.AnalysisStatus, note string) (entities.Analysis, error) {
	if !access.Role.AtLeast(entities.RoleOwner) {
		return entities.Analysis{}, apperr.Forbidden("Only owners can certify or deprecate analyses")
	}
	switch status {
	case entities.StatusNone, entities.StatusCertified, entities.StatusDeprecated:
	default:
		return entities.Analysis{}, apperr.Invalid("status must be certified, deprecated or none")
	}
	note = strings.TrimSpace(note)
	if len([]rune(note)) > maxStatusNote {
		return entities.Analysis{}, apperr.Invalid("Keep the note under %d characters", maxStatusNote)
	}
	if status == entities.StatusNone && note != "" {
		return entities.Analysis{}, apperr.Invalid("A note goes with a status; give certified or deprecated")
	}
	var saved entities.Analysis
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		a, err := s.analyses.Get(ctx, access.WorkspaceID(), id)
		if errors.Is(err, entities.ErrNotFound) {
			return apperr.NotFound("Analysis not found")
		} else if err != nil {
			return err
		}
		if a.CubeID.Valid {
			return errOwned(a.Name)
		}
		a.Trust = entities.Trust{}
		if status != entities.StatusNone {
			a.Trust = entities.Trust{
				Status: status, Note: null.NewString(note, note != ""), By: null.IntFrom(access.UserID),
				At: null.TimeFrom(entities.Now()),
			}
		}
		saved = a
		return s.analyses.Update(ctx, a)
	})
	return saved, err
}

// maxStatusNote bounds a status note, in characters.
const maxStatusNote = 500

// deprecatedReads warns about each deprecated analysis that dependsOn names, with its note.
func (s *Service) deprecatedReads(ctx context.Context, access entities.WorkspaceAccess, dependsOn []string) ([]string, error) {
	all, err := s.List(ctx, access)
	if err != nil {
		return nil, err
	}
	return DeprecatedReads(all, dependsOn), nil
}

// DeprecatedReads warns about each analysis of all that is deprecated and that dependsOn names
// (any case), in dependsOn's order.
func DeprecatedReads(all []entities.Analysis, dependsOn []string) []string {
	warnings := []string{}
	for _, d := range dependsOn {
		a, ok := findAnalysis(all, d)
		if !ok || a.Trust.Status != entities.StatusDeprecated {
			continue
		}
		w := "'" + a.Name + "' is deprecated"
		if a.Trust.Note.Valid {
			w += ": " + a.Trust.Note.String
		}
		warnings = append(warnings, w)
	}
	return warnings
}

// Refresh re-runs a table analysis and swaps the result in atomically. Views are always current.
func (s *Service) Refresh(ctx context.Context, access entities.WorkspaceAccess, id int64) (entities.Analysis, error) {
	a, err := s.Get(ctx, access, id)
	if err != nil {
		return a, err
	}
	if a.Materialization != entities.MaterializeTable {
		return a, apperr.Invalid("Views are always current; there is nothing to refresh.")
	}
	// A rebuild from its own SQL: allowed for cube pre-aggregations too.
	saved, err := s.change(ctx, access, id, null.StringFrom(a.SQL), entities.MaterializeTable, true)
	return saved.Analysis, err
}

// Rename renames the analysis. Refused while other analyses use it: DuckDB would accept the rename
// and leave them broken, and the workbench doesn't rewrite SQL.
func (s *Service) Rename(ctx context.Context, access entities.WorkspaceAccess, id int64, newName string) (entities.Analysis, error) {
	if err := requireEditor(access); err != nil {
		return entities.Analysis{}, err
	}
	a, err := s.Get(ctx, access, id)
	if err != nil {
		return a, err
	}
	if a.CubeID.Valid {
		return a, errOwned(a.Name)
	}
	name, err := s.catalog.RequireNewName(ctx, access, newName)
	if err != nil {
		return a, err
	}
	users, err := s.catalog.Dependents(ctx, access, a.Name)
	if err != nil {
		return a, err
	}
	if len(users) > 0 {
		verb := "uses"
		if len(users) > 1 {
			verb = "use"
		}
		return a, apperr.Conflict("Can't rename '%s': %s %s it. Change their SQL first.", a.Name, strings.Join(users, ", "), verb)
	}
	engine, err := s.catalog.Engine(ctx, access, a.Name)
	if err != nil {
		return a, err
	}
	if engine == "" {
		return a, apperr.NotFound("No table named '%s'", a.Name)
	}
	if err := s.ddl(ctx, access, "", false, func(ctx context.Context, ses *duck.Session) error {
		return atomically(ctx, ses, renameSQL(engine, a.Name, name, a.SQL)...)
	}); err != nil {
		return a, err
	}
	ctx = context.WithoutCancel(ctx)
	var saved entities.Analysis
	err = s.tx.Execute(ctx, func(ctx context.Context) error {
		x, err := s.analyses.Get(ctx, access.WorkspaceID(), id)
		if err != nil {
			return err
		}
		x.Name, x.UpdatedAt = name, entities.Now()
		saved = x
		if err := s.analyses.Update(ctx, x); err != nil {
			return err
		}
		// Any notes still on the new name are stale; the renamed analysis's notes replace them.
		if err := s.catalog.notes.DeleteTable(ctx, access.WorkspaceID(), name); err != nil {
			return err
		}
		if err := s.catalog.notes.Rename(ctx, access.WorkspaceID(), a.Name, name); err != nil {
			return err
		}
		return s.catalog.renameTracked(ctx, access.WorkspaceID(), a.Name, name)
	})
	return saved, err
}

// rejectLoop refuses SQL that would make name depend on itself through the stored analysis graph.
func (s *Service) rejectLoop(ctx context.Context, access entities.WorkspaceAccess, name string, direct []string) error {
	all, err := s.List(ctx, access)
	if err != nil {
		return err
	}
	graph := make(map[string][]string, len(all))
	for _, x := range all {
		graph[x.Name] = x.DependsOn
	}
	if path := findLoop(graph, name, direct); path != nil {
		return apperr.Invalid("This would make a loop: %s", strings.Join(path, " → "))
	}
	return nil
}

// findLoop is the shortest path from name through its direct dependencies back to name, or nil.
func findLoop(graph map[string][]string, name string, direct []string) []string {
	var queue [][]string
	for _, d := range direct {
		queue = append(queue, []string{name, d})
	}
	seen := map[string]bool{}
	for len(queue) > 0 {
		path := queue[0]
		queue = queue[1:]
		last := path[len(path)-1]
		if last == name {
			return path
		}
		if seen[last] {
			continue
		}
		seen[last] = true
		for _, next := range graph[last] {
			queue = append(queue, append(slices.Clone(path), next))
		}
	}
	return nil
}

// checkDependents re-validates the analyses that use name; returns a warning for each that no longer
// works.
func (s *Service) checkDependents(ctx context.Context, access entities.WorkspaceAccess, name string) ([]string, error) {
	all, err := s.List(ctx, access)
	if err != nil {
		return nil, err
	}
	warnings := []string{}
	for _, x := range all {
		if !slices.Contains(x.DependsOn, name) {
			continue
		}
		if _, err := s.deps.Of(ctx, access, x.SQL); err != nil {
			e, ok := apperr.As(err)
			if !ok {
				return nil, err
			}
			warnings = append(warnings, "'"+x.Name+"' no longer works: "+strings.TrimPrefix(e.Msg, notAnalysis))
		}
	}
	return warnings, nil
}

// materialization is m checked and lowercased; empty means view.
func materialization(m entities.Materialization) (entities.Materialization, error) {
	switch entities.Materialization(strings.ToLower(strings.TrimSpace(string(m)))) {
	case "", entities.MaterializeView:
		return entities.MaterializeView, nil
	case entities.MaterializeTable:
		return entities.MaterializeTable, nil
	}
	return "", apperr.Invalid("materialization must be view or table")
}

// checkParams: a view with placeholders becomes a table macro, read as name(value, …) with the values
// in order of first use. A table analysis has no values to build or refresh with, so it can't have any.
func checkParams(sql string, mat entities.Materialization) error {
	names := query.Names(sql)
	if len(names) == 0 || mat != entities.MaterializeTable {
		return nil
	}
	return apperr.Invalid("A table analysis can't use query parameters ({%s}): there'd be no values to refresh with. "+
		"Save it as a view: other SQL then reads it as name(%s)", strings.Join(names, "}, {"), strings.Join(names, ", "))
}

// requireSQL is the normalized SQL, or an error when there's none.
func requireSQL(sql string) (string, error) {
	s := Normalize(sql)
	if s == "" {
		return "", apperr.Invalid("sql is required")
	}
	return s, nil
}

// Params maps an analysis's placeholders to their types: a table macro, read as name(value, …) with the
// values in order of first use.
func Params(sql string) map[string]string {
	out := map[string]string{}
	for _, p := range query.Placeholders(sql) {
		out[p.Name] = p.Type
	}
	return out
}
