package workspace

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/store"
)

// fakeStorage stands in for the engine: it records which workspaces' databases were removed.
type fakeStorage struct {
	mu      sync.Mutex
	removed []int64
}

func (f *fakeStorage) Remove(id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, id)
	return nil
}

func (f *fakeStorage) Usage(context.Context, int64) (duck.Usage, error) {
	return duck.Usage{}, nil
}

type env struct {
	svc     *Service
	storage *fakeStorage
	db      *store.DB
	users   *store.UserRepo
}

func newEnv(t *testing.T) env {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "wb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := &fakeStorage{}
	svc := newService(db.Tx(), store.NewWorkspaceRepo(db), store.NewUserRepo(db), st, slog.New(slog.DiscardHandler))
	return env{svc: svc, storage: st, db: db, users: store.NewUserRepo(db)}
}

func (e env) user(t *testing.T, name string) int64 {
	t.Helper()
	id, err := e.users.Create(context.Background(), entities.User{Username: name, DisplayName: name, CreatedAt: entities.Now()})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func kindOf(err error) apperr.Kind { return apperr.KindOf(err) }

func TestCreateForGivesUniqueSlugs(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	ann := e.user(t, "ann")

	a, err := e.svc.CreateFor(ctx, ann, " Sales & Ops ")
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.svc.CreateFor(ctx, ann, "sales ops")
	if err != nil {
		t.Fatal(err)
	}
	if a.Slug != "sales-ops" || b.Slug != "sales-ops-2" || a.Name != "Sales & Ops" {
		t.Fatalf("slugs %q %q, name %q", a.Slug, b.Slug, a.Name)
	}
	for _, bad := range []string{"", "   ", string(make([]rune, 81))} {
		if _, err := e.svc.CreateFor(ctx, ann, bad); kindOf(err) != apperr.KindInvalid {
			t.Errorf("name %q: %v", bad, err)
		}
	}
}

func TestFailedCreationLeavesNothingBehind(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	ann := e.user(t, "ann")

	// No such account: adding the owner fails after the id was reserved.
	if _, err := e.svc.CreateFor(ctx, 999, "Doomed"); err == nil {
		t.Fatal("want an error")
	}
	// Whatever the failed workspace had on disk is removed with its row.
	if len(e.storage.removed) != 1 {
		t.Fatalf("removed %v", e.storage.removed)
	}
	ws, err := e.svc.CreateFor(ctx, ann, "Second try")
	if err != nil {
		t.Fatal(err)
	}
	list, err := e.svc.ListFor(ctx, entities.Caller{UserID: ann})
	if err != nil || len(list) != 1 {
		t.Fatalf("workspaces: %v %v", list, err)
	}
	// The failed creation's id isn't handed out again: its late cleanup can't hit this workspace.
	if ws.ID == e.storage.removed[0] {
		t.Fatalf("workspace %d reuses the id of a failed creation", ws.ID)
	}
}

func TestDeletedWorkspaceIDsAreNotReused(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	ann := e.user(t, "ann")
	first, err := e.svc.CreateFor(ctx, ann, "First")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := e.svc.Require(ctx, first.ID, entities.Caller{UserID: ann}, entities.RoleOwner)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Delete(ctx, owner); err != nil {
		t.Fatal(err)
	}
	second, err := e.svc.CreateFor(ctx, ann, "Second")
	if err != nil {
		t.Fatal(err)
	}
	if second.ID == first.ID {
		t.Fatalf("a new workspace took over deleted workspace %d's id and database", first.ID)
	}
}

func TestRequire(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	ann, bob, eve := e.user(t, "ann"), e.user(t, "bob"), e.user(t, "eve")
	ws, err := e.svc.CreateFor(ctx, ann, "W")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := e.svc.Require(ctx, ws.ID, entities.Caller{UserID: ann}, entities.RoleOwner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AddMember(ctx, owner, "bob", entities.RoleViewer); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		ws      int64
		caller  entities.Caller
		minimum entities.Role
		want    apperr.Kind // KindInternal: allowed
		role    entities.Role
	}{
		{"owner", ws.ID, entities.Caller{UserID: ann}, entities.RoleOwner, apperr.KindInternal, entities.RoleOwner},
		{"viewer reads", ws.ID, entities.Caller{UserID: bob}, entities.RoleViewer, apperr.KindInternal, entities.RoleViewer},
		{"viewer can't edit", ws.ID, entities.Caller{UserID: bob}, entities.RoleEditor, apperr.KindForbidden, 0},
		{"non-member sees nothing", ws.ID, entities.Caller{UserID: eve}, entities.RoleViewer, apperr.KindNotFound, 0},
		{"unknown workspace", ws.ID + 99, entities.Caller{UserID: ann}, entities.RoleViewer, apperr.KindNotFound, 0},
		{
			"read token caps an owner", ws.ID,
			entities.Caller{UserID: ann, RoleCap: entities.RoleViewer, ViaToken: true},
			entities.RoleViewer, apperr.KindInternal, entities.RoleViewer,
		},
		{
			"read token can't edit", ws.ID,
			entities.Caller{UserID: ann, RoleCap: entities.RoleViewer, ViaToken: true},
			entities.RoleEditor, apperr.KindForbidden, 0,
		},
		{
			"token bound elsewhere", ws.ID,
			entities.Caller{UserID: ann, WorkspaceID: ws.ID + 1, ViaToken: true},
			entities.RoleViewer, apperr.KindNotFound, 0,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, err := e.svc.Require(ctx, c.ws, c.caller, c.minimum)
			if c.want == apperr.KindInternal {
				if err != nil {
					t.Fatal(err)
				}
				if a.Role != c.role || a.Via != entities.ViaUI {
					t.Errorf("role %v via %q", a.Role, a.Via)
				}
				return
			}
			if kindOf(err) != c.want {
				t.Fatalf("got %v, want kind %v", err, c.want)
			}
		})
	}

	// A token's refusal says it's the token, not the membership, that's short.
	_, err = e.svc.Require(ctx, ws.ID, entities.Caller{UserID: ann, RoleCap: entities.RoleViewer, ViaToken: true}, entities.RoleEditor)
	if e, ok := apperr.As(err); !ok || e.Msg != "This token's scope doesn't allow that (requires editor)" {
		t.Errorf("message: %v", err)
	}
	a, err := e.svc.Require(ctx, ws.ID, entities.Caller{UserID: ann, Via: entities.ViaCLI}, entities.RoleViewer)
	if err != nil || a.Via != entities.ViaCLI {
		t.Errorf("via %q, %v", a.Via, err)
	}
}

func TestMembersKeepAnOwner(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	ann, bob := e.user(t, "ann"), e.user(t, "bob")
	ws, err := e.svc.CreateFor(ctx, ann, "W")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := e.svc.Require(ctx, ws.ID, entities.Caller{UserID: ann}, entities.RoleOwner)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := e.svc.AddMember(ctx, owner, "nobody", entities.RoleViewer); kindOf(err) != apperr.KindNotFound {
		t.Errorf("unknown user: %v", err)
	}
	if _, err := e.svc.AddMember(ctx, owner, " BOB ", entities.RoleEditor); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AddMember(ctx, owner, "bob", entities.RoleViewer); kindOf(err) != apperr.KindConflict {
		t.Errorf("duplicate member: %v", err)
	}
	if _, err := e.svc.SetRole(ctx, owner, ann, entities.RoleEditor); kindOf(err) != apperr.KindInvalid {
		t.Errorf("demoting the last owner: %v", err)
	}
	if err := e.svc.RemoveMember(ctx, owner, ann); kindOf(err) != apperr.KindInvalid {
		t.Errorf("the last owner leaving: %v", err)
	}

	editor, err := e.svc.Require(ctx, ws.ID, entities.Caller{UserID: bob}, entities.RoleViewer)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RemoveMember(ctx, editor, ann); kindOf(err) != apperr.KindForbidden {
		t.Errorf("an editor removing someone else: %v", err)
	}

	if _, err := e.svc.SetRole(ctx, owner, bob, entities.RoleOwner); err != nil {
		t.Fatal(err)
	}
	members, err := e.svc.Members(ctx, owner)
	if err != nil || len(members) != 2 || members[0].Username != "ann" || members[1].Role != entities.RoleOwner {
		t.Fatalf("members %+v %v", members, err)
	}
	// With another owner, ann may leave.
	if err := e.svc.RemoveMember(ctx, owner, ann); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureLocalUserIsIdempotent(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	u1, err := e.svc.EnsureLocalUser(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	u2, err := e.svc.EnsureLocalUser(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	list, err := e.svc.ListFor(ctx, entities.Caller{UserID: u1.ID})
	if u1.ID != u2.ID || !u1.Admin || err != nil || len(list) != 1 || list[0].Workspace.Slug != "default" {
		t.Fatalf("users %v %v, workspaces %+v %v", u1, u2, list, err)
	}
}

func TestTableLocks(t *testing.T) {
	l := NewTableLocks()
	release, err := l.Acquire(1, "t")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Acquire(1, "t"); kindOf(err) != apperr.KindConflict {
		t.Errorf("second rebuild of the same table: %v", err)
	}
	if r, ok := l.TryAcquire(2, "t"); !ok {
		t.Error("another workspace's table is independent")
	} else {
		r()
	}
	release()
	release() // releasing twice is harmless
	if _, ok := l.TryAcquire(1, "t"); !ok {
		t.Error("released lock should be free")
	}
}
