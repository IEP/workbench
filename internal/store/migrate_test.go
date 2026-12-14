package store

import (
	"context"
	"database/sql"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/IEP/workbench/internal/domain/entities"
)

// A database made before DuckDB keeps its accounts, workspaces, members and notebooks; what described
// ClickHouse objects is gone, and workspace ids still aren't handed out again.
func TestMigrateFromClickHouseSchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(1)")
	old, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	init, err := migrations.ReadFile("migrations/0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE schema_migration (version TEXT PRIMARY KEY, applied_at DATETIME NOT NULL)`,
		string(init),
		`INSERT INTO schema_migration VALUES ('0001_init', '2026-01-01 00:00:00.000')`,
		`INSERT INTO app_user (id, username, display_name, created_at) VALUES (1, 'ann', 'Ann', '2026-01-01 00:00:00.000')`,
		`INSERT INTO workspace (id, slug, name, ch_database, created_at) VALUES (1, 'a', 'A', 'ws_1', '2026-01-01 00:00:00.000')`,
		`INSERT INTO workspace (id, slug, name, ch_database, created_at) VALUES (5, 'gone', 'Gone', 'ws_5', '2026-01-01 00:00:00.000')`,
		`DELETE FROM workspace WHERE id = 5`,
		`INSERT INTO membership (workspace_id, user_id, role) VALUES (1, 1, 'owner')`,
		`INSERT INTO notebook (id, workspace_id, title, created_by, created_at, updated_at) VALUES (1, 1, 'N', 1, '2026-01-01 00:00:00.000', '2026-01-01 00:00:00.000')`,
		`INSERT INTO connection (id, workspace_id, name, kind, collection, created_at) VALUES (1, 1, 'pg', 'postgresql', 'ws1_pg', '2026-01-01 00:00:00.000')`,
		`INSERT INTO analysis (id, workspace_id, name, sql, materialization, created_at, updated_at) VALUES (1, 1, 'a', 'SELECT 1', 'view', '2026-01-01 00:00:00.000', '2026-01-01 00:00:00.000')`,
		`INSERT INTO cell (id, notebook_id, position, kind, content, analysis_id, created_at, updated_at) VALUES (1, 1, 1, 'sql', 'SELECT 1', 1, '2026-01-01 00:00:00.000', '2026-01-01 00:00:00.000')`,
		`INSERT INTO import_draft (id, workspace_id, file_name, format, size_bytes, created_at, expires_at) VALUES ('d', 1, 'x.csv', 'csv', 1, '2026-01-01 00:00:00.000', '2026-01-01 00:00:00.000')`,
		`INSERT INTO data_source (workspace_id, table_name, kind, connection_id, created_at) VALUES (1, 't', 'postgresql', 1, '2026-01-01 00:00:00.000')`,
	} {
		if _, err := old.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%.60s: %v", stmt, err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	counts := map[string]int{}
	for _, table := range []string{"workspace", "membership", "notebook", "connection", "data_source", "app_user", "cell", "analysis", "import_draft"} {
		var n int
		if err := db.sql.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		counts[table] = n
	}
	want := map[string]int{
		"workspace": 1, "membership": 1, "notebook": 1, "connection": 0, "data_source": 0, "app_user": 1,
		"cell": 1, "analysis": 0, "import_draft": 0,
	}
	for k, v := range want {
		if counts[k] != v {
			t.Errorf("%s: %d rows, want %d", k, counts[k], v)
		}
	}
	// The cell stays, no longer linked to the analysis that's gone.
	var linked sql.NullInt64
	if err := db.sql.QueryRowContext(ctx, "SELECT analysis_id FROM cell WHERE id = 1").Scan(&linked); err != nil || linked.Valid {
		t.Errorf("cell link: %v %v", linked, err)
	}
	// Id 5 was used and deleted before the migration: the next workspace gets 6.
	id, err := NewWorkspaceRepo(db).Create(ctx, entities.Workspace{Slug: "b", Name: "B", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if id != 6 {
		t.Errorf("new workspace id %d, want 6", id)
	}
	var fkOn int
	if err := db.sql.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fkOn); err != nil || fkOn != 1 {
		t.Errorf("foreign keys after migrating: %d %v", fkOn, err)
	}
}
