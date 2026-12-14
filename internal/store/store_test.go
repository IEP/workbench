package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/domain/entities"
)

func open(t *testing.T) *DB {
	t.Helper()
	db, err := Open(context.Background(), filepath.Join(t.TempDir(), "wb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestRoundTripAndCascades(t *testing.T) {
	ctx := context.Background()
	db := open(t)
	now := entities.Now()

	uid, err := NewUserRepo(db).Create(ctx, entities.User{Username: "ann", DisplayName: "Ann", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	wsID, err := NewWorkspaceRepo(db).Create(ctx, entities.Workspace{Slug: "w", Name: "W", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	folders := NewFolderRepo(db)
	fid, err := folders.Create(ctx, entities.Folder{WorkspaceID: wsID, Name: "Sales", CreatedBy: null.IntFrom(uid), CreatedAt: now, UpdatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	notebooks := NewNotebookRepo(db)
	nid, err := notebooks.Create(ctx, entities.Notebook{
		WorkspaceID: wsID, FolderID: null.IntFrom(fid), Title: "Q1",
		Params: map[string]string{"region": "North"}, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	nb, err := notebooks.Get(ctx, wsID, nid)
	if err != nil {
		t.Fatal(err)
	}
	if !nb.CreatedAt.Equal(now) || nb.Params["region"] != "North" || nb.FolderID.Int64 != fid {
		t.Fatalf("round trip: %+v (want created %v)", nb, now)
	}

	// Deleting the folder un-files its notebooks.
	if err := folders.Delete(ctx, wsID, fid); err != nil {
		t.Fatal(err)
	}
	if nb, _ = notebooks.Get(ctx, wsID, nid); nb.FolderID.Valid {
		t.Fatal("notebook should be back at the top level")
	}

	// Deleting the workspace cascades to its notebooks.
	if err := NewWorkspaceRepo(db).Delete(ctx, wsID); err != nil {
		t.Fatal(err)
	}
	if _, err := notebooks.Get(ctx, wsID, nid); !errors.Is(err, entities.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestTxRollsBack(t *testing.T) {
	ctx := context.Background()
	db := open(t)
	users := NewUserRepo(db)
	boom := errors.New("boom")
	err := db.Tx().Execute(ctx, func(ctx context.Context) error {
		if _, err := users.Create(ctx, entities.User{Username: "bob", DisplayName: "Bob", CreatedAt: entities.Now()}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if _, err := users.ByUsername(ctx, "bob"); !errors.Is(err, entities.ErrNotFound) {
		t.Fatalf("insert should have rolled back: %v", err)
	}
}

func TestExecuteRollsBackOnPanic(t *testing.T) {
	db := open(t)
	ctx := context.Background()
	users := NewUserRepo(db)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the panic should propagate")
			}
		}()
		_ = db.Tx().Execute(ctx, func(ctx context.Context) error {
			if _, err := users.Create(ctx, entities.User{Username: "carol", CreatedAt: entities.Now()}); err != nil {
				t.Fatal(err)
			}
			panic("boom")
		})
	}()
	if _, err := users.ByUsername(ctx, "carol"); !errors.Is(err, entities.ErrNotFound) {
		t.Fatalf("insert should have rolled back: %v", err)
	}
	// The write lock was released with the transaction: the next writer doesn't wait for it.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err := users.Create(ctx, entities.User{Username: "dave", CreatedAt: entities.Now()}); err != nil {
		t.Fatalf("write after a panicked transaction: %v", err)
	}
}
