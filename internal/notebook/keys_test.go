package notebook

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/store"
)

func TestCellKeys(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "wb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	users := store.NewUserRepo(db)
	uid, err := users.Create(ctx, entities.User{Username: "ann", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	wsID, err := store.NewWorkspaceRepo(db).Create(ctx, entities.Workspace{Slug: "w", Name: "W", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	access := entities.WorkspaceAccess{Workspace: entities.Workspace{ID: wsID}, UserID: uid, Role: entities.RoleEditor, Via: entities.ViaCLI}
	s := NewService(db.Tx(), store.NewNotebookRepo(db), store.NewCellRepo(db), store.NewRevisionRepo(db), store.NewFolderRepo(db), users)
	nb, err := s.Create(ctx, access, "Keys", null.Int{})
	if err != nil {
		t.Fatal(err)
	}

	a, err := s.AddCell(ctx, access, nb.ID, NewCell{Kind: entities.CellSQL, Content: "SELECT 1", Name: null.StringFrom("One"), Key: null.StringFrom(" 01_one ")})
	if err != nil || a.Key.String != "01_one" || a.Name.String != "One" {
		t.Fatalf("%+v %v", a, err)
	}
	if _, err := s.AddCell(ctx, access, nb.ID, NewCell{Kind: entities.CellSQL, Key: null.StringFrom("01_one")}); apperr.KindOf(err) != apperr.KindConflict {
		t.Errorf("duplicate key: %v", err)
	}
	if _, err := s.AddCell(ctx, access, nb.ID, NewCell{Kind: entities.CellSQL, Key: null.StringFrom("has space")}); apperr.KindOf(err) != apperr.KindInvalid {
		t.Errorf("bad key: %v", err)
	}
	b, err := s.AddCell(ctx, access, nb.ID, NewCell{Kind: entities.CellMarkdown, Content: "# Hi"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateCell(ctx, access, nb.ID, b.ID, CellPatch{Key: null.StringFrom("01_one")}); apperr.KindOf(err) != apperr.KindConflict {
		t.Errorf("taken key on update: %v", err)
	}

	// An update that changes nothing saves nothing: no revision, same updated_at.
	same, err := s.UpdateCell(ctx, access, nb.ID, a.ID, CellPatch{Content: null.StringFrom("SELECT 1"), Key: null.StringFrom("01_one"), Name: null.StringFrom("One")})
	if err != nil || !same.UpdatedAt.Equal(a.UpdatedAt) {
		t.Errorf("no-op update: %+v %v", same, err)
	}
	if h, _ := s.History(ctx, access, nb.ID, 10); len(h) != 0 {
		t.Errorf("no-op update made %d revisions", len(h))
	}

	// A deleted cell comes back with its key, unless the key was taken meanwhile.
	if err := s.DeleteCell(ctx, access, nb.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	h, err := s.History(ctx, access, nb.ID, 10)
	if err != nil || len(h) != 1 || h[0].Key.String != "01_one" {
		t.Fatalf("history %+v %v", h, err)
	}
	back, err := s.Restore(ctx, access, nb.ID, h[0].ID)
	if err != nil || back.Key.String != "01_one" {
		t.Fatalf("restore %+v %v", back, err)
	}
	if err := s.DeleteCell(ctx, access, nb.ID, back.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateCell(ctx, access, nb.ID, b.ID, CellPatch{Key: null.StringFrom("01_one")}); err != nil {
		t.Fatal(err)
	}
	h, _ = s.History(ctx, access, nb.ID, 10)
	var deleted int64
	for _, r := range h {
		if r.CellID == back.ID && r.Action == entities.RevisionDelete {
			deleted = r.ID
		}
	}
	again, err := s.Restore(ctx, access, nb.ID, deleted)
	if err != nil || again.Key.Valid {
		t.Errorf("restore with the key taken: %+v %v", again, err)
	}
}
