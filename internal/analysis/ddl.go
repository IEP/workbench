package analysis

import (
	"context"
	"strings"
	"time"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/query"
	"github.com/IEP/workbench/internal/workspace"
)

// The DDL an analysis is built, swapped and cleaned up with. It is built by the server around the
// person's SQL, which is checked to be one SELECT first, and runs in a Trusted session: transactions
// make rebuilds atomic (DuckDB's DDL is transactional), which other sessions may not use.

// shortDDL bounds DDL that doesn't run the query (views, macros, renames, drops).
const shortDDL = 60 * time.Second

// engineFor is the kind of object an analysis is built as: a table macro when it has placeholders
// (read as name(value, …)), else a view or a table.
func engineFor(sql string, mat entities.Materialization) string {
	switch {
	case mat == entities.MaterializeTable:
		return EngineTable
	case len(query.Placeholders(sql)) > 0:
		return EngineMacro
	}
	return EngineView
}

// createSQL builds name from sql as the given engine; replace uses OR REPLACE (only ever on an object
// of the same engine: a view never replaces a table's data).
func createSQL(engine, name, sql string, replace bool) string {
	orReplace := ""
	if replace {
		orReplace = "OR REPLACE "
	}
	switch engine {
	case EngineView:
		return "CREATE " + orReplace + "VIEW " + duck.Ident(name) + " AS " + sql
	case EngineMacro:
		params := query.Placeholders(sql)
		names := make([]string, len(params))
		for i, p := range params {
			names[i] = query.MacroParam(p.Name)
		}
		return "CREATE " + orReplace + "MACRO " + duck.Ident(name) + "(" + strings.Join(names, ", ") + ") AS TABLE " + query.MacroBody(sql)
	}
	return "CREATE " + orReplace + "TABLE " + duck.Ident(name) + " AS " + sql
}

// ddl runs fn in a Trusted session of the workspace, after checking sql (the person's part of the
// DDL) is a single SELECT. Long work (building a table) gets the engine's job time limit.
func (s *Service) ddl(ctx context.Context, access entities.WorkspaceAccess, sql string, long bool,
	fn func(ctx context.Context, ses *duck.Session) error,
) error {
	limit := shortDDL
	if long && s.cfg.DuckDB.MaxExecutionTimeSeconds > 0 {
		limit = time.Duration(s.cfg.DuckDB.MaxExecutionTimeSeconds) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return s.engine.Session(ctx, access.WorkspaceID(), duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
		if sql != "" {
			isQuery, err := ses.IsQuery(query.WithDefaults(sql))
			if err != nil {
				return notAnalysisError(err)
			}
			if !isQuery {
				return apperr.Invalid("%sonly a SELECT can be saved as an analysis", notAnalysis)
			}
		}
		return fn(ctx, ses)
	})
}

// exec runs statements one by one.
func exec(ctx context.Context, ses *duck.Session, stmts ...string) error {
	for _, st := range stmts {
		if _, err := ses.Exec(ctx, st); err != nil {
			return duckError(err)
		}
	}
	return nil
}

// atomically runs statements in one transaction: all of them happen, or none (a failure or
// cancellation rolls back, the temporary table included). The session's connection goes back to the
// pool, so it's never left inside a transaction. COMMIT runs even if the caller has gone: by then the
// work is done.
func atomically(ctx context.Context, ses *duck.Session, stmts ...string) (err error) {
	if _, err := ses.Exec(ctx, "BEGIN TRANSACTION"); err != nil {
		return duckError(err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = ses.Exec(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	if err := exec(ctx, ses, stmts...); err != nil {
		return err
	}
	if _, err := ses.Exec(context.WithoutCancel(ctx), "COMMIT"); err != nil {
		return duckError(err)
	}
	committed = true
	return nil
}

// rebuild replaces the object called name (of engine old, "" if it's gone) with sql built as engine
// neu, atomically: readers see the old object until the new one is in place, never the name missing.
func rebuild(ctx context.Context, ses *duck.Session, name, old, neu, sql string) error {
	if neu == old && neu != EngineTable {
		// Views and macros don't hold data: replace in place.
		return exec(ctx, ses, createSQL(neu, name, sql, true))
	}
	var drop []string
	if old != "" {
		drop = []string{dropSQL(old, name)}
	}
	if neu != EngineTable {
		return atomically(ctx, ses, append(drop, createSQL(neu, name, sql, false))...)
	}
	tmp := name + workspace.TempSuffix
	stmts := []string{dropSQL(EngineTable, tmp), createSQL(EngineTable, tmp, sql, false)}
	stmts = append(stmts, drop...)
	stmts = append(stmts, "ALTER TABLE "+duck.Ident(tmp)+" RENAME TO "+duck.Ident(name))
	return atomically(ctx, ses, stmts...)
}

// renameSQL renames an object; a table macro can't be renamed, so it's created anew from sql and the
// old one dropped.
func renameSQL(engine, from, to, sql string) []string {
	switch engine {
	case EngineView:
		return []string{"ALTER VIEW " + duck.Ident(from) + " RENAME TO " + duck.Ident(to)}
	case EngineMacro:
		return []string{createSQL(EngineMacro, to, sql, false), dropSQL(EngineMacro, from)}
	}
	return []string{"ALTER TABLE " + duck.Ident(from) + " RENAME TO " + duck.Ident(to)}
}

// drop removes an object, best effort: it cleans up after a failure that is already being returned.
func (s *Service) drop(ctx context.Context, access entities.WorkspaceAccess, engine, name string) {
	_ = s.ddl(ctx, access, "", false, func(ctx context.Context, ses *duck.Session) error {
		return exec(ctx, ses, dropSQL(engine, name))
	})
}
