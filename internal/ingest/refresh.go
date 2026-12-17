package ingest

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/ingest/remote"
	"github.com/IEP/workbench/internal/refresh"
	"github.com/IEP/workbench/internal/workspace"
)

var _ refresh.SourceRefresher = (*Service)(nil)

// RefreshSource re-reads a snapshot from its source into a fresh table and swaps it in, one rebuild of a
// table at a time.
func (s *Service) RefreshSource(ctx context.Context, access entities.WorkspaceAccess, sourceID int64) (entities.DataSource, error) {
	ds, err := s.sources.Get(ctx, access.WorkspaceID(), sourceID)
	if errors.Is(err, entities.ErrNotFound) {
		return ds, apperr.NotFound("Source not found")
	}
	if err != nil {
		return ds, err
	}
	if !ds.Definition.Valid {
		return ds, apperr.Invalid("Uploaded files can't be refreshed; upload the new file instead.")
	}
	if err := s.catalog.RequireNotReference(ctx, access.WorkspaceID(), ds.TableName); err != nil {
		return ds, err
	}
	var def remote.Definition
	if err := json.Unmarshal([]byte(ds.Definition.String), &def); err != nil {
		return ds, apperr.Invalid("This source's definition can't be read; import it again.")
	}
	rows, err := s.rebuild(ctx, access, ds.TableName, def)
	if err != nil {
		return ds, err
	}
	err = s.tx.Execute(ctx, func(ctx context.Context) error {
		// Re-read: a schedule may have changed meanwhile.
		if ds, err = s.sources.Get(ctx, access.WorkspaceID(), sourceID); err != nil {
			return err
		}
		ds.RowCount, ds.RefreshedAt = null.IntFrom(rows), null.TimeFrom(entities.Now())
		return s.sources.Update(ctx, ds)
	})
	if errors.Is(err, entities.ErrNotFound) {
		return ds, apperr.NotFound("Source not found")
	}
	return ds, err
}

// rebuild re-reads a snapshot into <table><TempSuffix> while holding the table's rebuild lock, swaps
// it in and returns its row count.
func (s *Service) rebuild(ctx context.Context, access entities.WorkspaceAccess, table string, def remote.Definition) (int64, error) {
	release, err := s.locks.Acquire(access.WorkspaceID(), table)
	if err != nil {
		return 0, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, s.importTimeout)
	defer cancel()
	tmp := table + workspace.TempSuffix
	var rows int64
	swapIn := func(ctx context.Context, ses *duck.Session) error {
		var err error
		if err = swap(ctx, ses, tmp, table); err == nil {
			rows, err = count(ctx, ses, table)
		}
		return err
	}
	defer s.dropTable(ctx, access.WorkspaceID(), tmp)
	if def.Spec.Kind == "url" {
		st, format, err := s.download(ctx, access.WorkspaceID(), def.Spec)
		if err != nil {
			return 0, err
		}
		defer s.staging.Discard(st)
		err = s.engine.Session(ctx, access.WorkspaceID(), duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
			if _, err := ses.Exec(ctx, "DROP TABLE IF EXISTS "+duck.Ident(tmp)); err != nil {
				return err
			}
			in, err := inferFile(ctx, ses, st.Path, format, Options{}.WithText(def.Text))
			if err != nil {
				return err
			}
			if _, err := loadFile(ctx, ses, st.Path, format, in, def.Columns, tmp); err != nil {
				return err
			}
			return swapIn(ctx, ses)
		})
		return rows, err
	}
	err = s.fetchInto(ctx, access, def, func(ctx context.Context, ses *duck.Session, from string, _ remote.Exported) error {
		if _, err := ses.Exec(ctx, "DROP TABLE IF EXISTS "+duck.Ident(tmp)); err != nil {
			return err
		}
		if _, err := ses.Exec(ctx, "CREATE TABLE "+duck.Ident(tmp)+" AS SELECT * FROM "+from); err != nil {
			return err
		}
		return swapIn(ctx, ses)
	})
	return rows, err
}

// swap replaces table with tmp in one transaction, so readers see the old table or the new one.
func swap(ctx context.Context, ses *duck.Session, tmp, table string) error {
	if _, err := ses.Exec(ctx, "BEGIN TRANSACTION"); err != nil {
		return err
	}
	for _, stmt := range []string{
		"DROP TABLE " + duck.Ident(table),
		"ALTER TABLE " + duck.Ident(tmp) + " RENAME TO " + duck.Ident(table),
		"COMMIT",
	} {
		if _, err := ses.Exec(ctx, stmt); err != nil {
			// The connection goes back to the pool: never with a transaction open.
			_, _ = ses.Exec(context.WithoutCancel(ctx), "ROLLBACK")
			return err
		}
	}
	return nil
}
