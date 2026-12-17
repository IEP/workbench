package refresh

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
)

// due is a table whose scheduled refresh is due.
type due struct {
	workspaceID int64
	table       string
	scheduledBy null.Int
	target
}

// errInactive: whoever set a schedule may no longer act in the workspace.
var errInactive = errors.New("inactive")

// Sweep refreshes everything due at now and waits for those runs; returns how many started.
// Cancelling ctx stops them.
func (r *Refresher) Sweep(ctx context.Context, now time.Time) int {
	return r.sweep(ctx, now, true)
}

// sweep starts a refresh for each table due at now and returns how many started. Each runs on its own
// goroutine, at most maxParallel at once and one per workspace, so a slow source holds up neither
// other workspaces nor the next sweep. Whatever is still busy waits for a later sweep.
//
// Runs outside any request, so each run re-checks that whoever set the schedule is still an active
// editor of the workspace and acts with their access; if they aren't, the schedule is cleared.
//
// The runs outlive sweep unless wait is set: cancel ctx to stop them and call Wait to see them end.
func (r *Refresher) sweep(ctx context.Context, now time.Time, wait bool) int {
	list, err := r.due(ctx, now)
	if err != nil {
		if ctx.Err() == nil {
			r.log.Warn("list scheduled refreshes", "err", err)
		}
		return 0
	}
	var started sync.WaitGroup
	n := 0
	for _, d := range list {
		ok, full := r.claim(d.workspaceID)
		if full {
			break // the rest wait for the next sweep
		}
		if !ok {
			continue
		}
		n++
		r.wg.Add(1)
		started.Add(1)
		go func() {
			defer r.wg.Done()
			defer started.Done()
			defer r.releaseClaim(d.workspaceID)
			r.run(ctx, d)
			if fn := r.onRun.Load(); fn != nil {
				(*fn)(d.workspaceID)
			}
		}()
	}
	if wait {
		started.Wait()
	}
	return n
}

// claim takes a slot for a run in the workspace: ok false while the workspace is busy, full while
// every slot is.
func (r *Refresher) claim(workspaceID int64) (ok, full bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running >= maxParallel {
		return false, true
	}
	if r.busy[workspaceID] {
		return false, false
	}
	r.running++
	r.busy[workspaceID] = true
	return true, false
}

func (r *Refresher) releaseClaim(workspaceID int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.running--
	delete(r.busy, workspaceID)
}

// due lists what a sweep at now should refresh: scheduled snapshot imports (uploads have nothing to
// re-read) and table analyses whose interval has passed.
func (r *Refresher) due(ctx context.Context, now time.Time) ([]due, error) {
	sources, err := r.sources.Scheduled(ctx)
	if err != nil {
		return nil, fmt.Errorf("list scheduled imports: %w", err)
	}
	analyses, err := r.analysisRepo.Scheduled(ctx)
	if err != nil {
		return nil, fmt.Errorf("list scheduled analyses: %w", err)
	}
	var out []due
	for _, d := range sources {
		if !d.Definition.Valid || !d.Schedule.Due(d.RefreshedAt, now) {
			continue
		}
		out = append(out, due{
			workspaceID: d.WorkspaceID, table: d.TableName, scheduledBy: d.Schedule.ScheduledBy,
			target: target{sourceID: d.ID},
		})
	}
	for _, a := range analyses {
		if a.Materialization != entities.MaterializeTable || !a.Schedule.Due(a.RefreshedAt, now) {
			continue
		}
		out = append(out, due{
			workspaceID: a.WorkspaceID, table: a.Name, scheduledBy: a.Schedule.ScheduledBy,
			target: target{analysisID: a.ID},
		})
	}
	return out, nil
}

func (r *Refresher) run(ctx context.Context, d due) {
	access, err := r.actAs(ctx, d)
	if errors.Is(err, errInactive) {
		r.unschedule(ctx, d, "Schedule stopped: whoever set it is no longer an active editor of this workspace")
		return
	}
	if err == nil {
		_, err = r.refresh(ctx, access, d.table, entities.TriggerSchedule)
	}
	if err != nil && ctx.Err() == nil {
		r.log.Info("scheduled refresh failed", "table", d.table, "workspace_id", d.workspaceID, "err", err)
	}
}

// actAs is the access of whoever set the schedule, if they're still an active editor of the
// workspace (errInactive otherwise). As with sessions and tokens, a disabled or deleted account acts no
// more.
func (r *Refresher) actAs(ctx context.Context, d due) (entities.WorkspaceAccess, error) {
	if !d.scheduledBy.Valid {
		return entities.WorkspaceAccess{}, errInactive
	}
	u, err := r.users.Get(ctx, d.scheduledBy.Int64)
	if errors.Is(err, entities.ErrNotFound) || (err == nil && u.Disabled) {
		return entities.WorkspaceAccess{}, errInactive
	} else if err != nil {
		return entities.WorkspaceAccess{}, err
	}
	access, err := r.workspaces.Require(ctx, d.workspaceID, entities.Caller{UserID: u.ID, Username: u.Username}, entities.RoleEditor)
	if k := apperr.KindOf(err); k == apperr.KindNotFound || k == apperr.KindForbidden {
		return access, errInactive
	}
	return access, err
}

func (r *Refresher) unschedule(ctx context.Context, d due, why string) {
	at := entities.Now()
	reset := func(s *entities.RefreshSchedule) {
		*s = entities.RefreshSchedule{AttemptAt: null.TimeFrom(at), Error: null.StringFrom(why)}
	}
	var err error
	if d.analysisID != 0 {
		_, err = r.updateAnalysis(ctx, d.workspaceID, d.analysisID, reset)
	} else {
		_, err = r.updateSource(ctx, d.workspaceID, d.sourceID, reset)
	}
	if err != nil && !errors.Is(err, entities.ErrNotFound) && ctx.Err() == nil {
		r.log.Warn("clear schedule", "table", d.table, "err", err)
	}
}
