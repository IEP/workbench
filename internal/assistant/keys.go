package assistant

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/tx"
)

// defaultModel is the model a new key gets when none is given. Only Anthropic has one; other
// providers' model names change too often to guess.
func defaultModel(p entities.Provider) string {
	if p == entities.ProviderAnthropic {
		return "claude-opus-5-5"
	}
	return ""
}

// baseURL is the Chat Completions endpoint of a provider with a fixed one ("" for Anthropic, which
// the SDK reaches, and for OpenAI-compatible servers, whose URL the user gives).
func baseURL(p entities.Provider) string {
	switch p {
	case entities.ProviderOpenAI:
		return "https://api.openai.com/v1"
	case entities.ProviderGemini:
		return "https://generativelanguage.googleapis.com/v1beta/openai"
	}
	return ""
}

// Keys are users' own LLM provider keys: stored encrypted, never returned (only the last four
// characters).
type Keys struct {
	tx     tx.Runner
	keys   domain.ProviderKeyRepo
	box    *auth.SecretBox
	cfg    *config.Config
	lookup lookupFunc
}

// NewKeys stores keys sealed in box and checks user-supplied endpoints against cfg's address rules.
func NewKeys(tx tx.Runner, keys domain.ProviderKeyRepo, box *auth.SecretBox, cfg *config.Config) *Keys {
	return &Keys{tx: tx, keys: keys, box: box, cfg: cfg, lookup: net.DefaultResolver.LookupIPAddr}
}

// NewKey is a key to add. Empty strings are unset.
type NewKey struct {
	Provider string
	Label    string
	Model    string
	BaseURL  string
	APIKey   string
}

// Resolved is a usable key, decrypted only for the duration of a request.
type Resolved struct {
	ID       int64
	Provider entities.Provider
	Model    string
	BaseURL  string
	// The checked address to connect to for a user-supplied base URL (nil: the provider's own host).
	Address net.IP
	APIKey  string
}

// NativeFor names the provider-native history this key can continue.
func (r Resolved) NativeFor() string { return string(r.Provider) + ":" + r.Model }

// List is the user's keys, without their secrets.
func (k *Keys) List(ctx context.Context, userID int64) ([]entities.ProviderKey, error) {
	return k.keys.ListForUser(ctx, userID)
}

// Create checks and stores a key for the user, sealed. A user-supplied endpoint must resolve to
// allowed addresses.
func (k *Keys) Create(ctx context.Context, userID int64, req NewKey) (entities.ProviderKey, error) {
	if strings.TrimSpace(req.Provider) == "" {
		return entities.ProviderKey{}, apperr.Invalid("provider is required")
	}
	provider := entities.Provider(strings.ToLower(strings.TrimSpace(req.Provider)))
	switch provider {
	case entities.ProviderAnthropic, entities.ProviderOpenAI, entities.ProviderOpenAICompatible, entities.ProviderGemini:
	default:
		return entities.ProviderKey{}, apperr.Invalid("provider must be anthropic, openai, openai_compatible or gemini")
	}
	if strings.TrimSpace(req.APIKey) == "" || len(req.APIKey) > 500 {
		return entities.ProviderKey{}, apperr.Invalid("apiKey is required")
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = defaultModel(provider)
	}
	if model == "" {
		return entities.ProviderKey{}, apperr.Invalid("model is required for %s", provider)
	}
	var baseURL null.String
	if provider == entities.ProviderOpenAICompatible {
		u, err := k.checkBaseURL(ctx, req.BaseURL)
		if err != nil {
			return entities.ProviderKey{}, err
		}
		baseURL = null.StringFrom(u)
	}
	key := strings.TrimSpace(req.APIKey)
	label := strings.TrimSpace(req.Label)
	if label == "" {
		label = string(provider) + " · " + model
	}
	if r := []rune(label); len(r) > 80 {
		label = string(r[:80])
	}
	last4 := "****"
	if len(key) > 4 {
		last4 = key[len(key)-4:]
	}
	pk := entities.ProviderKey{
		UserID: userID, Provider: provider, Label: label, Model: model, BaseURL: baseURL, KeyEnc: "pending",
		KeyLast4: last4, CreatedAt: time.Now().UTC(),
	}
	err := k.tx.Execute(ctx, func(ctx context.Context) error {
		id, err := k.keys.Create(ctx, pk)
		if err != nil {
			return err
		}
		pk.ID = id
		// Sealed with the owner and id as associated data: a row copied elsewhere doesn't decrypt.
		sealed, err := k.box.Seal(key, keyContext(userID, id))
		if err != nil {
			return fmt.Errorf("seal provider key: %w", err)
		}
		pk.KeyEnc = sealed
		return k.keys.SetKeyEnc(ctx, id, sealed)
	})
	if err != nil {
		return entities.ProviderKey{}, err
	}
	return pk, nil
}

// Delete deletes one of the user's keys; another user's key is not found.
func (k *Keys) Delete(ctx context.Context, userID, id int64) error {
	return k.tx.Execute(ctx, func(ctx context.Context) error {
		if _, err := k.owned(ctx, userID, id); err != nil {
			return err
		}
		return k.keys.Delete(ctx, id)
	})
}

// Resolve decrypts the user's key and, for a user-supplied endpoint, checks and pins its address.
func (k *Keys) Resolve(ctx context.Context, userID, id int64) (Resolved, error) {
	pk, err := k.owned(ctx, userID, id)
	if err != nil {
		return Resolved{}, err
	}
	r := Resolved{ID: pk.ID, Provider: pk.Provider, Model: pk.Model, BaseURL: baseURL(pk.Provider)}
	if pk.Provider == entities.ProviderOpenAICompatible {
		if r.BaseURL, err = k.checkBaseURL(ctx, pk.BaseURL.String); err != nil {
			return Resolved{}, err
		}
		// Resolve once, check, and connect to exactly that address: a DNS answer can't change in between.
		u, _ := url.Parse(r.BaseURL)
		if r.Address, err = k.resolveChecked(ctx, u.Hostname()); err != nil {
			return Resolved{}, err
		}
	}
	if r.APIKey, err = k.box.Open(pk.KeyEnc, keyContext(userID, pk.ID)); err != nil {
		return Resolved{}, apperr.Conflict("This key can't be decrypted: the server's secret key changed. Delete the key and add it again.")
	}
	return r, nil
}

func (k *Keys) owned(ctx context.Context, userID, id int64) (entities.ProviderKey, error) {
	pk, err := k.keys.Get(ctx, id)
	if errors.Is(err, entities.ErrNotFound) || (err == nil && pk.UserID != userID) {
		return entities.ProviderKey{}, apperr.NotFound("Key not found")
	}
	return pk, err
}

func keyContext(userID, keyID int64) string { return fmt.Sprintf("provider_key:%d:%d", userID, keyID) }
