package checks

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/netaddr"
	"github.com/IEP/workbench/internal/query"
	"github.com/IEP/workbench/internal/refresh"
	"github.com/IEP/workbench/internal/registry"
	"github.com/IEP/workbench/internal/store"
	"github.com/IEP/workbench/internal/workspace"
)

type env struct {
	ctx       context.Context
	access    entities.WorkspaceAccess
	queries   *query.Service
	analyses  *analysis.Service
	catalog   *analysis.Catalog
	sources   *store.DataSourceRepo
	repo      *store.CheckRepo
	checks    *Service
	refresher *refresh.Refresher
	registry  *registry.Service
	clock     *time.Time
}

// setup is a workspace on a real embedded DuckDB engine with a fresh metadata store, the checks wired
// into the refresher and the catalog as the server wires them. Webhooks may reach any address.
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
	catalog := analysis.NewCatalog(engine, sources, analyses, store.NewCubeRepo(db), store.NewTableNoteRepo(db), store.NewReferenceRepo(db))
	svc := analysis.NewService(engine, cfg, analysis.NewDependencies(engine), catalog, db.Tx(), analyses, sources,
		store.NewCellRepo(db), workspace.NewTableLocks())
	repo := store.NewCheckRepo(db)
	checks := NewService(repo, analyses, sources, catalog, engine, auth.NewSecretBox(cfg, log), cfg, nil, log)
	checks.retries = []time.Duration{time.Millisecond, time.Millisecond}
	clock := time.Now().UTC()
	e := env{
		ctx: ctx, access: entities.WorkspaceAccess{Workspace: ws, UserID: uid, Role: entities.RoleOwner},
		queries: query.NewService(engine, cfg), analyses: svc, catalog: catalog, sources: sources, repo: repo, checks: checks,
		clock: &clock,
	}
	checks.now = func() time.Time { return *e.clock }
	t.Cleanup(checks.Close)
	r := refresh.NewRefresher(svc, analyses, sources, users, wss, nil, db.Tx(), log)
	r.UseChecks(checks)
	catalog.Track(repo)
	e.refresher = r
	e.registry = registry.NewService(engine, catalog, store.NewEntityRepo(db), db.Tx())
	e.registry.UseChecks(checks)
	return e
}

func (e env) sql(t *testing.T, stmts ...string) {
	t.Helper()
	for _, s := range stmts {
		if _, err := e.queries.RunSmall(e.ctx, e.access, s, nil); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

func (e env) add(t *testing.T, c entities.DataCheck) entities.DataCheck {
	t.Helper()
	out, err := e.checks.Add(e.ctx, e.access, c)
	if err != nil {
		t.Fatalf("add %+v: %v", c, err)
	}
	return out
}

func wantKind(t *testing.T, err error, kind apperr.Kind, contains string) {
	t.Helper()
	if err == nil || apperr.KindOf(err) != kind || !strings.Contains(err.Error(), contains) {
		t.Fatalf("want kind %d containing %q, got %v", kind, contains, err)
	}
}

func TestEachKindPassesAndFails(t *testing.T) {
	e := setup(t)
	e.sql(t,
		"CREATE TABLE good (id INTEGER, status VARCHAR, ts TIMESTAMP)",
		"INSERT INTO good VALUES (1, 'open', now()::TIMESTAMP), (2, 'closed', now()::TIMESTAMP), (3, NULL, now()::TIMESTAMP)",
		"CREATE TABLE bad (id INTEGER, status VARCHAR, ts TIMESTAMP)",
		"INSERT INTO bad VALUES (1, 'open', TIMESTAMP '2001-01-01'), (1, 'lost', NULL), (NULL, 'weird', NULL)",
	)
	cases := []struct {
		name   string
		kind   entities.CheckKind
		params entities.CheckParams
		// Failing rows on bad (row-level kinds), or what's observed there.
		failing  int64
		observed string
	}{
		{"not null", entities.CheckNotNull, entities.CheckParams{Columns: []string{"id"}}, 1, ""},
		{"unique", entities.CheckUnique, entities.CheckParams{Columns: []string{"id"}}, 1, ""},
		{"accepted values", entities.CheckAcceptedValues, entities.CheckParams{Columns: []string{"status"}, Values: []string{"open", "closed"}}, 2, ""},
		{"row count", entities.CheckRowCount, entities.CheckParams{MaxRows: null.IntFrom(2)}, 0, "3 rows"},
		{"freshness column", entities.CheckFreshness, entities.CheckParams{Columns: []string{"ts"}, MaxAgeMinutes: null.IntFrom(60)}, 0, "old (2001-01-01"},
		{"sql", entities.CheckSQL, entities.CheckParams{SQL: "SELECT * FROM {t} WHERE id > 0 AND status = 'lost';"}, 1, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := c.params
			p.SQL = strings.ReplaceAll(p.SQL, "{t}", "good")
			if c.kind == entities.CheckRowCount {
				p.MaxRows = null.IntFrom(3)
			}
			ok := e.add(t, entities.DataCheck{Table: "good", Kind: c.kind, Params: p})
			if ok.Latest.Status != entities.CheckPass {
				t.Fatalf("on good: %+v", ok.Latest)
			}
			p = c.params
			p.SQL = strings.ReplaceAll(p.SQL, "{t}", "bad")
			bad := e.add(t, entities.DataCheck{Table: "bad", Kind: c.kind, Params: p})
			r := bad.Latest
			if r.Status != entities.CheckFail || r.Error.Valid {
				t.Fatalf("on bad: %+v", r)
			}
			if c.observed != "" {
				if !strings.Contains(r.Observed.String, c.observed) || r.FailingRows.Valid {
					t.Fatalf("observed: %+v", r)
				}
				return
			}
			if r.FailingRows.Int64 != c.failing || len(r.Sample) != int(c.failing) {
				t.Fatalf("failing rows: %+v", r)
			}
			var row map[string]any
			if err := json.Unmarshal([]byte(r.Sample[0]), &row); err != nil || len(row) == 0 {
				t.Fatalf("sample %q: %v", r.Sample[0], err)
			}
		})
	}
	runs, err := e.checks.Runs(e.ctx, e.access, 1, 0)
	if err != nil || len(runs) != 1 || runs[0].Trigger != entities.TriggerManual {
		t.Fatalf("history: %+v %v", runs, err)
	}
}

func TestDefinitionsAreValidated(t *testing.T) {
	e := setup(t)
	e.sql(t, "CREATE TABLE t (id INTEGER)", "CREATE MACRO m(x) AS TABLE SELECT x")
	add := func(c entities.DataCheck) error {
		_, err := e.checks.Add(e.ctx, e.access, c)
		return err
	}
	wantKind(t, add(entities.DataCheck{Table: "nope", Kind: entities.CheckNotNull, Params: entities.CheckParams{Columns: []string{"id"}}}),
		apperr.KindNotFound, "No table named 'nope'")
	wantKind(t, add(entities.DataCheck{Table: "m", Kind: entities.CheckRowCount, Params: entities.CheckParams{MinRows: null.IntFrom(1)}}),
		apperr.KindInvalid, "takes parameters")
	err := add(entities.DataCheck{Table: "t", Kind: entities.CheckNotNull, Params: entities.CheckParams{Columns: []string{"missing"}}})
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing column: %v", err)
	}
	wantKind(t, add(entities.DataCheck{Table: "t", Kind: entities.CheckSQL, Params: entities.CheckParams{SQL: "DELETE FROM t"}}),
		apperr.KindInvalid, "must be one SELECT")
	wantKind(t, add(entities.DataCheck{Table: "t", Kind: entities.CheckSQL, Params: entities.CheckParams{SQL: "SELECT * FROM t WHERE id = $id"}}),
		apperr.KindInvalid, "can't take parameters")
	wantKind(t, add(entities.DataCheck{Table: "t", Kind: entities.CheckRowCount}), apperr.KindInvalid, "needs a minimum")
	wantKind(t, add(entities.DataCheck{Table: "t", Kind: entities.CheckFreshness, Params: entities.CheckParams{MaxAgeMinutes: null.IntFrom(60)}}),
		apperr.KindInvalid, "name a timestamp column")
	wantKind(t, add(entities.DataCheck{Table: "t", Kind: "fuzzy"}), apperr.KindInvalid, "Unknown check kind")
	wantKind(t, add(entities.DataCheck{Table: "t", Kind: entities.CheckRowCount, Severity: "fatal", Params: entities.CheckParams{MinRows: null.IntFrom(1)}}),
		apperr.KindInvalid, "severity")
}

// A freshness check without a column reads when the workbench last built the table: it fails once
// the table is older than allowed, and passes again after a refresh.
func TestFreshnessFollowsRefreshes(t *testing.T) {
	e := setup(t)
	e.sql(t, "CREATE TABLE src (v INTEGER)", "INSERT INTO src VALUES (1)")
	if _, err := e.analyses.Create(e.ctx, e.access, analysis.NewAnalysis{Name: "daily", SQL: "SELECT * FROM src", Materialization: entities.MaterializeTable}); err != nil {
		t.Fatal(err)
	}
	c := e.add(t, entities.DataCheck{Table: "daily", Kind: entities.CheckFreshness, Params: entities.CheckParams{MaxAgeMinutes: null.IntFrom(60)}})
	if c.Latest.Status != entities.CheckPass {
		t.Fatalf("just built: %+v", c.Latest)
	}
	*e.clock = e.clock.Add(2 * time.Hour)
	out, err := e.checks.Run(e.ctx, e.access, "", c.ID)
	if err != nil || out[0].Latest.Status != entities.CheckFail || !strings.Contains(out[0].Latest.Observed.String, "h") {
		t.Fatalf("two hours later: %+v %v", out, err)
	}
	// The analysis records its refresh with the real clock; the check's clock is moved back to it.
	*e.clock = time.Now().UTC()
	msg, err := e.refresher.Refresh(e.ctx, e.access, "daily")
	if err != nil || !strings.Contains(msg, "checks: 1 passed") {
		t.Fatalf("refresh: %q %v", msg, err)
	}
	runs, err := e.checks.Runs(e.ctx, e.access, c.ID, 10)
	if err != nil || len(runs) != 3 || runs[0].Trigger != entities.TriggerRefresh || runs[0].Status != entities.CheckPass {
		t.Fatalf("after refresh: %+v %v", runs, err)
	}

	// Scheduled refreshes run the checks too.
	if _, err := e.refresher.Schedule(e.ctx, e.access, "daily", null.IntFrom(60)); err != nil {
		t.Fatal(err)
	}
	if n := e.refresher.Sweep(e.ctx, time.Now().UTC().Add(2*time.Hour)); n != 1 {
		t.Fatalf("sweep started %d", n)
	}
	runs, err = e.checks.Runs(e.ctx, e.access, c.ID, 10)
	if err != nil || len(runs) != 4 || runs[0].Trigger != entities.TriggerSchedule {
		t.Fatalf("after a scheduled refresh: %+v %v", runs, err)
	}
}

// While a check of severity error fails on a table, refreshes of what reads it (directly or not) are
// held back and recorded so; warnings hold nothing back; once the check passes, refreshes resume.
func TestFailingChecksHoldBackDownstream(t *testing.T) {
	e := setup(t)
	e.sql(t, "CREATE TABLE raw (id INTEGER)", "INSERT INTO raw VALUES (1), (NULL)")
	for _, a := range []analysis.NewAnalysis{
		{Name: "mid", SQL: "SELECT * FROM raw", Materialization: entities.MaterializeTable},
		{Name: "top", SQL: "SELECT count(*) AS n FROM mid", Materialization: entities.MaterializeTable},
		{Name: "other", SQL: "SELECT 1 AS one", Materialization: entities.MaterializeTable},
	} {
		if _, err := e.analyses.Create(e.ctx, e.access, a); err != nil {
			t.Fatal(err)
		}
	}
	warn := e.add(t, entities.DataCheck{Table: "raw", Kind: entities.CheckRowCount, Severity: entities.SeverityWarn, Params: entities.CheckParams{MaxRows: null.IntFrom(0)}})
	if warn.Latest.Status != entities.CheckFail {
		t.Fatalf("warning: %+v", warn.Latest)
	}
	if _, err := e.refresher.Refresh(e.ctx, e.access, "top"); err != nil {
		t.Fatalf("a warning holds nothing back: %v", err)
	}
	c := e.add(t, entities.DataCheck{Table: "RAW", Kind: entities.CheckNotNull, Params: entities.CheckParams{Columns: []string{"id"}}})
	if c.Latest.Status != entities.CheckFail {
		t.Fatalf("not null: %+v", c.Latest)
	}
	for _, table := range []string{"mid", "top"} {
		_, err := e.refresher.Refresh(e.ctx, e.access, table)
		wantKind(t, err, apperr.KindInvalid, `Held back by failing check on RAW: "id is never null" is failing`)
		a, err := e.analyses.ByName(e.ctx, e.access, table)
		if err != nil || !strings.HasPrefix(a.Schedule.Error.String, "Held back") || !a.Schedule.AttemptAt.Valid {
			t.Fatalf("%s: recorded %+v %v", table, a.Schedule, err)
		}
	}
	if _, err := e.refresher.Refresh(e.ctx, e.access, "other"); err != nil {
		t.Fatalf("unrelated: %v", err)
	}
	e.sql(t, "DELETE FROM raw WHERE id IS NULL")
	if out, err := e.checks.Run(e.ctx, e.access, "raw", 0); err != nil || out[1].Latest.Status != entities.CheckPass {
		t.Fatalf("rerun: %+v %v", out, err)
	}
	if msg, err := e.refresher.Refresh(e.ctx, e.access, "top"); err != nil || msg != "Refreshed analysis top" {
		t.Fatalf("resumed: %q %v", msg, err)
	}
	a, _ := e.analyses.ByName(e.ctx, e.access, "top")
	if a.Schedule.Error.Valid {
		t.Fatalf("cleared: %+v", a.Schedule)
	}
}

func TestChecksGoAndMoveWithTheirTable(t *testing.T) {
	e := setup(t)
	e.sql(t, "CREATE TABLE src (v INTEGER)")
	if _, err := e.analyses.Create(e.ctx, e.access, analysis.NewAnalysis{Name: "a1", SQL: "SELECT * FROM src"}); err != nil {
		t.Fatal(err)
	}
	c := e.add(t, entities.DataCheck{Table: "a1", Kind: entities.CheckRowCount, Params: entities.CheckParams{MinRows: null.IntFrom(0)}})
	an, _ := e.analyses.ByName(e.ctx, e.access, "a1")
	if _, err := e.analyses.Rename(e.ctx, e.access, an.ID, "a2"); err != nil {
		t.Fatal(err)
	}
	if got, err := e.checks.Get(e.ctx, e.access, c.ID); err != nil || got.Table != "a2" {
		t.Fatalf("renamed: %+v %v", got, err)
	}
	if _, err := e.catalog.Delete(e.ctx, e.access, "a2", false); err != nil {
		t.Fatal(err)
	}
	if list, err := e.checks.List(e.ctx, e.access, ""); err != nil || len(list) != 0 {
		t.Fatalf("dropped: %+v %v", list, err)
	}
}

// hook records the deliveries it receives; it fails the first fails of them with a 503.
type hook struct {
	mu     sync.Mutex
	bodies [][]byte
	sigs   []string
	fails  int
}

func (h *hook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.bodies = append(h.bodies, b)
	h.sigs = append(h.sigs, r.Header.Get(SignatureHeader))
	if len(h.bodies) <= h.fails {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}

func TestWebhookIsSignedAndRetried(t *testing.T) {
	e := setup(t)
	h := &hook{fails: 1}
	srv := httptest.NewServer(h)
	defer srv.Close()
	if _, _, err := e.checks.SetWebhook(e.ctx, e.access, srv.URL+"/alerts", "s3cret", false); err != nil {
		t.Fatal(err)
	}
	e.sql(t, "CREATE TABLE t (id INTEGER)", "INSERT INTO t VALUES (NULL)")
	c := e.add(t, entities.DataCheck{Table: "t", Kind: entities.CheckNotNull, Params: entities.CheckParams{Columns: []string{"id"}}})
	e.checks.deliveries.Wait()

	h.mu.Lock()
	if len(h.bodies) != 2 {
		t.Fatalf("one failed attempt and its retry, got %d", len(h.bodies))
	}
	body, sig := h.bodies[1], h.sigs[1]
	h.mu.Unlock()
	if sig != Sign("s3cret", body) || !strings.HasPrefix(sig, "sha256=") {
		t.Fatalf("signature %q", sig)
	}
	var p Payload
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatal(err)
	}
	if p.Event != EventChanged || p.Workspace.ID != e.access.WorkspaceID() || len(p.Checks) != 1 {
		t.Fatalf("payload %s", body)
	}
	pc := p.Checks[0]
	if pc.ID != c.ID || pc.Status != "fail" || pc.PreviousStatus != "" || pc.FailingRows.Int64 != 1 || len(pc.Sample) != 1 ||
		pc.Description != "id is never null" {
		t.Fatalf("check %s", body)
	}
	w, _, _ := e.checks.Webhook(e.ctx, e.access)
	if w.DeliveryStatus.Int64 != 200 || w.DeliveryError.Valid || !w.DeliveredAt.Valid {
		t.Fatalf("recorded %+v", w)
	}

	// Still failing: nothing new to say. Passing again: said once.
	if _, err := e.checks.Run(e.ctx, e.access, "t", 0); err != nil {
		t.Fatal(err)
	}
	e.sql(t, "UPDATE t SET id = 1")
	if _, err := e.checks.Run(e.ctx, e.access, "t", 0); err != nil {
		t.Fatal(err)
	}
	e.checks.deliveries.Wait()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.bodies) != 3 || !strings.Contains(string(h.bodies[2]), `"status":"pass","previous_status":"fail"`) {
		t.Fatalf("recovery: %d deliveries, last %s", len(h.bodies), h.bodies[len(h.bodies)-1])
	}
}

// Without imports.allow_private_hosts, a webhook can't point at a private address: refused when set,
// and refused again when dialed (the address a name resolves to may change after it was checked).
func TestWebhookRefusesPrivateAddresses(t *testing.T) {
	e := setup(t)
	h := &hook{}
	srv := httptest.NewServer(h)
	defer srv.Close()
	if _, _, err := e.checks.SetWebhook(e.ctx, e.access, srv.URL, "", false); err != nil {
		t.Fatal(err)
	}
	e.checks.rule = netaddr.IsPublic
	e.checks.client = newClient(netaddr.IsPublic)
	_, _, err := e.checks.SetWebhook(e.ctx, e.access, srv.URL, "", false)
	wantKind(t, err, apperr.KindInvalid, "private address")
	e.checks.lookup = func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("10.0.0.7")}}, nil
	}
	_, _, err = e.checks.SetWebhook(e.ctx, e.access, "https://hooks.example.com/x", "", false)
	wantKind(t, err, apperr.KindInvalid, "private address")
	_, _, err = e.checks.SetWebhook(e.ctx, e.access, "https://user:pw@hooks.example.com/x", "", false)
	wantKind(t, err, apperr.KindInvalid, "credentials")

	w, err := e.checks.TestWebhook(e.ctx, e.access)
	if err != nil || !strings.Contains(w.DeliveryError.String, "private address") || w.DeliveryStatus.Valid {
		t.Fatalf("dialed: %+v %v", w, err)
	}
	if len(h.bodies) != 0 {
		t.Fatal("the private endpoint was reached")
	}
}

func TestRegistryChangesRunTheCopysChecks(t *testing.T) {
	e := setup(t)
	if _, err := e.registry.PutEntity(e.ctx, e.access, "IDN", "Indonesia", "country"); err != nil {
		t.Fatal(err)
	}
	c := e.add(t, entities.DataCheck{
		Table: "registry_entities", Kind: entities.CheckAcceptedValues,
		Params: entities.CheckParams{Columns: []string{"kind"}, Values: []string{"country"}},
	})
	if c.Latest.Status != entities.CheckPass {
		t.Fatalf("first run: %+v", c.Latest)
	}
	if _, err := e.registry.PutEntity(e.ctx, e.access, "EU27", "European Union", "aggregate"); err != nil {
		t.Fatal(err)
	}
	runs, err := e.checks.Runs(e.ctx, e.access, c.ID, 1)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs: %d %v", len(runs), err)
	}
	if runs[0].Trigger != entities.TriggerRefresh || runs[0].Status != entities.CheckFail || runs[0].FailingRows.Int64 != 1 {
		t.Fatalf("after the change: %+v", runs[0])
	}
}
