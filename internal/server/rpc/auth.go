package rpc

import (
	"context"
	"net"
	"net/http"

	"connectrpc.com/connect"

	v1 "github.com/IEP/workbench/gen/workbench/v1"
	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/workspace"
)

// AuthHandler serves sign-in; every method works without being signed in.
type AuthHandler struct {
	cfg      *config.Config
	accounts *auth.Accounts
	sessions *auth.Sessions
	identity *auth.Identity
}

var _ workbenchv1connect.AuthServiceHandler = (*AuthHandler)(nil)

// NewAuthHandler builds the handler; identity writes the session cookie.
func NewAuthHandler(cfg *config.Config, accounts *auth.Accounts, sessions *auth.Sessions, identity *auth.Identity) *AuthHandler {
	return &AuthHandler{cfg: cfg, accounts: accounts, sessions: sessions, identity: identity}
}

func (h *AuthHandler) Mount(opts ...connect.HandlerOption) (string, http.Handler) {
	return workbenchv1connect.NewAuthServiceHandler(h, opts...)
}

func (h *AuthHandler) GetAuthStatus(ctx context.Context, _ *connect.Request[v1.GetAuthStatusRequest]) (*connect.Response[v1.GetAuthStatusResponse], error) {
	_, signedIn := auth.CallerFrom(ctx)
	return connect.NewResponse(&v1.GetAuthStatusResponse{
		Mode: string(h.cfg.Mode), Authenticated: signedIn, Oidc: h.cfg.Mode == config.ModeMulti && h.cfg.OIDC.Enabled(),
	}), nil
}

func (h *AuthHandler) Login(ctx context.Context, req *connect.Request[v1.LoginRequest]) (*connect.Response[v1.LoginResponse], error) {
	token, err := h.accounts.Login(ctx, req.Msg.Username, req.Msg.Password, peerAddress(req.Peer().Addr), req.Header().Get("User-Agent"))
	if err != nil {
		return nil, err
	}
	res := connect.NewResponse(&v1.LoginResponse{})
	res.Header().Add("Set-Cookie", h.identity.SessionCookieValue(token, int(h.cfg.Multi.SessionTTL.Seconds())))
	return res, nil
}

func (h *AuthHandler) Logout(ctx context.Context, req *connect.Request[v1.LogoutRequest]) (*connect.Response[v1.LogoutResponse], error) {
	if c, err := (&http.Request{Header: req.Header()}).Cookie(auth.SessionCookie); err == nil {
		if err := h.sessions.Revoke(ctx, c.Value); err != nil {
			return nil, err
		}
	}
	res := connect.NewResponse(&v1.LogoutResponse{})
	res.Header().Add("Set-Cookie", h.identity.SessionCookieValue("", 0))
	return res, nil
}

// peerAddress is the client's IP without its port.
func peerAddress(addr string) string {
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return addr
}

// SessionHandler serves who the caller is.
type SessionHandler struct {
	cfg        *config.Config
	accounts   *auth.Accounts
	workspaces *workspace.Service
}

var _ workbenchv1connect.SessionServiceHandler = (*SessionHandler)(nil)

// NewSessionHandler builds the handler; workspaces lists the caller's workspaces.
func NewSessionHandler(cfg *config.Config, accounts *auth.Accounts, workspaces *workspace.Service) *SessionHandler {
	return &SessionHandler{cfg: cfg, accounts: accounts, workspaces: workspaces}
}

func (h *SessionHandler) Mount(opts ...connect.HandlerOption) (string, http.Handler) {
	return workbenchv1connect.NewSessionServiceHandler(h, opts...)
}

func (h *SessionHandler) GetSession(ctx context.Context, _ *connect.Request[v1.GetSessionRequest]) (*connect.Response[v1.GetSessionResponse], error) {
	c, err := auth.RequireCaller(ctx)
	if err != nil {
		return nil, err
	}
	u, err := h.accounts.Get(ctx, c.UserID)
	if err != nil {
		return nil, err
	}
	wss, err := h.workspaces.ListFor(ctx, c)
	if err != nil {
		return nil, err
	}
	out := &v1.GetSessionResponse{Mode: string(h.cfg.Mode), User: &v1.User{Id: u.ID, Username: u.Username, Admin: u.Admin}}
	for _, w := range wss {
		out.Workspaces = append(out.Workspaces, workspaceToProto(w.Workspace, w.Role))
	}
	return connect.NewResponse(out), nil
}

// AccountHandler serves the caller's own password and tokens. Provider keys are served by
// ProviderKeyHandler; AccountService's handler is assembled from both.
type AccountHandler struct {
	cfg      *config.Config
	accounts *auth.Accounts
	tokens   *auth.Tokens
}

// NewAccountHandler builds the handler; newAccountService mounts it with ProviderKeyHandler.
func NewAccountHandler(cfg *config.Config, accounts *auth.Accounts, tokens *auth.Tokens) *AccountHandler {
	return &AccountHandler{cfg: cfg, accounts: accounts, tokens: tokens}
}

func (h *AccountHandler) ChangePassword(ctx context.Context, req *connect.Request[v1.ChangePasswordRequest]) (*connect.Response[v1.ChangePasswordResponse], error) {
	if h.cfg.Mode != config.ModeMulti {
		return nil, apperr.Invalid("Single-user mode has no passwords")
	}
	c, err := sessionCaller(ctx, "Change your password")
	if err != nil {
		return nil, err
	}
	keep := ""
	if ck, err := (&http.Request{Header: req.Header()}).Cookie(auth.SessionCookie); err == nil {
		keep = ck.Value
	}
	if err := h.accounts.ChangeOwnPassword(ctx, c.UserID, req.Msg.CurrentPassword, req.Msg.NewPassword, keep); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.ChangePasswordResponse{}), nil
}

func tokenToProto(t entities.APIToken) *v1.ApiToken {
	return &v1.ApiToken{
		Id: t.ID, Name: t.Name, Scope: string(t.Scope), WorkspaceId: t.WorkspaceID.Ptr(), CreatedAt: ts(t.CreatedAt),
		ExpiresAt: tsNull(t.ExpiresAt), LastUsedAt: tsNull(t.LastUsedAt),
	}
}

func (h *AccountHandler) ListTokens(ctx context.Context, _ *connect.Request[v1.ListTokensRequest]) (*connect.Response[v1.ListTokensResponse], error) {
	c, err := sessionCaller(ctx, "Manage tokens")
	if err != nil {
		return nil, err
	}
	ts, err := h.tokens.List(ctx, c.UserID)
	if err != nil {
		return nil, err
	}
	out := &v1.ListTokensResponse{}
	for _, t := range ts {
		out.Tokens = append(out.Tokens, tokenToProto(t))
	}
	return connect.NewResponse(out), nil
}

func (h *AccountHandler) CreateToken(ctx context.Context, req *connect.Request[v1.CreateTokenRequest]) (*connect.Response[v1.CreateTokenResponse], error) {
	c, err := sessionCaller(ctx, "Manage tokens")
	if err != nil {
		return nil, err
	}
	t, value, err := h.tokens.Create(ctx, c.UserID, auth.NewToken{
		Name: req.Msg.Name, Scope: req.Msg.Scope, WorkspaceID: req.Msg.GetWorkspaceId(), ExpiresInDays: int(req.Msg.GetExpiresInDays()),
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.CreateTokenResponse{Info: tokenToProto(t), Token: value}), nil
}

func (h *AccountHandler) RevokeToken(ctx context.Context, req *connect.Request[v1.RevokeTokenRequest]) (*connect.Response[v1.RevokeTokenResponse], error) {
	c, err := sessionCaller(ctx, "Manage tokens")
	if err != nil {
		return nil, err
	}
	if err := h.tokens.Revoke(ctx, c.UserID, req.Msg.Id); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RevokeTokenResponse{}), nil
}

// AdminHandler serves site administration.
type AdminHandler struct {
	accounts *auth.Accounts
}

var _ workbenchv1connect.AdminServiceHandler = (*AdminHandler)(nil)

// NewAdminHandler builds the handler; every method requires an administrator.
func NewAdminHandler(accounts *auth.Accounts) *AdminHandler { return &AdminHandler{accounts: accounts} }

func (h *AdminHandler) Mount(opts ...connect.HandlerOption) (string, http.Handler) {
	return workbenchv1connect.NewAdminServiceHandler(h, opts...)
}

func (h *AdminHandler) admin(ctx context.Context) (entities.Caller, error) {
	c, err := auth.RequireCaller(ctx)
	if err != nil {
		return c, err
	}
	if !c.CanAdminister() {
		return c, apperr.Forbidden("Requires an administrator")
	}
	return c, nil
}

func adminUserToProto(u entities.User) *v1.AdminUser {
	return &v1.AdminUser{
		Id: u.ID, Username: u.Username, DisplayName: u.DisplayName, Admin: u.Admin, Disabled: u.Disabled,
		CreatedAt: ts(u.CreatedAt),
	}
}

func (h *AdminHandler) ListUsers(ctx context.Context, _ *connect.Request[v1.ListUsersRequest]) (*connect.Response[v1.ListUsersResponse], error) {
	if _, err := h.admin(ctx); err != nil {
		return nil, err
	}
	us, err := h.accounts.List(ctx)
	if err != nil {
		return nil, err
	}
	out := &v1.ListUsersResponse{}
	for _, u := range us {
		out.Users = append(out.Users, adminUserToProto(u))
	}
	return connect.NewResponse(out), nil
}

func (h *AdminHandler) CreateUser(ctx context.Context, req *connect.Request[v1.CreateUserRequest]) (*connect.Response[v1.CreateUserResponse], error) {
	if _, err := h.admin(ctx); err != nil {
		return nil, err
	}
	u, err := h.accounts.Create(ctx, auth.NewUser{
		Username: req.Msg.Username, DisplayName: req.Msg.GetDisplayName(),
		Password: req.Msg.Password, Admin: req.Msg.Admin,
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.CreateUserResponse{User: adminUserToProto(u)}), nil
}

func (h *AdminHandler) UpdateUser(ctx context.Context, req *connect.Request[v1.UpdateUserRequest]) (*connect.Response[v1.UpdateUserResponse], error) {
	c, err := h.admin(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	u, err := h.accounts.Update(ctx, c.UserID, m.Id, auth.UserPatch{
		DisplayName: nullString(m.DisplayName), Admin: nullBool(m.Admin), Disabled: nullBool(m.Disabled), Password: nullString(m.Password),
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.UpdateUserResponse{User: adminUserToProto(u)}), nil
}

func (h *AdminHandler) DeleteUser(ctx context.Context, req *connect.Request[v1.DeleteUserRequest]) (*connect.Response[v1.DeleteUserResponse], error) {
	c, err := h.admin(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.accounts.Delete(ctx, c.UserID, req.Msg.Id); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.DeleteUserResponse{}), nil
}
