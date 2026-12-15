package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "workbench.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLayers(t *testing.T) {
	path := write(t, `
mode = "multi"
data_dir = "/srv/wb"

[multi]
session_ttl = "48h"
bootstrap_admin = "root"

[llm]
allow_private_base_urls = true

[duckdb]
memory_limit_bytes = 1000
threads = 3
`)
	c, err := load(path, envOf(map[string]string{"WORKBENCH_DUCKDB_MEMORY_LIMIT_BYTES": "2000"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != ModeMulti || c.Multi.SessionTTL != 48*time.Hour || c.Multi.BootstrapAdmin != "root" {
		t.Errorf("file values: %+v", c.Multi)
	}
	if c.DuckDB.MemoryLimitBytes != 2000 {
		t.Errorf("env should override the file: %d", c.DuckDB.MemoryLimitBytes)
	}
	if c.DuckDB.Threads != 3 || c.DuckDB.MaxExecutionTimeSeconds != 3600 {
		t.Errorf("duckdb: %+v", c.DuckDB)
	}
	if !c.AllowPrivateBaseURLs() {
		t.Error("allow_private_base_urls from the file")
	}
	if c.DatabasePath != "/srv/wb/workbench.db" {
		t.Errorf("derived path: %s", c.DatabasePath)
	}
}

func TestDefaultsWithoutFile(t *testing.T) {
	c, err := load("", envOf(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != ModeSingle || c.Addr != "127.0.0.1:8080" || !c.AllowPrivateBaseURLs() {
		t.Errorf("%+v", c)
	}
}

func TestUnknownKeyIsAnError(t *testing.T) {
	_, err := load(write(t, "[query]\nmax_rows = 1\n"), envOf(nil))
	if err == nil || !strings.Contains(err.Error(), "query.max_rows") {
		t.Fatalf("got %v", err)
	}
}

func TestBadEnv(t *testing.T) {
	if _, err := load("", envOf(map[string]string{"WORKBENCH_QUERY_WARN_ROWS": "lots"})); err == nil {
		t.Fatal("want error")
	}
}

// The documented example is a valid file and states the defaults.
func TestExampleFile(t *testing.T) {
	c, err := load("../../workbench.example.toml", envOf(nil))
	if err != nil {
		t.Fatal(err)
	}
	d, _ := load("", envOf(nil))
	if c.DataDir != d.DataDir || c.Multi.SessionTTL != d.Multi.SessionTTL || c.Query != d.Query || c.Imports != d.Imports ||
		c.DuckDB != d.DuckDB {
		t.Errorf("example differs from defaults:\n%+v\n%+v", c, d)
	}
}

// The data directory defaults to .workbench under the working directory, with paths derived from it.
func TestDataDirDefaultsToWorkingDirectory(t *testing.T) {
	c, err := load("", envOf(nil))
	if err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(wd, ".workbench")
	if c.DataDir != want || c.DatabasePath != filepath.Join(want, "workbench.db") {
		t.Errorf("paths: %s %s", c.DataDir, c.DatabasePath)
	}
}

// useHome moves the data directory to ~/.workbench over data_dir, but keeps paths set on their own.
func TestLoadUseHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(EnvFile, "")
	t.Setenv("WORKBENCH_DATA_DIR", "/srv/wb")
	t.Setenv("WORKBENCH_DATABASE_PATH", "/tmp/meta.db")
	c, err := Load("", true)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, ".workbench")
	if c.DataDir != want || c.DatabasePath != "/tmp/meta.db" {
		t.Errorf("paths: %s %s", c.DataDir, c.DatabasePath)
	}
}

func TestPrepareDataDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := PrepareDataDir(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("created %v %v", info, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, ".gitignore")); err != nil || !strings.Contains(string(b), "\n*\n") {
		t.Fatalf(".gitignore: %q %v", b, err)
	}
	// Writable by others: refused.
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := PrepareDataDir(dir); err == nil {
		t.Fatal("want a refusal for a world-writable data directory")
	}
}

// Both allowlist keys count, from the file and the environment; an entry that could never match stops the start.
func TestOIDCEmailAllowlist(t *testing.T) {
	c, err := load(write(t, "[oidc]\nallowed_emails = [\"a@x.io\", \"*.corp.io\"]\nallowed_email_domains = [\"y.io\"]\n"),
		envOf(nil))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.OIDC.EmailAllowlist(), ","); got != "a@x.io,*.corp.io,y.io" {
		t.Errorf("allowlist %q", got)
	}
	c, err = load("", envOf(map[string]string{"WORKBENCH_OIDC_ALLOWED_EMAILS": "a@x.io, *.corp.io"}))
	if err != nil || len(c.OIDC.AllowedEmails) != 2 {
		t.Fatalf("env: %v %v", c.OIDC.AllowedEmails, err)
	}
	_, err = load(write(t, "[oidc]\nallowed_emails = [\"*example.com\"]\n"), envOf(nil))
	if err == nil || !strings.Contains(err.Error(), "oidc.allowed_emails") {
		t.Fatalf("got %v", err)
	}
}
