package duck

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/IEP/workbench/internal/apperr"
)

// The built-in extension is unpacked once into the data directory, replacing copies an earlier build left,
// and loads (DuckDB checks its signature). Skips in a build without them (before `make extensions`).
func TestBuiltInExtension(t *testing.T) {
	e := newEngine(t)
	stale := filepath.Join(e.extRoot, ExtHTTPFS, "0000000000000000", ExtHTTPFS+".duckdb_extension")
	if err := os.MkdirAll(filepath.Dir(stale), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	f, err := e.Fetcher(context.Background(), ExtHTTPFS)
	if apperr.KindOf(err) == apperr.KindUnavailable {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	p := e.extPaths[ExtHTTPFS]
	if filepath.Dir(filepath.Dir(filepath.Dir(p))) != e.extRoot || filepath.Base(p) != ExtHTTPFS+".duckdb_extension" {
		t.Fatalf("unpacked to %s, want %s/%s/<hash>/%s.duckdb_extension", p, e.extRoot, ExtHTTPFS, ExtHTTPFS)
	}
	if _, err := os.Stat(filepath.Dir(stale)); !os.IsNotExist(err) {
		t.Errorf("stale copy kept: %v", err)
	}
	// A second engine on the same data directory reuses the file.
	info, _ := os.Stat(p)
	e.extPaths = map[string]string{}
	if again, err := e.extensionPath(ExtHTTPFS); err != nil || again != p {
		t.Fatalf("again: %s, %v; want %s", again, err, p)
	}
	if info2, _ := os.Stat(p); !info2.ModTime().Equal(info.ModTime()) {
		t.Error("unpacked again")
	}
}

// A configured extension directory replaces the built-in extensions; one missing there is unavailable.
func TestExtensionDirOverride(t *testing.T) {
	e := newEngine(t)
	e.cfg.ExtensionDir = t.TempDir()
	if _, err := e.Fetcher(context.Background(), ExtHTTPFS); apperr.KindOf(err) != apperr.KindUnavailable {
		t.Fatalf("got %v, want unavailable", err)
	}
}
