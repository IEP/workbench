package refresh

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/query"
	"github.com/IEP/workbench/internal/store"
	"github.com/IEP/workbench/internal/workspace"
)

// fakeImports stands in for the imports: a refresh waits for release (if set), then reports 42 rows.
type fakeImports struct {
	calls   atomic.Int32
	release chan struct{}
}

func (f *fakeImports) RefreshSource(ctx context.Context, _ entities.WorkspaceAccess, _ int64) (entities.DataSource, error) {
	f.calls.Add(1)
	if f.release != nil {
		select {
		case <-f.release:
		case <-ctx.Done():
			return entities.DataSource{}, ctx.Err()
		}
	}
	return entities.DataSource{RowCount: null.IntFrom(42)}, nil
}

type env struct {
	ctx context.Context
	// sweeps is the context scheduled runs get; stopSweeps cancels it, as shutdown does.
	sweeps     context.Context
	stopSweeps context.CancelFunc

	access    entities.WorkspaceAccess
	queries   *query.Service
	analyses  *analysis.Service
	sources   *store.DataSourceRepo
	users     *store.UserRepo
	members   *store.WorkspaceRepo
	locks     *workspace.TableLocks
	imports   *fakeImports
	refresher *Refresher
	refs      *store.ReferenceRepo
}

// setup is a workspace on a real embedded DuckDB engine with a fresh metadata store, both in temporary
// directories.
func setup(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	cfg := &config.Config{
		DataDir: t.TempDir(),
		DuckDB:  config.DuckDB{MemoryLimitBytes: 256 << 20, Threads: 2, IdleClose: time.Hour, MaxExecutionTimeSeconds: 60},
		Query:   config.Query{MaxResultRows: 1000, MaxExecutionTimeSeconds: 30, MaxExportRows: 100, MaxExportBytes: 1 << 20, WarnRows: 50},
	}
	log := slog.New(slog.DiscardHandler)
	engine := duck.New(cfg, log)
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "wb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	users, workspaces := store.NewUserRepo(db), store.NewWorkspaceRepo(db)
	uid, err := users.Create(ctx, entities.User{Username: "sam", DisplayName: "Sam", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	wss := workspace.NewService(db.Tx(), workspaces, users, engine, log)
	ws, err := wss.CreateFor(ctx, uid, "Test")
	if err != nil {
		t.Fatal(err)
	}

	sources, analyses := store.NewDataSourceRepo(db), store.NewAnalysisRepo(db)
	refs := store.NewReferenceRepo(db)
	catalog := analysis.NewCatalog(engine, sources, analyses, store.NewCubeRepo(db), store.NewTableNoteRepo(db), refs)
	locks := workspace.NewTableLocks()
	svc := analysis.NewService(engine, cfg, analysis.NewDependencies(engine), catalog, db.Tx(), analyses, sources,
		store.NewCellRepo(db), locks)
	imports := &fakeImports{}
	r := NewRefresher(svc, analyses, sources, users, wss, imports, db.Tx(), log)
	sweeps, stop := context.WithCancel(ctx)
	t.Cleanup(func() {
		stop()
		_ = r.Wait(context.Background())
	})
	return env{
		ctx: ctx, sweeps: sweeps, stopSweeps: stop, access: entities.WorkspaceAccess{Workspace: ws, UserID: uid, Role: entities.RoleOwner},
		queries: query.NewService(engine, cfg), analyses: svc, sources: sources, users: users, members: workspaces,
		locks: locks, imports: imports, refresher: r, refs: refs,
	}
}

func (e env) sql(t *testing.T, stmts ...string) {
	t.Helper()
	for _, s := range stmts {
		if _, err := e.queries.RunSmall(e.ctx, e.access, s, nil); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

// rows is a query result as TSV lines.
func (e env) rows(t *testing.T, sql string) string {
	t.Helper()
	res, err := e.queries.RunSmall(e.ctx, e.access, sql, nil)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	cells, err := res.Strings()
	if err != nil {
		t.Fatal(err)
	}
	lines := make([]string, len(cells))
	for i, row := range cells {
		vals := make([]string, len(row))
		for j, c := range row {
			vals[j] = c.Text
		}
		lines[i] = strings.Join(vals, "\t")
	}
	return strings.Join(lines, "\n")
}

// source adds an import record (and its table): pasted when definition is empty, else a snapshot.
func TestReferenceTablesAreNotScheduled(t *testing.T) {
	e := setup(t)
	e.source(t, "codes", `{"url":"https://example.com/codes.csv"}`)
	if _, err := e.refs.Create(e.ctx, entities.ReferenceTable{WorkspaceID: e.access.WorkspaceID(), Table: "codes", CreatedAt: entities.Now()}); err != nil {
		t.Fatal(err)
	}
	_, err := e.refresher.Schedule(e.ctx, e.access, "codes", null.IntFrom(60))
	wantKind(t, err, apperr.KindConflict, "lose its edits")
	// Clearing a schedule is always allowed.
	if _, err := e.refresher.Schedule(e.ctx, e.access, "codes", null.Int{}); err != nil {
		t.Fatal(err)
	}
}

func (e env) source(t *testing.T, table, definition string) entities.DataSource {
	t.Helper()
	e.sql(t, "CREATE TABLE "+duck.Ident(table)+" (k VARCHAR, v BIGINT)", "INSERT INTO "+duck.Ident(table)+" VALUES ('a', 1), ('b', 2)")
	d := entities.DataSource{
		WorkspaceID: e.access.WorkspaceID(), TableName: table, Kind: "paste", CreatedAt: entities.Now(),
		RefreshedAt: null.TimeFrom(entities.Now()),
	}
	if definition != "" {
		d.Kind, d.Definition = "url", null.StringFrom(definition)
	}
	id, err := e.sources.Create(e.ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	d.ID = id
	return d
}

func (e env) schedule(t *testing.T, table string) entities.RefreshSchedule {
	t.Helper()
	d, err := e.sources.ByTable(e.ctx, e.access.WorkspaceID(), table)
	if err == nil {
		return d.Schedule
	}
	a, err := e.analyses.ByName(e.ctx, e.access, table)
	if err != nil {
		t.Fatal(err)
	}
	return a.Schedule
}

func wantKind(t *testing.T, err error, kind apperr.Kind, contains string) {
	t.Helper()
	if err == nil || apperr.KindOf(err) != kind || !strings.Contains(err.Error(), contains) {
		t.Fatalf("want kind %d containing %q, got %v", kind, contains, err)
	}
}

func TestDueTablesRefreshAndFailuresAreRecorded(t *testing.T) {
	e := setup(t)
	e.source(t, "sch_src", "")
	// Refreshes fine while sch_src has two rows, fails once it has more.
	if _, err := e.analyses.Create(e.ctx, e.access, analysis.NewAnalysis{
		Name: "sch_total",
		SQL:  "SELECT CASE WHEN count(*) > 2 THEN error('too many rows') ELSE 0 END AS ok, count(*) AS n FROM sch_src", Materialization: entities.MaterializeTable,
	}); err != nil {
		t.Fatal(err)
	}
	r := e.refresher
	_, err := r.Schedule(e.ctx, e.access, "sch_total", null.IntFrom(3))
	wantKind(t, err, apperr.KindInvalid, "Refresh every 5 to 10080 minutes, or never")
	_, err = r.Schedule(e.ctx, e.access, "sch_src", null.IntFrom(60))
	wantKind(t, err, apperr.KindInvalid, "Uploaded files can't be refreshed")
	_, err = r.Schedule(e.ctx, e.access, "nope", null.IntFrom(60))
	wantKind(t, err, apperr.KindNotFound, "'nope' is neither an import nor an analysis")
	s, err := r.Schedule(e.ctx, e.access, " sch_total ", null.IntFrom(15))
	if err != nil || s.EveryMinutes.Int64 != 15 || s.ScheduledBy.Int64 != e.access.UserID {
		t.Fatalf("schedule: %+v %v", s, err)
	}

	now := time.Now().UTC()
	if n := r.Sweep(e.sweeps, now); n != 0 {
		t.Fatalf("just created: not due yet, started %d", n)
	}
	if n := r.Sweep(e.sweeps, now.Add(16*time.Minute)); n != 1 {
		t.Fatalf("due: started %d", n)
	}
	if s := e.schedule(t, "sch_total"); !s.AttemptAt.Valid || s.Error.Valid {
		t.Fatalf("after a good run: %+v", s)
	}
	// Attempts are stamped with the real clock, so 10 minutes on is within the 15-minute interval.
	if n := r.Sweep(e.sweeps, now.Add(10*time.Minute)); n != 0 {
		t.Fatalf("attempted just now, started %d", n)
	}

	e.sql(t, "INSERT INTO sch_src VALUES ('c', 3)")
	if n := r.Sweep(e.sweeps, now.Add(2*time.Hour)); n != 1 {
		t.Fatalf("due again: started %d", n)
	}
	if s := e.schedule(t, "sch_total"); !strings.Contains(s.Error.String, "too many rows") {
		t.Fatalf("failure not recorded: %+v", s)
	}
	// By hand, by name: same error, still recorded; the old data stays in place.
	_, err = r.Refresh(e.ctx, e.access, "sch_total")
	wantKind(t, err, apperr.KindInvalid, "too many rows")
	if got := e.rows(t, "SELECT ok, n FROM sch_total"); got != "0\t2" {
		t.Fatalf("old data: %q", got)
	}
	// Another rebuild running isn't an attempt.
	before := e.schedule(t, "sch_total")
	release, _ := e.locks.Acquire(e.access.WorkspaceID(), "sch_total")
	_, err = r.Refresh(e.ctx, e.access, "sch_total")
	release()
	wantKind(t, err, apperr.KindConflict, "is being refreshed")
	if after := e.schedule(t, "sch_total"); !after.AttemptAt.Time.Equal(before.AttemptAt.Time) {
		t.Fatalf("conflict recorded as an attempt: %+v → %+v", before, after)
	}

	if s, err := r.Schedule(e.ctx, e.access, "sch_total", null.Int{}); err != nil || s.EveryMinutes.Valid || s.ScheduledBy.Valid {
		t.Fatalf("clear: %+v %v", s, err)
	}
	if n := r.Sweep(e.sweeps, now.Add(72*time.Hour)); n != 0 {
		t.Fatalf("nothing scheduled any more, started %d", n)
	}
}

func TestSnapshotImportsRefreshThroughTheImports(t *testing.T) {
	e := setup(t)
	e.source(t, "snap", `{"url":"https://example.com/x.csv"}`)
	if _, err := e.analyses.Create(e.ctx, e.access, analysis.NewAnalysis{Name: "a_view", SQL: "SELECT 1"}); err != nil {
		t.Fatal(err)
	}
	r := e.refresher
	_, err := r.Schedule(e.ctx, e.access, "a_view", null.IntFrom(60))
	wantKind(t, err, apperr.KindInvalid, "only table analyses refresh")
	_, err = r.Refresh(e.ctx, e.access, "a_view")
	wantKind(t, err, apperr.KindInvalid, "nothing to refresh")

	msg, err := r.Refresh(e.ctx, e.access, "snap")
	if err != nil || msg != "Refreshed snap: 42 rows" {
		t.Fatalf("refresh: %q %v", msg, err)
	}
	if _, err := r.Schedule(e.ctx, e.access, "snap", null.IntFrom(30)); err != nil {
		t.Fatal(err)
	}
	if n := r.Sweep(e.sweeps, time.Now().UTC().Add(31*time.Minute)); n != 1 || e.imports.calls.Load() != 2 {
		t.Fatalf("started %d, imports called %d times", n, e.imports.calls.Load())
	}
}

func TestARemovedOrDisabledEditorsScheduleStops(t *testing.T) {
	e := setup(t)
	eve, err := e.users.Create(e.ctx, entities.User{Username: "eve", DisplayName: "Eve", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.members.PutMembership(e.ctx, entities.Membership{WorkspaceID: e.access.WorkspaceID(), UserID: eve, Role: entities.RoleEditor}); err != nil {
		t.Fatal(err)
	}
	asEve := e.access
	asEve.UserID, asEve.Role = eve, entities.RoleEditor
	e.source(t, "ev_src", "")
	if _, err := e.analyses.Create(e.ctx, asEve, analysis.NewAnalysis{
		Name: "ev_total", SQL: "SELECT count(*) AS n FROM ev_src",
		Materialization: entities.MaterializeTable,
	}); err != nil {
		t.Fatal(err)
	}
	r := e.refresher
	if _, err := r.Schedule(e.ctx, asEve, "ev_total", null.IntFrom(15)); err != nil {
		t.Fatal(err)
	}
	later := time.Now().UTC().Add(20 * time.Minute)
	if n := r.Sweep(e.sweeps, later); n != 1 || e.schedule(t, "ev_total").Error.Valid {
		t.Fatalf("started %d, schedule %+v", n, e.schedule(t, "ev_total"))
	}

	// Eve leaves; her schedule mustn't go on running the workspace's SQL.
	if err := e.members.DeleteMembership(e.ctx, e.access.WorkspaceID(), eve); err != nil {
		t.Fatal(err)
	}
	if n := r.Sweep(e.sweeps, later.Add(time.Hour)); n != 1 {
		t.Fatalf("started %d", n)
	}
	stopped := func() {
		t.Helper()
		s := e.schedule(t, "ev_total")
		if s.EveryMinutes.Valid || s.ScheduledBy.Valid || !strings.Contains(s.Error.String, "no longer an active editor") {
			t.Fatalf("schedule not stopped: %+v", s)
		}
	}
	stopped()
	if n := r.Sweep(e.sweeps, later.Add(24*time.Hour)); n != 0 {
		t.Fatalf("started %d", n)
	}

	// A disabled account keeps its memberships; its schedules stop all the same.
	if _, err := r.Schedule(e.ctx, e.access, "ev_total", null.IntFrom(15)); err != nil {
		t.Fatal(err)
	}
	sam, err := e.users.Get(e.ctx, e.access.UserID)
	if err != nil {
		t.Fatal(err)
	}
	sam.Disabled = true
	if err := e.users.Update(e.ctx, sam); err != nil {
		t.Fatal(err)
	}
	if n := r.Sweep(e.sweeps, later.Add(48*time.Hour)); n != 1 {
		t.Fatalf("started %d", n)
	}
	stopped()
}

func TestStopCancelsRunningRefreshesWithoutRecordingThem(t *testing.T) {
	e := setup(t)
	e.imports.release = make(chan struct{}) // never released: the refresh runs until cancelled
	d := e.source(t, "slow", `{"url":"https://example.com/x.csv"}`)
	r := e.refresher
	if _, err := r.Schedule(e.ctx, e.access, "slow", null.IntFrom(5)); err != nil {
		t.Fatal(err)
	}
	if n := r.sweep(e.sweeps, time.Now().UTC().Add(time.Hour), false); n != 1 {
		t.Fatalf("started %d", n)
	}
	for e.imports.calls.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	// The workspace is busy: nothing else of it starts meanwhile.
	if n := r.sweep(e.sweeps, time.Now().UTC().Add(time.Hour), false); n != 0 {
		t.Fatalf("second run of a busy workspace: started %d", n)
	}
	e.stopSweeps()
	ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
	defer cancel()
	if err := r.Wait(ctx); err != nil {
		t.Fatalf("wait: %v", err)
	}
	got, err := e.sources.Get(e.ctx, e.access.WorkspaceID(), d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Schedule.AttemptAt.Valid || !got.Schedule.EveryMinutes.Valid {
		t.Fatalf("shutdown changed the schedule: %+v", got.Schedule)
	}
}
