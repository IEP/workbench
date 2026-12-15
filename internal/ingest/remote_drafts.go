package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/ingest/remote"
	"github.com/IEP/workbench/internal/ingest/tabular"
)

// CreateRemote starts a draft reading a URL, S3 object(s) or a database table, and previews it. A URL
// is downloaded at once into the workspace's staging directory (at most imports.max_upload_bytes) and
// previewed like an uploaded file.
func (s *Service) CreateRemote(ctx context.Context, access entities.WorkspaceAccess, spec remote.Spec) (Preview, error) {
	if strings.TrimSpace(spec.Kind) == "" {
		return Preview{}, apperr.Invalid("kind is required")
	}
	if spec.ConnectionID.Valid {
		if _, err := s.connections.Get(ctx, access, spec.ConnectionID.Int64); err != nil {
			return Preview{}, err
		}
	}
	source, err := json.Marshal(spec)
	if err != nil {
		return Preview{}, err
	}
	name := spec.Label()
	if name == "" {
		name = spec.Kind
	}
	if spec.Kind == "url" {
		st, format, err := s.download(ctx, access.WorkspaceID(), spec)
		if err != nil {
			return Preview{}, err
		}
		return s.createDraft(ctx, access, st, name, format, source)
	}
	d := entities.ImportDraft{
		ID: newID(), WorkspaceID: access.WorkspaceID(), CreatedBy: null.IntFrom(access.UserID), FileName: name,
		Format: spec.Kind, Source: source, CreatedAt: entities.Now(), ExpiresAt: s.staging.Expiry(),
	}
	if err := s.drafts.Create(ctx, d); err != nil {
		return Preview{}, fmt.Errorf("record import draft: %w", err)
	}
	p, err := s.previewRemote(ctx, access, d, Options{})
	if err != nil {
		s.discard(ctx, d)
		return Preview{}, err
	}
	return p, nil
}

// download stages a url spec's file and says its format.
func (s *Service) download(ctx context.Context, workspaceID int64, spec remote.Spec) (Staged, Format, error) {
	u, err := remote.CheckURL(spec.URL.String)
	if err != nil {
		return Staged{}, "", err
	}
	if remote.IsCompressed(u) {
		return Staged{}, "", apperr.Invalid("A compressed file can't be imported from a URL; decompress it, or read it from S3")
	}
	format, err := ParseFormat(remote.FileFormat(spec.Format, u))
	if err != nil || format == XLSX {
		return Staged{}, "", apperr.Invalid("Unsupported format '%s'", remote.FileFormat(spec.Format, u))
	}
	st, err := s.staging.Reserve(workspaceID, "part")
	if err != nil {
		return Staged{}, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, s.importTimeout)
	defer cancel()
	if st.Size, err = s.remote.Download(ctx, u, st.Path, s.cfg.MaxUploadBytes); err != nil {
		return Staged{}, "", err
	}
	if st, err = s.staging.Settle(st, format); err != nil {
		return Staged{}, "", err
	}
	return st, format, nil
}

// ImportRemote reads a remote source into a new table with the detected options (a snapshot, which
// can be refreshed). The draft is discarded when the commit fails.
func (s *Service) ImportRemote(ctx context.Context, access entities.WorkspaceAccess, spec remote.Spec, table string) (CommitResult, error) {
	p, err := s.CreateRemote(ctx, access, spec)
	if err != nil {
		return CommitResult{}, err
	}
	res, err := s.Commit(ctx, access, p.DraftID, CommitRequest{Table: table})
	if err != nil {
		s.discardFailed(ctx, access, p.DraftID)
	}
	return res, err
}

func draftSpec(d entities.ImportDraft) (remote.Spec, error) {
	var spec remote.Spec
	if err := json.Unmarshal(d.Source, &spec); err != nil {
		return spec, fmt.Errorf("read draft source: %w", err)
	}
	return spec, nil
}

// previewRemote previews an S3 or database draft through a fetcher.
func (s *Service) previewRemote(ctx context.Context, access entities.WorkspaceAccess, d entities.ImportDraft, opts Options) (Preview, error) {
	spec, err := draftSpec(d)
	if err != nil {
		return Preview{}, err
	}
	conn, err := s.connections.Source(ctx, access, spec)
	if err != nil {
		return Preview{}, err
	}
	in, err := s.remote.Preview(ctx, spec, conn, opts.Text())
	if err != nil {
		return Preview{}, err
	}
	return Preview{
		DraftID: d.ID, Kind: spec.Kind, FileName: d.FileName, Format: in.Format, Options: opts.WithText(in.Text),
		Columns: sourceColumns(in.Columns), Rows: in.Rows, Partial: true, Notes: in.Notes,
		SuggestedTable: SuggestTableName(spec.BaseName()), TypeChoices: tabular.TypeChoices(),
	}, nil
}

// commitRemote exports an S3 or database source to a Parquet file in the workspace's staging directory
// through a fetcher, then creates the table from it.
func (s *Service) commitRemote(ctx context.Context, access entities.WorkspaceAccess, d entities.ImportDraft, opts Options,
	req CommitRequest, t target,
) (CommitResult, error) {
	table := t.table
	spec, err := draftSpec(d)
	if err != nil {
		return CommitResult{}, err
	}
	def := remote.Definition{Spec: spec, Text: opts.Text(), Columns: req.Columns}
	var ex remote.Exported
	var rows int64
	created := false
	committed := false
	defer func() {
		if created && !committed {
			s.dropTable(ctx, access.WorkspaceID(), t.load)
		}
	}()
	err = s.fetchInto(ctx, access, def, func(ctx context.Context, ses *duck.Session, from string, e remote.Exported) error {
		ex = e
		if err := t.prepare(ctx, ses); err != nil {
			return err
		}
		if _, err := ses.Exec(ctx, "CREATE TABLE "+duck.Ident(t.load)+" AS SELECT * FROM "+from); err != nil {
			return tabular.SourceError(err, "Import failed: ", nil)
		}
		created = true
		rows, err = t.finish(ctx, ses)
		return err
	})
	if err != nil {
		return CommitResult{}, err
	}
	def.Format = ex.Format
	definition, err := json.Marshal(def)
	if err != nil {
		return CommitResult{}, err
	}
	src := entities.DataSource{
		WorkspaceID: access.WorkspaceID(), TableName: table, Kind: spec.Kind, Format: null.StringFrom(ex.Format),
		ConnectionID: spec.ConnectionID, RowCount: null.IntFrom(rows), Definition: null.StringFrom(string(definition)),
		CreatedBy: null.IntFrom(access.UserID), CreatedAt: entities.Now(), RefreshedAt: null.TimeFrom(entities.Now()),
	}
	origin := spec.Label()
	if spec.IsDatabase() && spec.ConnectionID.Valid {
		name := "?"
		if c, err := s.connections.Get(ctx, access, spec.ConnectionID.Int64); err == nil {
			name = c.Name
		}
		origin = name + ":" + origin
	}
	src.Origin = null.NewString(origin, origin != "")
	src, unscheduled, err := s.save(ctx, t, src, d.ID)
	if err != nil {
		return CommitResult{}, err
	}
	committed = true
	res := CommitResult{Source: src, Rows: rows}
	if ex.Retyped > 0 {
		res.Warnings = []string{convertedWarning}
	}
	if unscheduled {
		res.Warnings = append(res.Warnings, unscheduledWarning)
	}
	if w := s.staleWarning(ctx, access, t); w != "" {
		res.Warnings = append(res.Warnings, w)
	}
	return res, nil
}

// fetchInto exports a fetched source (S3, database) as def says to a Parquet file in the workspace's
// staging directory, then runs load in a trusted session of the workspace with the read of that file.
// The file is deleted afterwards.
func (s *Service) fetchInto(ctx context.Context, access entities.WorkspaceAccess, def remote.Definition,
	load func(ctx context.Context, ses *duck.Session, from string, ex remote.Exported) error,
) error {
	conn, err := s.connections.Source(ctx, access, def.Spec)
	if err != nil {
		return err
	}
	st, err := s.staging.Reserve(access.WorkspaceID(), "parquet")
	if err != nil {
		return err
	}
	defer func() {
		if err := os.Remove(st.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.log.Warn("remove fetched file", "path", st.Path, "err", err)
		}
	}()
	ex, err := s.remote.Export(ctx, def.Spec, conn, def.Text, def.Columns, st.Path)
	if err != nil {
		return err
	}
	return s.engine.Session(ctx, access.WorkspaceID(), duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
		return load(ctx, ses, "read_parquet("+duck.String(st.Path)+")", ex)
	})
}
