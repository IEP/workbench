package store

import (
	"context"
	"testing"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/domain/entities"
)

// Every change bumps the revision, and the search index keeps one document per entity with its code,
// aliases and group titles, through the triggers.
func TestEntityRepoRevisionAndSearch(t *testing.T) {
	ctx := context.Background()
	db := open(t)
	ws, err := NewWorkspaceRepo(db).Create(ctx, entities.Workspace{Slug: "w", Name: "W", CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	repo, index := NewEntityRepo(db), NewSearchIndex(db)
	rev := func() int64 {
		t.Helper()
		n, err := repo.Revision(ctx, ws)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if rev() != 0 {
		t.Fatal("revision before any change")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(repo.PutEntity(ctx, ws, entities.Entity{Code: "VNM", Name: "Vietnam", Kind: entities.KindCountry}))
	r1 := rev()
	must(repo.AddAlias(ctx, ws, entities.EntityAlias{Code: "VNM", Alias: "Viet Nam"}))
	must(repo.PutGroup(ctx, ws, entities.EntityGroup{Name: "asean", Title: "ASEAN"}))
	must(repo.AddMember(ctx, ws, entities.GroupMember{Group: "asean", Code: "VNM", From: null.IntFrom(1995)}))
	if rev() <= r1 {
		t.Fatal("revision didn't move")
	}
	for _, q := range []string{"viet nam", "VNM", "asean"} {
		docs, err := index.Search(ctx, ws, []string{q}, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(docs) != 1 || docs[0].Kind != entities.SearchEntity || docs[0].Title != "Vietnam" {
			t.Fatalf("%s: %+v", q, docs)
		}
	}
	if ok, err := repo.DeleteGroup(ctx, ws, "asean"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if docs, _ := index.Search(ctx, ws, []string{"asean"}, 10); len(docs) != 0 {
		t.Fatalf("group gone, still found: %+v", docs)
	}
	reg, err := repo.Registry(ctx, ws)
	if err != nil || len(reg.Entities) != 1 || len(reg.Aliases) != 1 || len(reg.Members) != 0 {
		t.Fatalf("registry %+v %v", reg, err)
	}
	if ok, err := repo.DeleteEntity(ctx, ws, "VNM"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if docs, _ := index.Search(ctx, ws, []string{"vietnam"}, 10); len(docs) != 0 {
		t.Fatalf("entity gone, still found: %+v", docs)
	}
}
