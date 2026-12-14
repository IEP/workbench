package rpc

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/domain/entities"
)

// Provider keys are managed from a signed-in browser only, and a read token can't spend the user's
// provider credits. Both are refused before anything else happens.
func TestAssistantTokenRules(t *testing.T) {
	keys := &ProviderKeyHandler{}
	ask := &AssistantHandler{}
	read := auth.WithCaller(context.Background(), entities.Caller{UserID: 1, ViaToken: true, RoleCap: entities.RoleViewer})
	write := auth.WithCaller(context.Background(), entities.Caller{UserID: 1, ViaToken: true, RoleCap: entities.RoleEditor})

	tests := []struct {
		name string
		call func() error
		want apperr.Kind
	}{
		{"list keys with a token", func() error {
			_, err := keys.ListProviderKeys(write, connect.NewRequest(&v1.ListProviderKeysRequest{}))
			return err
		}, apperr.KindForbidden},
		{"add key with a token", func() error {
			_, err := keys.AddProviderKey(write, connect.NewRequest(&v1.AddProviderKeyRequest{Provider: "anthropic", ApiKey: "k"}))
			return err
		}, apperr.KindForbidden},
		{"delete key with a token", func() error {
			_, err := keys.DeleteProviderKey(read, connect.NewRequest(&v1.DeleteProviderKeyRequest{Id: 1}))
			return err
		}, apperr.KindForbidden},
		{"keys signed out", func() error {
			_, err := keys.ListProviderKeys(context.Background(), connect.NewRequest(&v1.ListProviderKeysRequest{}))
			return err
		}, apperr.KindUnauthenticated},
		{"ask with a read token", func() error {
			return ask.Ask(read, connect.NewRequest(&v1.AskRequest{WorkspaceId: 1, KeyId: 1, Message: "hi"}), nil)
		}, apperr.KindForbidden},
		{"ask without a message", func() error {
			return ask.Ask(write, connect.NewRequest(&v1.AskRequest{WorkspaceId: 1, KeyId: 1, Message: " "}), nil)
		}, apperr.KindInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.call(); apperr.KindOf(err) != tt.want {
				t.Fatalf("got %v, want kind %v", err, tt.want)
			}
		})
	}
}
