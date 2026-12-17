package store

import (
	"context"
	"testing"
	"time"

	"github.com/IEP/workbench/internal/domain/entities"
)

// A prune deletes only notes nobody saved after it began, so a note put on a macro made again in the
// meantime survives it. Names compare case-insensitively.
func TestDeleteMacroNoteUnchangedSince(t *testing.T) {
	ctx := context.Background()
	db := open(t)
	ws, err := NewWorkspaceRepo(db).Create(ctx, entities.Workspace{Slug: "w", Name: "W", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	notes := NewMacroNoteRepo(db)
	began := entities.Now()
	for _, n := range []entities.MacroNote{
		{WorkspaceID: ws, Macro: "old", Description: "x", UpdatedAt: began.Add(-time.Minute)},
		{WorkspaceID: ws, Macro: "fresh", Description: "y", UpdatedAt: began.Add(time.Second)},
	} {
		if err := notes.Put(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"OLD", "fresh"} {
		if err := notes.DeleteUnchangedSince(ctx, ws, name, began); err != nil {
			t.Fatal(err)
		}
	}
	left, err := notes.List(ctx, ws)
	if err != nil || len(left) != 1 || left[0].Macro != "fresh" {
		t.Fatalf("%+v %v", left, err)
	}
}
