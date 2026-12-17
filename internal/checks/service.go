// Package checks keeps data checks: assertions on workspace tables (not null, unique, accepted values,
// row count, freshness, or SQL returning the failing rows). They run after each refresh of their table
// and on demand, in read-only sessions. While a check of severity error fails, the refreshes of what
// reads its table are held back (refresh.Checks); status changes are posted to the workspace's webhook.
package checks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
)

const (
	// Failing rows kept with a result.
	sampleRows = 5
	// Runs kept per check.
	keepRuns = 50
	// HistoryLimit is the most runs Runs returns.
	HistoryLimit = keepRuns
	// The longest a check's queries may take, when the server sets no query limit.
	defaultTimeout = 60 * time.Second
)

// Service keeps the checks and runs them.
type Service struct {
	repo     domain.CheckRepo
	analyses domain.AnalysisRepo
	sources  domain.DataSourceRepo
	catalog  *analysis.Catalog
	engine   *duck.Engine
	box      *auth.SecretBox
	log      *slog.Logger
	timeout  time.Duration
	now      func() time.Time

	// Webhook deliveries: the addresses they may reach (nil: any), the client, retries.
	rule    func(net.IP) bool
	client  *http.Client
	retries []time.Duration
	lookup  func(ctx context.Context, host string) ([]net.IPAddr, error)
	// Deliveries in flight, cancelled by Close; none start after it (closed, under mu).
	mu         sync.Mutex
	closed     bool
	deliveries sync.WaitGroup
	stop       context.Context
	cancel     context.CancelFunc

	// Told after checks' results or the webhook's delivery status change.
	onChange atomic.Pointer[func(workspaceID int64)]
}

// NewService returns the checks service. rule decides which addresses webhooks may reach (nil allows
// every address).
func NewService(repo domain.CheckRepo, analyses domain.AnalysisRepo, sources domain.DataSourceRepo, catalog *analysis.Catalog,
	engine *duck.Engine, box *auth.SecretBox, cfg *config.Config, rule func(net.IP) bool, log *slog.Logger,
) *Service {
	timeout := time.Duration(cfg.Query.MaxExecutionTimeSeconds) * time.Second
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	stop, cancel := context.WithCancel(context.Background())
	return &Service{
		repo: repo, analyses: analyses, sources: sources, catalog: catalog, engine: engine, box: box, log: log,
		timeout: timeout, now: entities.Now, rule: rule, client: newClient(rule),
		retries: []time.Duration{time.Second, 5 * time.Second}, lookup: net.DefaultResolver.LookupIPAddr,
		stop: stop, cancel: cancel,
	}
}

// OnChange has fn called after checks' results, or the webhook's delivery status, change. fn must not
// block.
func (s *Service) OnChange(fn func(workspaceID int64)) { s.onChange.Store(&fn) }

func (s *Service) changed(workspaceID int64) {
	if fn := s.onChange.Load(); fn != nil {
		(*fn)(workspaceID)
	}
}

// Close cancels the webhook deliveries in flight and waits for them to end.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	s.deliveries.Wait()
}

// List is the workspace's checks, or one table's when table is set.
func (s *Service) List(ctx context.Context, access entities.WorkspaceAccess, table string) ([]entities.DataCheck, error) {
	if t := strings.TrimSpace(table); t != "" {
		return s.repo.OfTable(ctx, access.WorkspaceID(), t)
	}
	return s.repo.List(ctx, access.WorkspaceID())
}

// Get is one check.
func (s *Service) Get(ctx context.Context, access entities.WorkspaceAccess, id int64) (entities.DataCheck, error) {
	c, err := s.repo.Get(ctx, access.WorkspaceID(), id)
	if errors.Is(err, entities.ErrNotFound) {
		return c, apperr.NotFound("No check %d in this workspace", id)
	}
	return c, err
}

// Add adds a check on a table or analysis and runs it once.
func (s *Service) Add(ctx context.Context, access entities.WorkspaceAccess, def entities.DataCheck) (entities.DataCheck, error) {
	c, err := s.validate(ctx, access, def)
	if err != nil {
		return c, err
	}
	now := s.now()
	c.ID, c.WorkspaceID, c.CreatedBy, c.CreatedAt, c.UpdatedAt = 0, access.WorkspaceID(), null.IntFrom(access.UserID), now, now
	c.Latest = entities.CheckResult{}
	if c.ID, err = s.repo.Create(ctx, c); err != nil {
		return c, err
	}
	out, err := s.run(ctx, access, []entities.DataCheck{c}, entities.TriggerManual)
	if err != nil || len(out) == 0 {
		return c, err
	}
	return out[0], nil
}

// Update changes a check's kind, parameters or severity (not its table) and runs it again.
func (s *Service) Update(ctx context.Context, access entities.WorkspaceAccess, id int64, def entities.DataCheck) (entities.DataCheck, error) {
	old, err := s.Get(ctx, access, id)
	if err != nil {
		return old, err
	}
	def.Table = old.Table
	c, err := s.validate(ctx, access, def)
	if err != nil {
		return c, err
	}
	c.ID, c.WorkspaceID, c.CreatedBy, c.CreatedAt, c.UpdatedAt, c.Latest = old.ID, old.WorkspaceID, old.CreatedBy, old.CreatedAt, s.now(), old.Latest
	if err := s.repo.Update(ctx, c); err != nil {
		return c, err
	}
	out, err := s.run(ctx, access, []entities.DataCheck{c}, entities.TriggerManual)
	if err != nil || len(out) == 0 {
		return c, err
	}
	return out[0], nil
}

// Remove deletes a check with its history.
func (s *Service) Remove(ctx context.Context, access entities.WorkspaceAccess, id int64) error {
	if _, err := s.Get(ctx, access, id); err != nil {
		return err
	}
	if err := s.repo.Delete(ctx, access.WorkspaceID(), id); err != nil {
		return err
	}
	s.changed(access.WorkspaceID())
	return nil
}

// Runs are a check's latest results, newest first.
func (s *Service) Runs(ctx context.Context, access entities.WorkspaceAccess, id int64, limit int) ([]entities.CheckRun, error) {
	if _, err := s.Get(ctx, access, id); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > HistoryLimit {
		limit = HistoryLimit
	}
	return s.repo.Runs(ctx, id, limit)
}

// validate normalizes a definition and checks it against the table: the table exists (and isn't a
// parameterized analysis), and its queries bind (the columns exist, a custom SQL is one SELECT).
func (s *Service) validate(ctx context.Context, access entities.WorkspaceAccess, def entities.DataCheck) (entities.DataCheck, error) {
	c, err := normalize(def)
	if err != nil {
		return c, err
	}
	engine, err := s.catalog.Engine(ctx, access, c.Table)
	if err != nil {
		return c, err
	}
	switch engine {
	case "":
		return c, apperr.NotFound("No table named '%s'", c.Table)
	case analysis.EngineMacro:
		return c, apperr.Invalid("'%s' takes parameters; checks run on tables and views", c.Table)
	}
	if c.Kind == entities.CheckSQL {
		var params []string
		err := s.engine.Session(ctx, access.WorkspaceID(), duck.ReadOnly, func(_ context.Context, ses *duck.Session) error {
			var err error
			params, err = ses.ParamNames(c.Params.SQL)
			return err
		})
		if apperr.KindOf(err) == apperr.KindForbidden {
			return c, apperr.Invalid("A check's SQL must be one SELECT returning the failing rows")
		} else if err != nil {
			return c, err
		}
		if len(params) > 0 {
			return c, errParams
		}
	}
	if err := s.engine.Validate(ctx, access.WorkspaceID(), duck.ReadOnly, probe(c)); err != nil {
		return c, err
	}
	if c.Kind == entities.CheckFreshness && len(c.Params.Columns) == 0 {
		if _, ok, err := s.refreshedAt(ctx, access.WorkspaceID(), c.Table); err != nil {
			return c, err
		} else if !ok {
			return c, apperr.Invalid("The workbench doesn't know when '%s' was last built (it isn't an import or a table "+
				"analysis); name a timestamp column to check instead", c.Table)
		}
	}
	return c, nil
}

// Run runs checks now: one (id), a table's, or, with neither, every check in the workspace.
func (s *Service) Run(ctx context.Context, access entities.WorkspaceAccess, table string, id int64) ([]entities.DataCheck, error) {
	var list []entities.DataCheck
	if id != 0 {
		c, err := s.Get(ctx, access, id)
		if err != nil {
			return nil, err
		}
		list = []entities.DataCheck{c}
	} else {
		var err error
		if list, err = s.List(ctx, access, table); err != nil {
			return nil, err
		}
	}
	return s.run(ctx, access, list, entities.TriggerManual)
}

// AfterRefresh runs table's checks after a rebuild and sums them up (refresh.Checks).
func (s *Service) AfterRefresh(ctx context.Context, access entities.WorkspaceAccess, table string, trigger entities.CheckTrigger) string {
	list, err := s.repo.OfTable(ctx, access.WorkspaceID(), table)
	if err != nil {
		s.log.Warn("list checks", "table", table, "err", err)
		return ""
	}
	if len(list) == 0 {
		return ""
	}
	out, err := s.run(ctx, access, list, trigger)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("run checks", "table", table, "err", err)
		}
		return ""
	}
	return Summarize(out)
}

// Summarize is a line about checks' latest results: "checks: 3 passed" or "checks: 1 of 3 failing".
func Summarize(list []entities.DataCheck) string {
	failing := 0
	for _, c := range list {
		if c.Latest.Status.Failing() {
			failing++
		}
	}
	if failing == 0 {
		return fmt.Sprintf("checks: %d passed", len(list))
	}
	return fmt.Sprintf("checks: %d of %d failing", failing, len(list))
}

// run runs each check, records the results and posts those whose outcome changed to the webhook. A
// run cut short by ctx isn't recorded.
func (s *Service) run(ctx context.Context, access entities.WorkspaceAccess, list []entities.DataCheck, trigger entities.CheckTrigger) ([]entities.DataCheck, error) {
	out := make([]entities.DataCheck, 0, len(list))
	var turned []transition
	for _, c := range list {
		res := s.evaluate(ctx, access, c)
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if err := s.repo.Record(context.WithoutCancel(ctx), entities.CheckRun{CheckID: c.ID, Trigger: trigger, CheckResult: res}, keepRuns); err != nil {
			return out, err
		}
		was := c.Latest.Status
		c.Latest = res
		out = append(out, c)
		// A first run that passes isn't news; one that fails is.
		if res.Status.Failing() != was.Failing() && (was != "" || res.Status.Failing()) {
			turned = append(turned, transition{check: c, was: was})
		}
	}
	if len(out) > 0 {
		s.changed(access.WorkspaceID())
	}
	if len(turned) > 0 {
		s.notify(access.Workspace, turned)
	}
	return out, nil
}

// evaluate runs one check against its table.
func (s *Service) evaluate(ctx context.Context, access entities.WorkspaceAccess, c entities.DataCheck) entities.CheckResult {
	start := time.Now()
	res := entities.CheckResult{RanAt: s.now(), Sample: []string{}}
	err := s.measure(ctx, access, c, &res)
	res.Duration = time.Since(start)
	if err != nil {
		res.Status, res.Error, res.FailingRows, res.Observed, res.Sample = entities.CheckErrored, null.StringFrom(firstLine(err)), null.Int{}, null.String{}, []string{}
	}
	return res
}

// measure fills in res's status and what was found.
func (s *Service) measure(ctx context.Context, access entities.WorkspaceAccess, c entities.DataCheck, res *entities.CheckResult) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if _, err := normalize(c); err != nil {
		return err
	}
	ws := access.WorkspaceID()
	if sqlText, ok := failingRows(c); ok {
		var n int64
		if err := s.engine.Session(ctx, ws, duck.ReadOnly, func(ctx context.Context, ses *duck.Session) error {
			return ses.QueryRow(ctx, "SELECT count(*) FROM "+duck.Subquery(sqlText), nil, &n)
		}); err != nil {
			return err
		}
		res.FailingRows, res.Status = null.IntFrom(n), entities.CheckPass
		if n == 0 {
			return nil
		}
		res.Status = entities.CheckFail
		// Each failing row as a JSON object: any column types, one VARCHAR to stream.
		sample := fmt.Sprintf("SELECT CAST(to_json(f) AS VARCHAR) FROM %s AS f LIMIT %d", duck.Subquery(sqlText), sampleRows)
		return s.engine.Session(ctx, ws, duck.ReadOnly, func(ctx context.Context, ses *duck.Session) error {
			return ses.Stream(ctx, sample, nil, func(v string) bool {
				res.Sample = append(res.Sample, v)
				return true
			})
		})
	}
	p := c.Params
	switch c.Kind {
	case entities.CheckRowCount:
		var n int64
		if err := s.engine.Session(ctx, ws, duck.ReadOnly, func(ctx context.Context, ses *duck.Session) error {
			return ses.QueryRow(ctx, "SELECT count(*) FROM "+duck.Ident(c.Table), nil, &n)
		}); err != nil {
			return err
		}
		res.Observed = null.StringFrom(fmt.Sprintf("%d rows", n))
		res.Status = entities.CheckPass
		if (p.MinRows.Valid && n < p.MinRows.Int64) || (p.MaxRows.Valid && n > p.MaxRows.Int64) {
			res.Status = entities.CheckFail
		}
		return nil
	case entities.CheckFreshness:
		var latest time.Time
		if len(p.Columns) == 1 {
			var t sql.NullTime
			if err := s.engine.Session(ctx, ws, duck.ReadOnly, func(ctx context.Context, ses *duck.Session) error {
				return ses.QueryRow(ctx, freshnessSQL(c), nil, &t)
			}); err != nil {
				return err
			}
			if !t.Valid {
				res.Status, res.Observed = entities.CheckFail, null.StringFrom("no "+p.Columns[0]+" values")
				return nil
			}
			latest = t.Time
		} else {
			at, ok, err := s.refreshedAt(ctx, ws, c.Table)
			if err != nil {
				return err
			}
			if !ok {
				return apperr.Invalid("The workbench doesn't know when '%s' was last built", c.Table)
			}
			latest = at
		}
		age := s.now().Sub(latest)
		res.Observed = null.StringFrom(fmt.Sprintf("%s old (%s)", roundAge(age), latest.UTC().Format("2006-01-02 15:04:05")))
		res.Status = entities.CheckPass
		if age > time.Duration(p.MaxAgeMinutes.Int64)*time.Minute {
			res.Status = entities.CheckFail
		}
		return nil
	}
	return apperr.Invalid("Unknown check kind %q", c.Kind)
}

// refreshedAt is when the workbench last built table: an import's last read, a table analysis's last
// refresh; ok false for anything else.
func (s *Service) refreshedAt(ctx context.Context, workspaceID int64, table string) (time.Time, bool, error) {
	if a, err := s.analyses.ByName(ctx, workspaceID, table); err == nil {
		if a.Materialization != entities.MaterializeTable {
			return time.Time{}, false, nil
		}
		if a.RefreshedAt.Valid {
			return a.RefreshedAt.Time, true, nil
		}
		return a.UpdatedAt, true, nil
	} else if !errors.Is(err, entities.ErrNotFound) {
		return time.Time{}, false, err
	}
	d, err := s.sources.ByTable(ctx, workspaceID, table)
	if errors.Is(err, entities.ErrNotFound) {
		return time.Time{}, false, nil
	} else if err != nil {
		return time.Time{}, false, err
	}
	if d.RefreshedAt.Valid {
		return d.RefreshedAt.Time, true, nil
	}
	return d.CreatedAt, true, nil
}

func roundAge(d time.Duration) string {
	switch {
	case d < 0:
		return "0m"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd", int(d.Hours())/24)
}

func firstLine(err error) string {
	m := strings.TrimSpace(err.Error())
	if i := strings.IndexByte(m, '\n'); i > 0 {
		m = m[:i]
	}
	if m == "" {
		return "Check failed to run"
	}
	return m
}
