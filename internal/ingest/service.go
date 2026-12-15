// Package ingest imports data into workspace tables. Every import goes through a draft: stage the file
// (or describe the remote source), preview it (detect the layout, infer types, show rows), let the user
// adjust options and column choices, then commit it into a new table. Pasted text and one-shot remote
// imports are the same flow with defaults.
package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/ingest/remote"
	"github.com/IEP/workbench/internal/ingest/tabular"
	"github.com/IEP/workbench/internal/tx"
	"github.com/IEP/workbench/internal/workspace"
)

// Service runs imports for a workspace: drafts, previews, commits, pasted text, remote sources and
// snapshot refreshes. It is the refresh.SourceRefresher.
type Service struct {
	engine      *duck.Engine
	locks       *workspace.TableLocks
	tx          tx.Runner
	drafts      domain.ImportDraftRepo
	sources     domain.DataSourceRepo
	catalog     *analysis.Catalog
	staging     *Staging
	remote      *remote.Importer
	connections *remote.Connections
	cfg         config.Imports
	// Upper bound of an import or refresh.
	importTimeout time.Duration
	grids         *gridCache
	log           *slog.Logger
}

// NewService wires the import service; staged files live in each workspace's staging directory and
// sample grids of up to eight workbooks are cached between previews.
func NewService(engine *duck.Engine, locks *workspace.TableLocks, tx tx.Runner, drafts domain.ImportDraftRepo,
	sources domain.DataSourceRepo, catalog *analysis.Catalog, staging *Staging, importer *remote.Importer,
	connections *remote.Connections, cfg *config.Config, log *slog.Logger,
) *Service {
	timeout := time.Duration(cfg.DuckDB.MaxExecutionTimeSeconds) * time.Second
	if timeout <= 0 {
		timeout = time.Hour
	}
	return &Service{
		engine: engine, locks: locks, tx: tx, drafts: drafts, sources: sources, catalog: catalog, staging: staging,
		remote: importer, connections: connections, cfg: cfg.Imports, importTimeout: timeout, grids: newGridCache(8), log: log,
	}
}

// CommitRequest commits a draft into a new table.
type CommitRequest struct {
	// Default: suggested from the file name.
	Table string
	// Default: the draft's current options.
	Options null.Value[Options]
	Columns []tabular.Choice
	// Replace an existing import's rows, keeping its table name, instead of creating a table.
	Replace bool
}

// CommitResult is the recorded source of a committed import, its row count and warnings about values
// that were imported as NULL.
type CommitResult struct {
	Source   entities.DataSource
	Rows     int64
	Warnings []string
}

// Upload stages an uploaded file (at most imports.max_upload_bytes) as a draft and previews it. format
// "" detects it.
func (s *Service) Upload(ctx context.Context, access entities.WorkspaceAccess, body io.Reader, fileName string, format Format) (Preview, error) {
	st, err := s.staging.Write(access.WorkspaceID(), body, s.cfg.MaxUploadBytes)
	if err != nil {
		return Preview{}, err
	}
	return s.create(ctx, access, st, fileName, format)
}

// create turns a staged file into a draft and previews it with the default options.
func (s *Service) create(ctx context.Context, access entities.WorkspaceAccess, st Staged, fileName string, forced Format) (Preview, error) {
	return s.createDraft(ctx, access, st, fileName, forced, nil)
}

// createDraft is create for a file staged from source (a remote spec, as JSON), or uploaded (nil).
func (s *Service) createDraft(ctx context.Context, access entities.WorkspaceAccess, st Staged, fileName string, forced Format, source []byte) (Preview, error) {
	format := forced
	if format == "" {
		f, err := DetectFormat(st.Path, fileName)
		if err != nil {
			s.staging.Discard(st)
			return Preview{}, err
		}
		format = f
	}
	if st.Size == 0 {
		s.staging.Discard(st)
		return Preview{}, apperr.Invalid("The file is empty")
	}
	if format == XLSX {
		if err := checkWorkbook(st.Path, s.cfg.XlsxMaxUncompressedBytes); err != nil {
			s.staging.Discard(st)
			return Preview{}, err
		}
	}
	st, err := s.staging.Settle(st, format)
	if err != nil {
		return Preview{}, err
	}
	if strings.TrimSpace(fileName) == "" {
		fileName = "data." + format.Extension()
	}
	now := entities.Now()
	d := entities.ImportDraft{
		ID: st.ID, WorkspaceID: access.WorkspaceID(), CreatedBy: null.IntFrom(access.UserID), FileName: fileName,
		Format: string(format), StagedPath: null.StringFrom(st.Path), SizeBytes: st.Size, Source: source, CreatedAt: now,
		ExpiresAt: s.staging.Expiry(),
	}
	if err := s.drafts.Create(ctx, d); err != nil {
		s.staging.Discard(st)
		return Preview{}, fmt.Errorf("record import draft: %w", err)
	}
	p, err := s.preview(ctx, access, d, Options{})
	if err == nil {
		return p, nil
	}
	if format == XLSX || apperr.KindOf(err) != apperr.KindInvalid {
		// An unreadable workbook, a file too large, or a failure: nothing to adjust.
		s.discard(ctx, d)
		return Preview{}, err
	}
	// A text file the defaults can't parse (odd delimiter, junk lines): keep the draft so the user can
	// adjust the options in the preview.
	return failedPreview(d.ID, kindOf(d), d.FileName, string(format), d.SizeBytes, Options{}, suggestedTable(d), err.Error()), nil
}

// Preview recomputes a draft's preview with new options (unset: the draft's current ones) and saves
// them on the draft. Options that can't be applied give a preview with an error, not a failure.
func (s *Service) Preview(ctx context.Context, access entities.WorkspaceAccess, draftID string, options null.Value[Options]) (Preview, error) {
	d, err := s.draft(ctx, access, draftID)
	if err != nil {
		return Preview{}, err
	}
	opts := options.V
	if !options.Valid {
		opts = storedOptions(d.Options)
	}
	p, err := s.preview(ctx, access, d, opts)
	if err != nil {
		if apperr.KindOf(err) != apperr.KindInvalid {
			return Preview{}, err
		}
		p = failedPreview(d.ID, kindOf(d), d.FileName, strings.ToLower(d.Format), d.SizeBytes, opts, suggestedTable(d), err.Error())
	}
	if err := s.drafts.UpdateOptions(ctx, d.ID, p.Options.marshal(), s.staging.Expiry()); err != nil {
		return Preview{}, fmt.Errorf("save import options: %w", err)
	}
	return p, nil
}

// Discard deletes a draft and its staged file.
func (s *Service) Discard(ctx context.Context, access entities.WorkspaceAccess, draftID string) error {
	d, err := s.draft(ctx, access, draftID)
	if err != nil {
		return err
	}
	if err := s.drafts.Delete(ctx, d.ID); err != nil {
		return err
	}
	s.forgetFile(d)
	return nil
}

// discard is Discard of a draft at hand, on a best-effort basis (cleanup after a failure).
func (s *Service) discard(ctx context.Context, d entities.ImportDraft) {
	if err := s.drafts.Delete(context.WithoutCancel(ctx), d.ID); err != nil {
		s.log.Warn("delete import draft", "draft", d.ID, "err", err)
	}
	s.forgetFile(d)
}

func (s *Service) forgetFile(d entities.ImportDraft) {
	if err := s.staging.Delete(d); err != nil {
		s.log.Warn("delete staged file", "draft", d.ID, "err", err)
	}
	s.grids.forget(d.ID)
}

// Commit creates the table from the draft and deletes the draft.
func (s *Service) Commit(ctx context.Context, access entities.WorkspaceAccess, draftID string, req CommitRequest) (CommitResult, error) {
	return s.commit(ctx, access, draftID, req, "upload")
}

func (s *Service) commit(ctx context.Context, access entities.WorkspaceAccess, draftID string, req CommitRequest, kind string) (CommitResult, error) {
	d, err := s.draft(ctx, access, draftID)
	if err != nil {
		return CommitResult{}, err
	}
	table := strings.TrimSpace(req.Table)
	if table == "" {
		table = suggestedTable(d)
	}
	t, err := s.target(ctx, access, table, req.Replace)
	if err != nil {
		return CommitResult{}, err
	}
	defer t.release()
	defer s.cleanup(ctx, access.WorkspaceID(), t)
	table = t.table
	opts := req.Options.V
	if !req.Options.Valid {
		opts = storedOptions(d.Options)
	}
	ctx, cancel := context.WithTimeout(ctx, s.importTimeout)
	defer cancel()
	if !d.StagedPath.Valid {
		return s.commitRemote(ctx, access, d, opts, req, t)
	}
	format := Format(d.Format)
	path, err := s.staging.Path(d)
	if err != nil {
		return CommitResult{}, err
	}
	var warnings []string
	var resolved Options
	var rows int64
	// From the moment the table exists: if the import can't be completed, drop it so the name is free.
	// A replace drops only its temporary table, which is gone once it has been swapped in.
	created := false
	committed := false
	defer func() {
		if created && !committed {
			s.dropTable(ctx, access.WorkspaceID(), t.load)
		}
	}()
	err = s.engine.Session(ctx, access.WorkspaceID(), duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
		if err := t.prepare(ctx, ses); err != nil {
			return err
		}
		if format == XLSX {
			warnings, err = s.loadExcel(ctx, ses, d, path, opts, req.Columns, t.load)
		} else {
			var in inferred
			if in, err = inferFile(ctx, ses, path, format, opts); err != nil {
				return err
			}
			resolved = in.options
			var retyped []string
			if retyped, err = loadFile(ctx, ses, path, format, in, req.Columns, t.load); err == nil && len(retyped) > 0 {
				warnings = []string{convertedWarning}
			}
		}
		if err != nil {
			return err
		}
		created = true
		rows, err = t.finish(ctx, ses)
		return err
	})
	if err != nil {
		return CommitResult{}, err
	}
	src := entities.DataSource{
		WorkspaceID: access.WorkspaceID(), TableName: table, Kind: kind, Format: null.StringFrom(strings.ToLower(d.Format)),
		RowCount: null.IntFrom(rows), CreatedBy: null.IntFrom(access.UserID), CreatedAt: entities.Now(),
		RefreshedAt: null.TimeFrom(entities.Now()),
	}
	if kind != "paste" {
		src.Origin = null.StringFrom(d.FileName)
	}
	if d.Source != nil {
		// A downloaded URL: refreshable by downloading it again.
		spec, err := draftSpec(d)
		if err != nil {
			return CommitResult{}, err
		}
		def, err := json.Marshal(remote.Definition{Spec: spec, Format: d.Format, Text: resolved.Text(), Columns: req.Columns})
		if err != nil {
			return CommitResult{}, err
		}
		src.Kind, src.Origin, src.Definition = spec.Kind, null.StringFrom(spec.Label()), null.StringFrom(string(def))
	}
	src, unscheduled, err := s.save(ctx, t, src, d.ID)
	if err != nil {
		return CommitResult{}, err
	}
	committed = true
	s.forgetFile(d)
	if unscheduled {
		warnings = append(warnings, unscheduledWarning)
	}
	if w := s.staleWarning(ctx, access, t); w != "" {
		warnings = append(warnings, w)
	}
	return CommitResult{Source: src, Rows: rows, Warnings: warnings}, nil
}

// dropTable removes a table a failed import created. Best effort and not cancellable: the caller already
// has an error to report, and a leftover table would only block the name.
func (s *Service) dropTable(ctx context.Context, workspaceID int64, table string) {
	err := s.engine.Session(context.WithoutCancel(ctx), workspaceID, duck.Trusted, func(ctx context.Context, ses *duck.Session) error {
		_, err := ses.Exec(ctx, "DROP TABLE IF EXISTS "+duck.Ident(table))
		return err
	})
	if err != nil {
		s.log.Warn("drop the table of a failed import", "table", table, "err", err)
	}
}

// count is the table's row count.
func count(ctx context.Context, ses *duck.Session, table string) (int64, error) {
	var n int64
	if err := ses.QueryRow(ctx, "SELECT count(*) FROM "+duck.Ident(table), nil, &n); err != nil {
		return 0, fmt.Errorf("count rows of %s: %w", table, err)
	}
	return n, nil
}

// record saves the imported table's source and deletes its draft, in one transaction.
func (s *Service) record(ctx context.Context, src entities.DataSource, draftID string) (entities.DataSource, error) {
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		id, err := s.sources.Create(ctx, src)
		if err != nil {
			return err
		}
		src.ID = id
		return s.drafts.Delete(ctx, draftID)
	})
	if err != nil {
		return src, fmt.Errorf("record import: %w", err)
	}
	return src, nil
}

// PasteRequest is pasted text to import: CSV, TSV or JSON lines (format "" is csv), read with options
// (unset: detected) and column choices.
type PasteRequest struct {
	Table   string
	Format  string
	Data    string
	Options null.Value[Options]
	Columns []tabular.Choice
	// Replace an existing import's rows instead of creating a table.
	Replace bool
}

// Paste creates a table from pasted text: a draft committed at once.
func (s *Service) Paste(ctx context.Context, access entities.WorkspaceAccess, req PasteRequest) (CommitResult, error) {
	table, format, data := strings.TrimSpace(req.Table), req.Format, req.Data
	if table == "" || data == "" {
		return CommitResult{}, apperr.Invalid("table and data are required")
	}
	if err := duck.RequireIdentifier(table); err != nil {
		return CommitResult{}, err
	}
	f := CSV
	if strings.TrimSpace(format) != "" {
		parsed, err := ParseFormat(format)
		if err != nil {
			return CommitResult{}, err
		}
		f = parsed
	}
	if !f.IsText() {
		return CommitResult{}, apperr.Invalid("Paste supports csv, tsv and jsonl")
	}
	if !strings.HasSuffix(data, "\n") {
		data += "\n"
	}
	st, err := s.staging.Write(access.WorkspaceID(), strings.NewReader(data), s.cfg.MaxUploadBytes)
	if err != nil {
		return CommitResult{}, err
	}
	p, err := s.create(ctx, access, st, "pasted."+f.Extension(), f)
	if err != nil {
		return CommitResult{}, err
	}
	res, err := s.commit(ctx, access, p.DraftID, CommitRequest{Table: table, Options: req.Options, Columns: req.Columns, Replace: req.Replace}, "paste")
	if err != nil {
		s.discardFailed(ctx, access, p.DraftID)
	}
	return res, err
}

// discardFailed discards the draft of a one-shot import whose commit failed; a draft already gone is
// fine.
func (s *Service) discardFailed(ctx context.Context, access entities.WorkspaceAccess, draftID string) {
	if err := s.Discard(context.WithoutCancel(ctx), access, draftID); err != nil && apperr.KindOf(err) != apperr.KindNotFound {
		s.log.Warn("discard import draft after a failed commit", "draft", draftID, "err", err)
	}
}

func (s *Service) draft(ctx context.Context, access entities.WorkspaceAccess, id string) (entities.ImportDraft, error) {
	d, err := s.drafts.Get(ctx, access.WorkspaceID(), id)
	if errors.Is(err, entities.ErrNotFound) {
		return d, apperr.NotFound("Import not found")
	}
	return d, err
}

// preview previews a draft with opts, whatever its source.
func (s *Service) preview(ctx context.Context, access entities.WorkspaceAccess, d entities.ImportDraft, opts Options) (Preview, error) {
	if !d.StagedPath.Valid {
		return s.previewRemote(ctx, access, d, opts)
	}
	format := Format(d.Format)
	path, err := s.staging.Path(d)
	if err != nil {
		return Preview{}, err
	}
	if format == XLSX {
		return s.previewExcel(d, path, opts)
	}
	ctx, cancel := context.WithTimeout(ctx, previewTimeout)
	defer cancel()
	var in inferred
	err = s.engine.Session(ctx, access.WorkspaceID(), duck.ReadOnly, func(ctx context.Context, ses *duck.Session) error {
		in, err = inferFile(ctx, ses, path, format, opts)
		return err
	})
	if err != nil {
		return Preview{}, err
	}
	return Preview{
		DraftID: d.ID, Kind: kindOf(d), FileName: d.FileName, Format: string(format), SizeBytes: d.SizeBytes,
		Options: in.options, Columns: sourceColumns(in.columns), Rows: in.rows, Partial: in.partial, Notes: in.notes,
		SuggestedTable: suggestedTable(d), TypeChoices: tabular.TypeChoices(),
	}, nil
}

// convertedWarning follows an import that converted columns to a type other than the detected one.
const convertedWarning = "Values that don't fit a declared or changed column type were imported as NULL."

// previewTimeout bounds reading a preview.
const previewTimeout = time.Minute

func sourceColumns(cols []tabular.Column) []Column {
	out := make([]Column, len(cols))
	for i, c := range cols {
		detected := c.Detected
		if detected == "" {
			detected = c.Type
		}
		out[i] = Column{Key: c.Name, Name: c.Name, Type: c.Type, Detected: detected}
	}
	return out
}

// kindOf is file for uploads, else the remote source's kind.
func kindOf(d entities.ImportDraft) string {
	if d.Source == nil {
		return "file"
	}
	var spec remote.Spec
	_ = json.Unmarshal(d.Source, &spec)
	return spec.Kind
}

// suggestedTable is the table name a draft suggests: from the file name, or the remote source's.
func suggestedTable(d entities.ImportDraft) string {
	if d.Source != nil {
		var spec remote.Spec
		if json.Unmarshal(d.Source, &spec) == nil {
			return SuggestTableName(spec.BaseName())
		}
	}
	return SuggestTableName(d.FileName)
}
