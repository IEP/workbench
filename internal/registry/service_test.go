package registry

import (
	"bytes"
	"context"
	"encoding/csv"
	"log/slog"
	"path/filepath"
	"strings"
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
)

type env struct {
	ctx     context.Context
	access  entities.WorkspaceAccess
	viewer  entities.WorkspaceAccess
	queries *query.Service
	catalog *analysis.Catalog
	svc     *Service
	db      *store.DB
}

func setup(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	cfg := &config.Config{
		DataDir: t.TempDir(),
		DuckDB:  config.DuckDB{MemoryLimitBytes: 256 << 20, Threads: 2, IdleClose: time.Hour, MaxExecutionTimeSeconds: 60},
		Query:   config.Query{MaxResultRows: 1000, MaxExecutionTimeSeconds: 30, MaxExportRows: 100, MaxExportBytes: 1 << 20, WarnRows: 50},
	}
	engine := duck.New(cfg, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "wb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	users, workspaces := store.NewUserRepo(db), store.NewWorkspaceRepo(db)
	uid, err := users.Create(ctx, entities.User{Username: "ann", DisplayName: "Ann", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	vid, err := users.Create(ctx, entities.User{Username: "vic", DisplayName: "Vic", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	ws := entities.Workspace{Slug: "test", Name: "Test", CreatedAt: entities.Now()}
	if ws.ID, err = workspaces.Create(ctx, ws); err != nil {
		t.Fatal(err)
	}
	catalog := analysis.NewCatalog(engine, store.NewDataSourceRepo(db), store.NewAnalysisRepo(db), store.NewCubeRepo(db),
		store.NewTableNoteRepo(db), store.NewReferenceRepo(db))
	return env{
		ctx:     ctx,
		access:  entities.WorkspaceAccess{Workspace: ws, UserID: uid, Role: entities.RoleEditor},
		viewer:  entities.WorkspaceAccess{Workspace: ws, UserID: vid, Role: entities.RoleViewer},
		queries: query.NewService(engine, cfg),
		catalog: catalog,
		svc:     NewService(engine, catalog, store.NewEntityRepo(db), db.Tx()),
		db:      db,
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

// rows runs sql and returns its rows as tab-separated lines.
func (e env) rows(t *testing.T, access entities.WorkspaceAccess, sql string) string {
	t.Helper()
	res, err := e.queries.RunSmall(e.ctx, access, sql, nil)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	cells, err := res.Strings()
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, row := range cells {
		var vals []string
		for _, c := range row {
			v := "NULL"
			if c.Valid {
				v = c.Text
			}
			vals = append(vals, v)
		}
		lines = append(lines, strings.Join(vals, "\t"))
	}
	return strings.Join(lines, "\n")
}

func TestSeedList(t *testing.T) {
	rows, err := csv.NewReader(bytes.NewReader(seedEntities)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	codes, keys := map[string]bool{}, map[string]string{}
	countries := 0
	for _, r := range rows[1:] {
		code := r[0]
		if codes[code] || !codeRe.MatchString(code) {
			t.Fatalf("code %q twice or malformed", code)
		}
		codes[code] = true
		if r[2] == string(entities.KindCountry) {
			countries++
		}
		for _, n := range append([]string{code, r[1]}, strings.Split(r[3], "|")...) {
			if n == "" {
				continue
			}
			if c, ok := keys[entities.AliasKey(n)]; ok && c != code {
				t.Fatalf("%q names both %s and %s", n, c, code)
			}
			keys[entities.AliasKey(n)] = code
		}
	}
	if countries != 249 {
		t.Fatalf("%d countries, want ISO 3166's 249", countries)
	}
	for name, code := range map[string]string{
		"Viet Nam": "VNM", "Vietnam": "VNM", "Turkey": "TUR", "Türkiye": "TUR", "Burma": "MMR", "Myanmar": "MMR",
		"Korea, Rep.": "KOR", "Russian Federation": "RUS", "Czech Republic": "CZE", "Côte d'Ivoire": "CIV", "Total World": "WLD",
	} {
		if keys[entities.AliasKey(name)] != code {
			t.Errorf("%s: %q, want %s", name, keys[entities.AliasKey(name)], code)
		}
	}
}

func TestRegistry(t *testing.T) {
	e := setup(t)
	counts, err := e.svc.Seed(e.ctx, e.access)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Entities != 250 || counts.Groups != 2 || len(counts.Skipped) != 0 {
		t.Fatalf("seed: %+v", counts)
	}
	// Seeding again adds nothing.
	if again, err := e.svc.Seed(e.ctx, e.access); err != nil || again.Entities+again.Aliases+again.Groups+again.Members != 0 {
		t.Fatalf("seed again: %+v %v", again, err)
	}

	t.Run("the copy follows the registry", func(t *testing.T) {
		got := e.rows(t, e.viewer, "SELECT code FROM registry_aliases WHERE lower(alias) = 'viet nam'")
		if got != "VNM" {
			t.Fatalf("alias copy: %q", got)
		}
		if err := e.svc.AddAlias(e.ctx, e.access, "vnm", "  Socialist Republic of Viet Nam ", ""); err != nil {
			t.Fatal(err)
		}
		got = e.rows(t, e.viewer, "SELECT code FROM registry_aliases WHERE alias = 'Socialist Republic of Viet Nam'")
		if got != "VNM" {
			t.Fatalf("after adding: %q", got)
		}
		got = e.rows(t, e.viewer, "SELECT group_name, from_year, to_year FROM registry_group_members WHERE code = 'GBR'")
		if got != "eu\t1973\t2019" {
			t.Fatalf("GBR: %q", got)
		}
		// Dropped with SQL: back on the next use.
		e.sql(t, "DROP TABLE registry_aliases")
		if err := e.svc.EnsureMirror(e.ctx, e.access.WorkspaceID()); err != nil {
			t.Fatal(err)
		}
		if got := e.rows(t, e.viewer, "SELECT count(*) > 600 FROM registry_aliases"); got != "true" {
			t.Fatalf("rebuilt: %q", got)
		}
	})

	t.Run("conflicts", func(t *testing.T) {
		for what, err := range map[string]error{
			"alias of another":   e.svc.AddAlias(e.ctx, e.access, "IDN", "Vietnam", ""),
			"unknown entity":     e.svc.AddAlias(e.ctx, e.access, "XXX", "Nowhere", ""),
			"overlapping span":   e.svc.AddMember(e.ctx, e.access, "eu", "GBR", null.IntFrom(2010), null.IntFrom(2012)),
			"backwards span":     e.svc.AddMember(e.ctx, e.access, "eu", "NOR", null.IntFrom(2030), null.IntFrom(2020)),
			"name of another":    func() error { _, err := e.svc.PutEntity(e.ctx, e.access, "XVN", "Viet Nam", "region"); return err }(),
			"bad kind":           func() error { _, err := e.svc.PutEntity(e.ctx, e.access, "XVN", "X", "planet"); return err }(),
			"remove non-member":  e.svc.RemoveMember(e.ctx, e.access, "asean", "DEU"),
			"bad code":           e.svc.DeleteEntity(e.ctx, e.access, "not a code"),
			"group of no entity": e.svc.AddMember(e.ctx, e.access, "eu", "ZZZ", null.Int{}, null.Int{}),
		} {
			if err == nil {
				t.Errorf("%s: no error", what)
			}
		}
		// A source's own alias may differ from the one for every source.
		if err := e.svc.AddAlias(e.ctx, e.access, "COD", "Congo", "wb_pop"); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.AddAlias(e.ctx, e.access, "COG", "Congo", ""); err != nil {
			t.Fatal(err)
		}
		// A rejoining member gets a second span.
		if err := e.svc.AddMember(e.ctx, e.access, "eu", "GBR", null.IntFrom(2030), null.Int{}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("viewers read, never change", func(t *testing.T) {
		reg, err := e.svc.Registry(e.ctx, e.viewer)
		if err != nil || len(reg.Entities) != 250 {
			t.Fatalf("viewer read: %d %v", len(reg.Entities), err)
		}
		for what, err := range map[string]error{
			"seed":   func() error { _, err := e.svc.Seed(e.ctx, e.viewer); return err }(),
			"alias":  e.svc.AddAlias(e.ctx, e.viewer, "IDN", "Indonesia (Republic)", ""),
			"delete": e.svc.DeleteEntity(e.ctx, e.viewer, "IDN"),
			"import": func() error {
				_, _, err := e.svc.Import(e.ctx, e.viewer, strings.NewReader("code,alias\nIDN,RI\n"))
				return err
			}(),
			"match add": func() error {
				_, err := e.svc.Match(e.ctx, e.viewer, "registry_entities", "name", true)
				return err
			}(),
		} {
			if apperr.KindOf(err) != apperr.KindForbidden {
				t.Errorf("%s: want forbidden, got %v", what, err)
			}
		}
	})
}

func TestImport(t *testing.T) {
	e := setup(t)
	if _, err := e.svc.Seed(e.ctx, e.access); err != nil {
		t.Fatal(err)
	}
	shape, c, err := e.svc.Import(e.ctx, e.access, strings.NewReader("code,name,kind\nEI_APAC,Asia Pacific (EI),region\nSEA,South-East Asia,region\n"))
	if err != nil || shape != ShapeEntities || c.Entities != 2 {
		t.Fatalf("entities: %s %+v %v", shape, c, err)
	}
	shape, c, err = e.svc.Import(e.ctx, e.access, strings.NewReader("\ufeffCode, Alias, Source\nei_apac,Asia Pacific,ei_series\nVNM,Viet Nam,\nIDN,Republic of Indonesia,\n"))
	if err != nil || shape != ShapeAliases || c.Aliases != 2 {
		t.Fatalf("aliases: %s %+v %v", shape, c, err)
	}
	shape, c, err = e.svc.Import(e.ctx, e.access, strings.NewReader(
		"group,code,from_year,to_year,title\nsea6,IDN,,,SEA-6\nsea6,MYS,,,\nsea6,PHL,,,\nsea6,SGP,,,\nsea6,THA,,,\nsea6,VNM,,,\neu27,DEU,1958,,\neu27,GBR,1973,2019,\n"))
	if err != nil || shape != ShapeMembers || c.Groups != 2 || c.Members != 8 {
		t.Fatalf("members: %s %+v %v", shape, c, err)
	}
	reg, err := e.svc.Registry(e.ctx, e.access)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range reg.Groups {
		if g.Name == "sea6" && g.Title != "SEA-6" {
			t.Fatalf("title: %+v", g)
		}
	}
	// All or nothing, naming the line.
	_, _, err = e.svc.Import(e.ctx, e.access, strings.NewReader("code,alias\nIDN,Nusantara\nIDN,Vietnam\n"))
	if err == nil || !strings.Contains(err.Error(), "Line 3") {
		t.Fatalf("conflict: %v", err)
	}
	reg2, _ := e.svc.Registry(e.ctx, e.access)
	if len(reg2.Aliases) != len(reg.Aliases) {
		t.Fatalf("a failed import added aliases")
	}
	if _, _, err := e.svc.Import(e.ctx, e.access, strings.NewReader("a,b\n1,2\n")); err == nil {
		t.Fatal("unknown header accepted")
	}
}

func TestMatch(t *testing.T) {
	e := setup(t)
	if _, err := e.svc.Seed(e.ctx, e.access); err != nil {
		t.Fatal(err)
	}
	e.sql(t, "CREATE TABLE ei (country VARCHAR, v DOUBLE)",
		`INSERT INTO ei VALUES ('Indonesia', 1), ('Viet Nam', 1), ('VIETNAM ', 1), ('Turkiye', 1), ('Turkïye', 1),
		  ('Banglades', 1), ('Banglades', 2), ('Bosnia and Herzegovina', 1), ('Total Asia Pacific', 1), ('IDN', 1), (NULL, 1)`)
	rep, err := e.svc.Match(e.ctx, e.viewer, "ei", "COUNTRY", false)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, u := range rep.Unmatched {
		var s []string
		for _, sg := range u.Suggestions {
			s = append(s, sg.Code+"/"+sg.By)
		}
		got[u.Name] = strings.Join(s, ",")
	}
	want := map[string]string{"Turkïye": "TUR/spelling", "Banglades": "BGD/typo", "Total Asia Pacific": ""}
	if rep.Names != 9 || rep.Matched != 6 || len(got) != len(want) {
		t.Fatalf("report: %d names, %d matched, unmatched %v", rep.Names, rep.Matched, got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q", k, got[k], v)
		}
	}
	if rep.Unmatched[0].Name != "Banglades" || rep.Unmatched[0].Rows != 2 {
		t.Fatalf("most rows first: %+v", rep.Unmatched[0])
	}

	rep, err = e.svc.Match(e.ctx, e.access, "ei", "country", true)
	if err != nil || len(rep.Added) != 2 {
		t.Fatalf("add: %+v %v", rep.Added, err)
	}
	if rep, _ = e.svc.Match(e.ctx, e.access, "ei", "country", false); len(rep.Unmatched) != 1 {
		t.Fatalf("after adding: %+v", rep.Unmatched)
	}
}

func TestFold(t *testing.T) {
	for a, b := range map[string]string{
		"Viet Nam": "vietnam", "Türkiye": "TURKIYE", "Bosnia & Herzegovina": "Bosnia and Herzegovina", "The Gambia": "Gambia",
		"Côte d’Ivoire": "Cote d'Ivoire",
	} {
		if fold(a) != fold(b) {
			t.Errorf("%q folds to %q, %q to %q", a, fold(a), b, fold(b))
		}
	}
	if d := distance("kitten", "sitting", 2); d != 3 {
		t.Errorf("distance %d", d)
	}
}

func TestUsersTableKept(t *testing.T) {
	e := setup(t)
	e.sql(t, "CREATE TABLE registry_aliases (alias VARCHAR)", "INSERT INTO registry_aliases VALUES ('mine')")
	refused := func(what string, err error, names ...string) {
		t.Helper()
		if apperr.KindOf(err) != apperr.KindConflict {
			t.Fatalf("%s: want conflict, got %v", what, err)
		}
		for _, n := range names {
			if !strings.Contains(err.Error(), n) || !strings.Contains(err.Error(), "rename") {
				t.Fatalf("%s: message doesn't ask to rename %s: %v", what, n, err)
			}
		}
	}
	_, err := e.svc.Seed(e.ctx, e.access)
	refused("seed", err, "registry_aliases")
	if !strings.Contains(err.Error(), `ALTER TABLE "registry_aliases" RENAME TO "my_registry_aliases"`) {
		t.Fatalf("no rename statement: %v", err)
	}
	refused("panel use", e.svc.EnsureMirror(e.ctx, e.access.WorkspaceID()), "registry_aliases")
	if got := e.rows(t, e.viewer, "SELECT alias FROM registry_aliases"); got != "mine" {
		t.Fatalf("user's table changed: %q", got)
	}
	if reg, err := e.svc.Registry(e.ctx, e.access); err != nil || len(reg.Entities) != 0 {
		t.Fatalf("refused seed saved %d entities (%v)", len(reg.Entities), err)
	}
	tbl, err := e.catalog.Describe(e.ctx, e.access, "registry_aliases")
	if err != nil || tbl.System {
		t.Fatalf("user's table is a system table: %v", err)
	}

	// Renamed, it's left alone and the registry makes its copy.
	e.sql(t, "ALTER TABLE registry_aliases RENAME TO my_aliases")
	if _, err := e.svc.Seed(e.ctx, e.access); err != nil {
		t.Fatal(err)
	}
	if got := e.rows(t, e.viewer, "SELECT alias FROM my_aliases"); got != "mine" {
		t.Fatalf("renamed table: %q", got)
	}
	for _, name := range []string{"registry_entities", "registry_aliases", "registry_group_members"} {
		if tbl, err := e.catalog.Describe(e.ctx, e.access, name); err != nil || !tbl.System {
			t.Fatalf("%s isn't a system table: %v", name, err)
		}
	}
	list, err := e.catalog.List(e.ctx, e.access)
	if err != nil {
		t.Fatal(err)
	}
	for _, tbl := range list {
		if tbl.System != (tbl.Name != "my_aliases") {
			t.Errorf("listed %s with system %v", tbl.Name, tbl.System)
		}
	}
	if _, err := e.catalog.Delete(e.ctx, e.access, "registry_aliases", false); apperr.KindOf(err) != apperr.KindConflict {
		t.Fatalf("dropping the copy: %v", err)
	}

	// A copy replaced with SQL is the user's from then on, as is a view of a copy's name.
	e.sql(t, "CREATE OR REPLACE TABLE registry_group_members AS SELECT 42 AS answer",
		"DROP TABLE registry_entities", "CREATE VIEW registry_entities AS SELECT 1 AS one")
	refused("replaced", e.svc.EnsureMirror(e.ctx, e.access.WorkspaceID()), "registry_entities", "registry_group_members")
	if got := e.rows(t, e.viewer, "SELECT answer FROM registry_group_members"); got != "42" {
		t.Fatalf("replaced copy overwritten: %q", got)
	}
	if _, err := e.catalog.Delete(e.ctx, e.access, "registry_group_members", false); err != nil {
		t.Fatalf("the user's own table can be dropped: %v", err)
	}
}

func TestAnalysisUnderACopysNameIsRenamedThroughTheWorkbench(t *testing.T) {
	e := setup(t)
	// Saved before the names were reserved.
	e.sql(t, "CREATE VIEW registry_entities AS SELECT 1 AS one")
	if _, err := store.NewAnalysisRepo(e.db).Create(e.ctx, entities.Analysis{
		WorkspaceID: e.access.WorkspaceID(), Name: "registry_entities",
		SQL: "SELECT 1 AS one", Materialization: entities.MaterializeView, DependsOn: []string{}, CreatedAt: entities.Now(), UpdatedAt: entities.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	_, err := e.svc.Seed(e.ctx, e.access)
	if apperr.KindOf(err) != apperr.KindConflict || !strings.Contains(err.Error(), "workbench analyses rename registry_entities") ||
		strings.Contains(err.Error(), "ALTER") {
		t.Fatalf("want a workbench rename, got %v", err)
	}
}
