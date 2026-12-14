package entities

import (
	"time"

	"github.com/guregu/null/v6"
)

// User is an account: someone who can sign in, or the one local user of single-user mode.
type User struct {
	ID           int64
	Username     string
	DisplayName  string
	PasswordHash null.String
	// "issuer|subject" of an organization sign-in.
	OIDCSubject null.String
	Admin       bool
	// Disabled accounts can't sign in and their sessions and tokens stop working.
	Disabled  bool
	CreatedAt time.Time
}

// Session is a browser sign-in. The cookie holds a random token; only its hash is kept.
type Session struct {
	ID         int64
	UserID     int64
	TokenHash  string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastSeenAt time.Time
	UserAgent  null.String
}

// TokenScope is what a personal access token may do, from least to most.
type TokenScope string

// The token scopes. RoleCap maps each to the workspace role it may act with.
const (
	ScopeRead  TokenScope = "read"
	ScopeWrite TokenScope = "write"
	ScopeAdmin TokenScope = "admin"
)

// RoleCap is the highest workspace role a token of this scope may act with.
func (s TokenScope) RoleCap() Role {
	switch s {
	case ScopeAdmin:
		return RoleOwner
	case ScopeWrite:
		return RoleEditor
	}
	return RoleViewer
}

// APIToken is a personal access token: wbk_<id>_<secret>; only SHA-256(secret) is kept.
type APIToken struct {
	ID         int64
	UserID     int64
	Name       string
	SecretHash string
	Scope      TokenScope
	// Null: every workspace of the user.
	WorkspaceID null.Int
	CreatedAt   time.Time
	ExpiresAt   null.Time
	LastUsedAt  null.Time
	RevokedAt   null.Time
}

// Provider is an LLM API the assistant can talk to with a user's key.
type Provider string

// The supported providers. Gemini is reached through its OpenAI-compatible endpoint;
// ProviderOpenAICompatible is any other server speaking that protocol at a base URL the user gives.
const (
	ProviderAnthropic        Provider = "anthropic"
	ProviderOpenAI           Provider = "openai"
	ProviderOpenAICompatible Provider = "openai_compatible"
	ProviderGemini           Provider = "gemini"
)

// ProviderKey is a user's LLM provider key, AES-256-GCM encrypted under the server's secret key.
type ProviderKey struct {
	ID        int64
	UserID    int64
	Provider  Provider
	Label     string
	Model     string
	BaseURL   null.String
	KeyEnc    string
	KeyLast4  string
	CreatedAt time.Time
}
