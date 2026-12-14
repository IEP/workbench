// Package auth answers who is calling: single-user mode's fixed local user, a session cookie, or a
// personal access token. It also keeps accounts, sessions, tokens and encrypted secrets.
package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"

	"golang.org/x/crypto/bcrypt"

	"github.com/IEP/workbench/internal/apperr"
)

// MinPasswordLength is the shortest password RequireStrongPassword accepts, in bytes.
const MinPasswordLength = 10

const (
	maxPasswordLength = 72 // bcrypt's limit
	bcryptCost        = 12
)

// dummyHash is verified against when the username is unknown, so both cases take the same time.
// It is computed on first use: at bcryptCost that takes a noticeable fraction of a second, which
// commands that never check a password shouldn't pay.
var dummyHash = sync.OnceValue(func() []byte {
	// Fails only for passwords over 72 bytes or an invalid cost; neither applies.
	h, _ := bcrypt.GenerateFromPassword([]byte("not-a-real-password-xyz"), bcryptCost)
	return h
})

// HashPassword is the bcrypt hash to store for password.
func HashPassword(password string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	return string(h), err
}

// VerifyPassword checks password against hash; an empty hash (no password set) never matches but
// costs the same time.
func VerifyPassword(hash, password string) bool {
	h := []byte(hash)
	if hash == "" {
		h = dummyHash()
	}
	ok := bcrypt.CompareHashAndPassword(h, []byte(password)) == nil
	return ok && hash != ""
}

// RequireStrongPassword refuses passwords bcrypt can't take whole or that are too short to resist
// guessing. The error is shown to the user.
func RequireStrongPassword(password string) error {
	if len(password) < MinPasswordLength {
		return apperr.Invalid("Passwords need at least %d characters", MinPasswordLength)
	}
	if len(password) > maxPasswordLength {
		return apperr.Invalid("Password too long (at most %d bytes)", maxPasswordLength)
	}
	return nil
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
