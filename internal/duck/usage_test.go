package duck

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Usage adds up the workspace's directory by part, and reports memory only while the database is
// open: measuring never opens it.
func TestUsage(t *testing.T) {
	e := newEngine(t)
	ctx := context.Background()

	u, err := e.Usage(ctx, 1)
	if err != nil || u.TotalBytes() != 0 || u.MemoryBytes.Valid || u.MemoryLimitBytes != 256<<20 {
		t.Fatalf("before first use: %+v %v", u, err)
	}

	mustRun(t, e, 1, "CREATE TABLE t AS SELECT range AS x FROM range(100000)")
	if err := os.WriteFile(filepath.Join(e.FilesDir(1), "upload.csv"), make([]byte, 1234), 0o600); err != nil {
		t.Fatal(err)
	}
	u, err = e.Usage(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if u.DatabaseBytes == 0 || u.FilesBytes != 1234 || !u.MemoryBytes.Valid {
		t.Fatalf("open: %+v", u)
	}
	if u.TotalBytes() != u.DatabaseBytes+u.FilesBytes+u.TempBytes+u.OtherBytes {
		t.Fatalf("total: %+v", u)
	}

	if err := e.Forget(1); err != nil {
		t.Fatal(err)
	}
	u, err = e.Usage(ctx, 1)
	if err != nil || u.MemoryBytes.Valid || u.DatabaseBytes == 0 {
		t.Fatalf("closed: %+v %v", u, err)
	}
	if e.isOpen(1) {
		t.Fatal("measuring opened the database")
	}
}

// Every data-change listener hears every write, in the order they were added; reads tell nobody.
func TestDataChangeListeners(t *testing.T) {
	e := newEngine(t)
	var heard []string
	e.OnDataChange(func(int64) { heard = append(heard, "a") })
	e.OnDataChange(func(int64) { heard = append(heard, "b") })
	mustRun(t, e, 1, "CREATE TABLE t (x INTEGER)")
	if err := run(t, e, 1, ReadOnly, "SELECT * FROM t"); err != nil {
		t.Fatal(err)
	}
	if len(heard) != 2 || heard[0] != "a" || heard[1] != "b" {
		t.Fatalf("heard %q", heard)
	}
}
