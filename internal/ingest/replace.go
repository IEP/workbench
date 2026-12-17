package ingest

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/workspace"
)

// target is where a commit puts its rows. A new import loads straight into its table. A replace loads
// into <table><TempSuffix> while holding the table's rebuild lock and swaps it in, so the table keeps
// its name and the views that read it keep working.
type target struct {
	table string
	// The table the import creates: table itself, or the temporary table of a replace.
	load      string
	replacing bool
	// The source being replaced.
	existing entities.DataSource
	release  func()
}

// target checks the name a commit asked for: free for a new import, an existing import for a replace.
// Call release when the commit is done.
func (s *Service) target(ctx context.Context, access entities.WorkspaceAccess, raw string, replace bool) (target, error) {
	if !replace {
		name, err := s.catalog.RequireNewName(ctx, access, raw)
		return target{table: name, load: name, release: func() {}}, err
	}
	name := strings.TrimSpace(raw)
	ds, err := s.importNamed(ctx, access.WorkspaceID(), name)
	if errors.Is(err, entities.ErrNotFound) {
		if _, free := s.catalog.RequireNewName(ctx, access, name); free == nil {
			return target{}, apperr.NotFound("Nothing named '%s' to replace; import it without replace first", name)
		} else if apperr.KindOf(free) != apperr.KindConflict {
			return target{}, free
		}
		return target{}, apperr.Conflict("'%s' isn't an imported table, so an import can't replace it", name)
	}
	if err != nil {
		return target{}, err
	}
	if err := s.catalog.RequireNotReference(ctx, access.WorkspaceID(), ds.TableName); err != nil {
		return target{}, err
	}
	release, err := s.locks.Acquire(access.WorkspaceID(), ds.TableName)
	if err != nil {
		return target{}, err
	}
	return target{
		table: ds.TableName, load: ds.TableName + workspace.TempSuffix, replacing: true, existing: ds, release: release,
	}, nil
}

// importNamed is the import whose table is name, compared case-insensitively as DuckDB resolves names.
func (s *Service) importNamed(ctx context.Context, workspaceID int64, name string) (entities.DataSource, error) {
	all, err := s.sources.List(ctx, workspaceID)
	if err != nil {
		return entities.DataSource{}, err
	}
	for _, ds := range all {
		if strings.EqualFold(ds.TableName, name) {
			return ds, nil
		}
	}
	return entities.DataSource{}, entities.ErrNotFound
}

// cleanup drops a replace's temporary table, whether the load failed before or after creating it.
// Once swapped in it no longer exists, so this is a no-op after a successful replace.
func (s *Service) cleanup(ctx context.Context, workspaceID int64, t target) {
	if t.replacing {
		s.dropTable(ctx, workspaceID, t.load)
	}
}

// prepare clears a leftover temporary table of a replace before the load creates it.
func (t target) prepare(ctx context.Context, ses *duck.Session) error {
	if !t.replacing {
		return nil
	}
	_, err := ses.Exec(ctx, "DROP TABLE IF EXISTS "+duck.Ident(t.load))
	return err
}

// finish swaps a replace's loaded rows in and counts the table's rows.
func (t target) finish(ctx context.Context, ses *duck.Session) (int64, error) {
	if t.replacing {
		if err := swap(ctx, ses, t.load, t.table); err != nil {
			return 0, err
		}
	}
	return count(ctx, ses, t.table)
}

// save records the committed import and deletes its draft, in one transaction. A replace updates the
// existing source: it keeps its id and creator. It keeps the refresh schedule only when the source it
// re-reads is unchanged: a schedule runs as the person who set it, and must not start re-reading a
// source someone else chose. unscheduled reports a schedule that was removed.
func (s *Service) save(ctx context.Context, t target, src entities.DataSource, draftID string) (ds entities.DataSource, unscheduled bool, err error) {
	if !t.replacing {
		ds, err = s.record(ctx, src, draftID)
		return ds, false, err
	}
	err = s.tx.Execute(ctx, func(ctx context.Context) error {
		// Re-read: a schedule may have changed during the load.
		var err error
		if ds, err = s.sources.Get(ctx, t.existing.WorkspaceID, t.existing.ID); err != nil {
			return err
		}
		sameSource := src.Definition.Valid && ds.Definition == src.Definition && ds.ConnectionID == src.ConnectionID
		if ds.Schedule.EveryMinutes.Valid && !sameSource {
			ds.Schedule, unscheduled = entities.RefreshSchedule{}, true
		}
		ds.Kind, ds.Origin, ds.Format, ds.ConnectionID, ds.Definition = src.Kind, src.Origin, src.Format, src.ConnectionID, src.Definition
		ds.RowCount, ds.RefreshedAt = src.RowCount, src.RefreshedAt
		if err := s.sources.Update(ctx, ds); err != nil {
			return err
		}
		return s.drafts.Delete(ctx, draftID)
	})
	if err != nil {
		return ds, false, fmt.Errorf("record import: %w", err)
	}
	return ds, unscheduled, nil
}

// unscheduledWarning says a replace removed the import's refresh schedule.
const unscheduledWarning = "The refresh schedule was removed because the import now reads a different source; set it again if it should still refresh."

// staleWarning names the table analyses a replace left holding the old rows, or is "" when there are
// none. Best effort: the replace itself has succeeded.
func (s *Service) staleWarning(ctx context.Context, access entities.WorkspaceAccess, t target) string {
	if !t.replacing {
		return ""
	}
	copies, err := s.catalog.Copies(ctx, access, t.table)
	if err != nil {
		s.log.Warn("list table analyses after a replace", "table", t.table, "err", err)
		return ""
	}
	if len(copies) == 0 {
		return ""
	}
	return fmt.Sprintf("These table analyses still hold the old rows until they are refreshed: %s", strings.Join(copies, ", "))
}
