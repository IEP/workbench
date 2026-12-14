package rpc

import (
	"context"

	"connectrpc.com/connect"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/internal/assistant"
	"github.com/IEP/workbench/internal/domain/entities"
)

// ProviderKeyHandler serves the caller's own LLM provider keys (part of AccountService). Keys are
// managed from a signed-in browser only: a token can't read, add or delete them.
type ProviderKeyHandler struct {
	keys *assistant.Keys
}

// NewProviderKeyHandler builds the handler; newAccountService mounts it with AccountHandler.
func NewProviderKeyHandler(keys *assistant.Keys) *ProviderKeyHandler {
	return &ProviderKeyHandler{keys: keys}
}

func providerKeyToProto(k entities.ProviderKey) *v1.ProviderKey {
	return &v1.ProviderKey{
		Id: k.ID, Provider: string(k.Provider), Label: k.Label, Model: k.Model, BaseUrl: k.BaseURL.Ptr(),
		KeyLast4: k.KeyLast4, CreatedAt: ts(k.CreatedAt),
	}
}

func (h *ProviderKeyHandler) ListProviderKeys(ctx context.Context, _ *connect.Request[v1.ListProviderKeysRequest]) (*connect.Response[v1.ListProviderKeysResponse], error) {
	c, err := sessionCaller(ctx, "Manage provider keys")
	if err != nil {
		return nil, err
	}
	ks, err := h.keys.List(ctx, c.UserID)
	if err != nil {
		return nil, err
	}
	out := &v1.ListProviderKeysResponse{}
	for _, k := range ks {
		out.Keys = append(out.Keys, providerKeyToProto(k))
	}
	return connect.NewResponse(out), nil
}

func (h *ProviderKeyHandler) AddProviderKey(ctx context.Context, req *connect.Request[v1.AddProviderKeyRequest]) (*connect.Response[v1.AddProviderKeyResponse], error) {
	c, err := sessionCaller(ctx, "Manage provider keys")
	if err != nil {
		return nil, err
	}
	m := req.Msg
	k, err := h.keys.Create(ctx, c.UserID, assistant.NewKey{
		Provider: m.Provider, Label: m.GetLabel(), Model: m.GetModel(), BaseURL: m.GetBaseUrl(), APIKey: m.ApiKey,
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.AddProviderKeyResponse{Key: providerKeyToProto(k)}), nil
}

func (h *ProviderKeyHandler) DeleteProviderKey(ctx context.Context, req *connect.Request[v1.DeleteProviderKeyRequest]) (*connect.Response[v1.DeleteProviderKeyResponse], error) {
	c, err := sessionCaller(ctx, "Manage provider keys")
	if err != nil {
		return nil, err
	}
	if err := h.keys.Delete(ctx, c.UserID, req.Msg.Id); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.DeleteProviderKeyResponse{}), nil
}
