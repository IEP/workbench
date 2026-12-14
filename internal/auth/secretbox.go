package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/IEP/workbench/internal/config"
)

// SecretBox is AES-256-GCM for secrets at rest. Each value gets a random 96-bit nonce; the associated
// data binds a ciphertext to its purpose and owner, so a row copied to another user doesn't decrypt.
type SecretBox struct {
	cfg  *config.Config
	log  *slog.Logger
	once sync.Once
	aead cipher.AEAD
	err  error
}

// NewSecretBox is a box keyed by cfg.SecretKey or, without one, by the key file in the data
// directory (created on first use).
func NewSecretBox(cfg *config.Config, log *slog.Logger) *SecretBox {
	return &SecretBox{cfg: cfg, log: log}
}

// Seal encrypts plaintext bound to context (which Open must be given again), as base64.
func (b *SecretBox) Seal(plaintext, context string) (string, error) {
	aead, err := b.key()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte(plaintext), []byte(context))), nil
}

// Open decrypts what Seal returned for the same context. Any failure (another key, another context,
// damaged data) is the same error.
func (b *SecretBox) Open(sealed, context string) (string, error) {
	aead, err := b.key()
	if err != nil {
		return "", err
	}
	errUndecryptable := errors.New("a stored secret can't be decrypted (was the server's secret key changed?)")
	all, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || len(all) < aead.NonceSize() {
		return "", errUndecryptable
	}
	plain, err := aead.Open(nil, all[:aead.NonceSize()], all[aead.NonceSize():], []byte(context))
	if err != nil {
		return "", errUndecryptable
	}
	return string(plain), nil
}

func (b *SecretBox) key() (cipher.AEAD, error) {
	b.once.Do(func() {
		var raw []byte
		raw, b.err = b.loadOrCreate()
		if b.err != nil {
			return
		}
		block, err := aes.NewCipher(raw)
		if err != nil {
			b.err = err
			return
		}
		b.aead, b.err = cipher.NewGCM(block)
	})
	return b.aead, b.err
}

func (b *SecretBox) loadOrCreate() ([]byte, error) {
	if b.cfg.SecretKey != "" {
		return decodeKey(b.cfg.SecretKey, "secret_key")
	}
	file := filepath.Join(b.cfg.DataDir, "secret.key")
	if data, err := os.ReadFile(file); err == nil {
		return decodeKey(string(data), file)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s (or set secret_key instead): %w", file, err)
	}
	if err := os.MkdirAll(b.cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create the data directory for the secret key: %w", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	// Written to a private temporary file (os.CreateTemp makes it 0600) and linked into place.
	tmp, err := os.CreateTemp(b.cfg.DataDir, "secret*.tmp")
	if err != nil {
		return nil, fmt.Errorf("create the secret key file: %w", err)
	}
	defer func() {
		// Linked or not, the temporary name must go: it holds the key too.
		if err := os.Remove(tmp.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {
			b.log.Warn("remove the temporary copy of the secret key; delete it by hand", "file", tmp.Name(), "err", err)
		}
	}()
	if _, err := tmp.WriteString(base64.StdEncoding.EncodeToString(key) + "\n"); err != nil {
		_ = tmp.Close()
		return nil, fmt.Errorf("write the secret key file: %w", err)
	}
	// On disk before it's linked: a key lost in a crash would leave every stored secret undecryptable.
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return nil, fmt.Errorf("write the secret key file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("write the secret key file: %w", err)
	}
	// Never replaces an existing key: if another process created one meanwhile, use that.
	if err := os.Link(tmp.Name(), file); err != nil {
		if errors.Is(err, os.ErrExist) {
			data, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			return decodeKey(string(data), file)
		}
		return nil, fmt.Errorf("create %s: %w", file, err)
	}
	b.log.Warn("generated a secret key for stored credentials; keep the file (in a container: on a volume) and back it up, or set secret_key; without it stored keys can't be decrypted",
		"file", file)
	return key, nil
}

func decodeKey(b64, where string) ([]byte, error) {
	k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil || len(k) != 32 {
		return nil, fmt.Errorf("%s must be base64 of 32 bytes", where)
	}
	return k, nil
}
