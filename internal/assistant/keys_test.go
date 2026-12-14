package assistant

import (
	"context"
	"strings"
	"testing"

	"github.com/IEP/workbench/internal/apperr"
)

func TestKeyValidation(t *testing.T) {
	e := newEnv(t)
	tests := []struct {
		name    string
		key     NewKey
		wantErr string
	}{
		{"no provider", NewKey{APIKey: "k"}, "provider is required"},
		{"unknown provider", NewKey{Provider: "mistral", APIKey: "k"}, "provider must be anthropic, openai, openai_compatible or gemini"},
		{"no key", NewKey{Provider: "anthropic"}, "apiKey is required"},
		{"huge key", NewKey{Provider: "anthropic", APIKey: strings.Repeat("k", 501)}, "apiKey is required"},
		{"no model", NewKey{Provider: "openai", APIKey: "k"}, "model is required for openai"},
		{"no base url", NewKey{Provider: "openai_compatible", Model: "m", APIKey: "k"}, "baseUrl is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := e.keys.Create(context.Background(), e.ann, tt.key)
			if apperr.KindOf(err) != apperr.KindInvalid || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Create = %v, want invalid %q", err, tt.wantErr)
			}
		})
	}
}

func TestKeysAreStoredSealedAndPrivate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	pk, err := e.keys.Create(ctx, e.ann, NewKey{Provider: " Anthropic ", APIKey: " sk-ant-api03-secret-wxyz "})
	if err != nil {
		t.Fatal(err)
	}
	if pk.Model != "claude-opus-5-5" || pk.Label != "anthropic · claude-opus-5-5" || pk.KeyLast4 != "wxyz" {
		t.Fatalf("defaults: %+v", pk)
	}
	if strings.Contains(pk.KeyEnc, "secret") || pk.KeyEnc == "pending" {
		t.Fatalf("stored key isn't sealed: %q", pk.KeyEnc)
	}
	short, err := e.keys.Create(ctx, e.ann, NewKey{Provider: "gemini", Model: "gemini-3", APIKey: "abc", Label: strings.Repeat("é", 90)})
	if err != nil {
		t.Fatal(err)
	}
	if short.KeyLast4 != "****" || len([]rune(short.Label)) != 80 {
		t.Fatalf("short key: %+v", short)
	}

	r, err := e.keys.Resolve(ctx, e.ann, pk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.APIKey != "sk-ant-api03-secret-wxyz" || r.NativeFor() != "anthropic:claude-opus-5-5" || r.Address != nil {
		t.Fatalf("resolved: %+v", r)
	}
	g, err := e.keys.Resolve(ctx, e.ann, short.ID)
	if err != nil || g.BaseURL != "https://generativelanguage.googleapis.com/v1beta/openai" {
		t.Fatalf("gemini: %+v, %v", g, err)
	}

	// Someone else's key is "not found", not usable.
	if _, err := e.keys.Resolve(ctx, e.bob, pk.ID); apperr.KindOf(err) != apperr.KindNotFound {
		t.Fatalf("other user's resolve: %v", err)
	}
	if err := e.keys.Delete(ctx, e.bob, pk.ID); apperr.KindOf(err) != apperr.KindNotFound {
		t.Fatalf("other user's delete: %v", err)
	}
	if ks, _ := e.keys.List(ctx, e.bob); len(ks) != 0 {
		t.Fatalf("bob sees %d keys", len(ks))
	}

	// A sealed key is bound to its row: copied to another key it doesn't decrypt.
	other := e.addKey(t, e.ann, NewKey{Provider: "anthropic", APIKey: "sk-other-1234"})
	if err := e.keys.keys.SetKeyEnc(ctx, other, pk.KeyEnc); err != nil {
		t.Fatal(err)
	}
	if _, err := e.keys.Resolve(ctx, e.ann, other); apperr.KindOf(err) != apperr.KindConflict {
		t.Fatalf("copied ciphertext: %v", err)
	}

	if err := e.keys.Delete(ctx, e.ann, pk.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.keys.Resolve(ctx, e.ann, pk.ID); apperr.KindOf(err) != apperr.KindNotFound {
		t.Fatalf("deleted key: %v", err)
	}
}

func TestPrivateEndpointsRefusedInMultiUserMode(t *testing.T) {
	e := newEnv(t)
	e.cfg.LLM.AllowPrivateBaseURLs.Valid = false
	ctx := context.Background()
	for _, u := range []string{"http://127.0.0.1:11434/v1", "http://169.254.169.254/latest", "http://[::1]:8080/v1", "http://10.1.2.3/v1"} {
		_, err := e.keys.Create(ctx, e.ann, NewKey{Provider: "openai_compatible", Model: "m", BaseURL: u, APIKey: "k-123456"})
		if err == nil || !strings.Contains(err.Error(), "private address") {
			t.Errorf("%s: %v", u, err)
		}
	}

	// Checked again on use: a name that later resolves to a private address is refused.
	e.keys.lookup = lookupTo("93.184.215.14")
	id := e.addKey(t, e.ann, NewKey{Provider: "openai_compatible", Model: "m", BaseURL: "https://llm.example.com/v1", APIKey: "k-123456"})
	e.keys.lookup = lookupTo("10.0.0.7")
	if _, err := e.keys.Resolve(ctx, e.ann, id); err == nil || !strings.Contains(err.Error(), "private address") {
		t.Fatalf("rebinding: %v", err)
	}
	e.keys.lookup = lookupTo("93.184.215.14")
	r, err := e.keys.Resolve(ctx, e.ann, id)
	if err != nil || r.Address.String() != "93.184.215.14" || r.BaseURL != "https://llm.example.com/v1" {
		t.Fatalf("resolve: %+v, %v", r, err)
	}
}
