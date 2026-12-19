// Package refresh rebuilds tables by name, by hand or on a schedule. Refreshable: snapshot imports
// (re-read from their remote source) and table analyses (re-run). Views are always current; uploaded
// files have nothing to re-read.
package refresh

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/tx"
	"github.com/IEP/workbench/internal/workspace"
)

const (
	// The shortest and longest refresh interval a schedule may have.
	minMinutes = 5
	maxMinutes = 7 * 24 * 60
	// Scheduled refreshes running at once, across all workspaces.
	maxParallel = 4
)

// SourceRefresher re-reads a snapshot import from its origin and swaps it in.
type SourceRefresher interface {
	RefreshSource(ctx context.Context, access entities.WorkspaceAccess, sourceID int64) (entities.DataSource, error)
}

// Refresher rebuilds refreshable tables, on request (Refresh) and on their schedules (sweeps started
// by the package's fx module), and keeps each table's schedule.
type Refresher struct {
	analyses     *analysis.Service
	analysisRepo domain.AnalysisRepo
	sources      domain.DataSourceRepo
	users        domain.UserRepo
	workspaces   *workspace.Service
	imports      SourceRefresher
	tx           tx.Runner
	log          *slog.Logger

	mu sync.Mutex
	// Scheduled runs in progress, and the workspaces they belong to.
	running int
	busy    map[int64]bool
	// Every scheduled run, for Wait.
	wg sync.WaitGroup
	// Told after each scheduled run, its outcome recorded (OnScheduledRun).
	onRun  atomic.Pointer[func(workspaceID int64)]
	checks atomic.Pointer[Checks]
}

// Checks are the tables' data checks: run after each rebuild, and holding back the rebuilds of what
// reads a table while one of its checks fails.
type Checks interface {
	// HeldBack says why table mustn't be rebuilt now (a failing check upstream), or "" when it may.
	HeldBack(ctx context.Context, access entities.WorkspaceAccess, table string) (string, error)
	// AfterRefresh runs table's checks once a rebuild was attempted and sums them up in a line ("" when
	// it has none).
	AfterRefresh(ctx context.Context, access entities.WorkspaceAccess, table string, trigger entities.CheckTrigger) string
}

// UseChecks has c run after each rebuild and consulted before it. Call it while the app is assembled.
func (r *Refresher) UseChecks(c Checks) { r.checks.Store(&c) }

// OnScheduledRun has fn called after each scheduled refresh, once its outcome is recorded. fn must not
// block.
func (r *Refresher) OnScheduledRun(fn func(workspaceID int64)) { r.onRun.Store(&fn) }

// NewRefresher returns a Refresher. Nothing runs on a schedule until something sweeps it.
func NewRefresher(analyses *analysis.Service, analysisRepo domain.AnalysisRepo, sources domain.DataSourceRepo, users domain.UserRepo,
	workspaces *workspace.Service, imports SourceRefresher, tx tx.Runner, log *slog.Logger,
) *Refresher {
	return &Refresher{
		analyses: analyses, analysisRepo: analysisRepo, sources: sources, users: users, workspaces: workspaces,
		imports: imports, tx: tx, log: log, busy: make(map[int64]bool),
	}
}

// Refresh rebuilds table now and returns a one-line result. The attempt is recorded either way. It is
// refused while a failing check upstream holds the table back, and the table's checks run after it.
func (r *Refresher) Refresh(ctx context.Context, access entities.WorkspaceAccess, table string) (string, error) {
	return r.refresh(ctx, access, table, entities.TriggerRefresh)
}

func (r *Refresher) refresh(ctx context.Context, access entities.WorkspaceAccess, table string, trigger entities.CheckTrigger) (string, error) {
	name := strings.TrimSpace(table)
	an, ok, err := r.analyses.FindByName(ctx, access, name)
	if err != nil {
		return "", err
	}
	if ok {
		if an.Materialization != entities.MaterializeTable {
			return "", apperr.Invalid("Views are always current; there is nothing to refresh.")
		}
		return r.checked(ctx, access, name, trigger, target{analysisID: an.ID}, func() (string, error) {
			_, err := r.analyses.Refresh(ctx, access, an.ID)
			return "Refreshed analysis " + name, err
		})
	}
	d, err := r.sources.ByTable(ctx, access.WorkspaceID(), name)
	if errors.Is(err, entities.ErrNotFound) {
		return "", apperr.NotFound("'%s' is neither an import nor an analysis; nothing to refresh", name)
	} else if err != nil {
		return "", err
	}
	return r.checked(ctx, access, name, trigger, target{sourceID: d.ID}, func() (string, error) {
		s, err := r.imports.RefreshSource(ctx, access, d.ID)
		return fmt.Sprintf("Refreshed %s: %d rows", name, s.RowCount.Int64), err
	})
}

// checked records a rebuild of table, unless a failing check upstream holds it back (recorded as a
// failed attempt, so the schedule waits its interval rather than retrying every sweep), and then runs
// the table's checks: after a failed rebuild too, since a stale table is what freshness checks catch.
func (r *Refresher) checked(ctx context.Context, access entities.WorkspaceAccess, table string, trigger entities.CheckTrigger,
	t target, work func() (string, error),
) (string, error) {
	c := r.checks.Load()
	if c == nil {
		return r.record(ctx, access, t, work)
	}
	why, err := (*c).HeldBack(ctx, access, table)
	if err != nil {
		return "", err
	}
	if why != "" {
		return r.record(ctx, access, t, func() (string, error) { return "", apperr.Invalid("%s", why) })
	}
	result, err := r.record(ctx, access, t, work)
	if !attempted(ctx, err) {
		return result, err
	}
	summary := (*c).AfterRefresh(ctx, access, table, trigger)
	if err == nil && summary != "" {
		result += "; " + summary
	}
	return result, err
}

// Guard runs a rebuild of table made outside Refresh (one that returns what it rebuilt rather than a
// line): refused while a failing check upstream holds the table back, followed by the table's checks.
// Nothing is recorded on the schedule, as before.
func (r *Refresher) Guard(ctx context.Context, access entities.WorkspaceAccess, table string, work func() error) error {
	c := r.checks.Load()
	if c == nil {
		return work()
	}
	why, err := (*c).HeldBack(ctx, access, table)
	if err != nil {
		return err
	}
	if why != "" {
		return apperr.Invalid("%s", why)
	}
	err = work()
	if attempted(ctx, err) {
		(*c).AfterRefresh(ctx, access, table, entities.TriggerRefresh)
	}
	return err
}

// attempted says whether a rebuild that ended with err counts as an attempt: a conflict (another
// rebuild of the table is running) doesn't, and neither does being stopped by shutdown.
func attempted(ctx context.Context, err error) bool {
	return apperr.KindOf(err) != apperr.KindConflict && (err == nil || ctx.Err() == nil)
}

// Schedule sets, or clears (everyMinutes unset), a table's refresh schedule. Scheduled runs act as the
// caller.
func (r *Refresher) Schedule(ctx context.Context, access entities.WorkspaceAccess, table string, everyMinutes null.Int) (entities.RefreshSchedule, error) {
	if everyMinutes.Valid && (everyMinutes.Int64 < minMinutes || everyMinutes.Int64 > maxMinutes) {
		return entities.RefreshSchedule{}, apperr.Invalid("Refresh every %d to %d minutes, or never", minMinutes, maxMinutes)
	}
	by := null.Int{}
	if everyMinutes.Valid {
		by = null.IntFrom(access.UserID)
	}
	name := strings.TrimSpace(table)
	an, ok, err := r.analyses.FindByName(ctx, access, name)
	if err != nil {
		return entities.RefreshSchedule{}, err
	}
	if ok {
		if an.Materialization != entities.MaterializeTable {
			return entities.RefreshSchedule{}, apperr.Invalid("Views are always current; only table analyses refresh.")
		}
		return r.updateAnalysis(ctx, access.WorkspaceID(), an.ID, func(s *entities.RefreshSchedule) {
			s.EveryMinutes, s.ScheduledBy = everyMinutes, by
		})
	}
	d, err := r.sources.ByTable(ctx, access.WorkspaceID(), name)
	if errors.Is(err, entities.ErrNotFound) {
		return entities.RefreshSchedule{}, apperr.NotFound("'%s' is neither an import nor an analysis", name)
	} else if err != nil {
		return entities.RefreshSchedule{}, err
	}
	if !d.Definition.Valid {
		return entities.RefreshSchedule{}, apperr.Invalid("Uploaded files can't be refreshed; nothing to schedule.")
	}
	if everyMinutes.Valid {
		if err := r.analyses.RequireNotReference(ctx, access.WorkspaceID(), d.TableName); err != nil {
			return entities.RefreshSchedule{}, err
		}
	}
	return r.updateSource(ctx, access.WorkspaceID(), d.ID, func(s *entities.RefreshSchedule) {
		s.EveryMinutes, s.ScheduledBy = everyMinutes, by
	})
}

// target is the analysis or the import a refresh is recorded on.
type target struct {
	analysisID int64
	sourceID   int64
}

// record runs a refresh and stores when it was attempted and why it failed, if it did. A conflict
// (another rebuild of the table is running) isn't an attempt and changes nothing; neither is being
// stopped by shutdown.
func (r *Refresher) record(ctx context.Context, access entities.WorkspaceAccess, t target, work func() (string, error)) (string, error) {
	result, err := work()
	if !attempted(ctx, err) {
		return "", err
	}
	msg := null.String{}
	if err != nil {
		msg = null.StringFrom(firstLine(err.Error()))
	}
	at := entities.Now()
	set := func(s *entities.RefreshSchedule) { s.AttemptAt, s.Error = null.TimeFrom(at), msg }
	var rerr error
	if t.analysisID != 0 {
		_, rerr = r.updateAnalysis(context.WithoutCancel(ctx), access.WorkspaceID(), t.analysisID, set)
	} else {
		_, rerr = r.updateSource(context.WithoutCancel(ctx), access.WorkspaceID(), t.sourceID, set)
	}
	if rerr != nil && !errors.Is(rerr, entities.ErrNotFound) {
		r.log.Warn("record refresh attempt", "err", rerr)
	}
	if err != nil {
		return "", err
	}
	return result, nil
}

// updateAnalysis changes an analysis's schedule on a fresh read, so nothing else it holds goes stale.
func (r *Refresher) updateAnalysis(ctx context.Context, workspaceID, id int64, change func(*entities.RefreshSchedule)) (entities.RefreshSchedule, error) {
	var out entities.RefreshSchedule
	err := r.tx.Execute(ctx, func(ctx context.Context) error {
		a, err := r.analysisRepo.Get(ctx, workspaceID, id)
		if err != nil {
			return err
		}
		change(&a.Schedule)
		out = a.Schedule
		return r.analysisRepo.Update(ctx, a)
	})
	return out, err
}

func (r *Refresher) updateSource(ctx context.Context, workspaceID, id int64, change func(*entities.RefreshSchedule)) (entities.RefreshSchedule, error) {
	var out entities.RefreshSchedule
	err := r.tx.Execute(ctx, func(ctx context.Context) error {
		d, err := r.sources.Get(ctx, workspaceID, id)
		if err != nil {
			return err
		}
		change(&d.Schedule)
		out = d.Schedule
		return r.sources.Update(ctx, d)
	})
	return out, err
}

func firstLine(message string) string {
	m := strings.TrimSpace(message)
	if m == "" {
		return "Refresh failed"
	}
	if i := strings.IndexByte(m, '\n'); i > 0 {
		return m[:i]
	}
	return m
}

// Wait waits for the scheduled refreshes started by sweeps to end, or for ctx. Cancel the sweeps'
// context first to stop them early.
func (r *Refresher) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
