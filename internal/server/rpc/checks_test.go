package rpc

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/store"
	"github.com/IEP/workbench/internal/workspace"
)

// Viewers read checks but don't change or run them; only owners see or set the webhook (its URL may
// carry a token). Both are refused before the checks are touched.
func TestCheckRoles(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "wb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	users, wsRepo := store.NewUserRepo(db), store.NewWorkspaceRepo(db)
	now := entities.Now()
	viewer, _ := users.Create(ctx, entities.User{Username: "vic", CreatedAt: now})
	editor, _ := users.Create(ctx, entities.User{Username: "eve", CreatedAt: now})
	ws, err := wsRepo.Create(ctx, entities.Workspace{Slug: "w", Name: "W", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	for user, role := range map[int64]entities.Role{viewer: entities.RoleViewer, editor: entities.RoleEditor} {
		if err := wsRepo.PutMembership(ctx, entities.Membership{WorkspaceID: ws, UserID: user, Role: role}); err != nil {
			t.Fatal(err)
		}
	}
	h := NewCheckHandler(NewAccess(workspace.NewService(db.Tx(), wsRepo, users, nil, slog.New(slog.DiscardHandler))), nil)
	as := func(user int64) context.Context { return auth.WithCaller(ctx, entities.Caller{UserID: user}) }
	def := &v1.CheckDefinition{Table: "t", Kind: "not_null", Columns: []string{"id"}}

	refused := map[string]func() error{
		"viewer adds": func() error {
			_, err := h.AddCheck(as(viewer), connect.NewRequest(&v1.AddCheckRequest{WorkspaceId: ws, Check: def}))
			return err
		},
		"viewer updates": func() error {
			_, err := h.UpdateCheck(as(viewer), connect.NewRequest(&v1.UpdateCheckRequest{WorkspaceId: ws, Id: 1, Check: def}))
			return err
		},
		"viewer removes": func() error {
			_, err := h.RemoveCheck(as(viewer), connect.NewRequest(&v1.RemoveCheckRequest{WorkspaceId: ws, Id: 1}))
			return err
		},
		"viewer runs": func() error {
			_, err := h.RunChecks(as(viewer), connect.NewRequest(&v1.RunChecksRequest{WorkspaceId: ws}))
			return err
		},
		"editor reads the webhook": func() error {
			_, err := h.GetCheckWebhook(as(editor), connect.NewRequest(&v1.GetCheckWebhookRequest{WorkspaceId: ws}))
			return err
		},
		"editor sets the webhook": func() error {
			_, err := h.SetCheckWebhook(as(editor), connect.NewRequest(&v1.SetCheckWebhookRequest{WorkspaceId: ws, Url: "https://example.com"}))
			return err
		},
		"editor tests the webhook": func() error {
			_, err := h.TestCheckWebhook(as(editor), connect.NewRequest(&v1.TestCheckWebhookRequest{WorkspaceId: ws}))
			return err
		},
	}
	for name, call := range refused {
		if err := call(); apperr.KindOf(err) != apperr.KindForbidden {
			t.Errorf("%s: want forbidden, got %v", name, err)
		}
	}
}
