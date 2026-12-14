package auth

import (
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
)

func TestThrottleLimitsUsernameAndAddress(t *testing.T) {
	th := NewLoginThrottle(&config.Config{Multi: config.Multi{MaxFailedLogins: 3}})
	now := time.Now()
	for i := range 3 {
		if !th.TryAttempt("ann", "10.0.0.1", now) {
			t.Fatalf("attempt %d refused", i)
		}
	}
	if th.TryAttempt("ann", "10.0.0.2", now) {
		t.Fatal("4th attempt for the name should be refused from any address")
	}
	if !th.TryAttempt("ann", "10.0.0.2", now.Add(16*time.Minute)) {
		t.Fatal("the window should slide")
	}
	th.Succeeded("ann", "10.0.0.2")
	if !th.TryAttempt("ann", "10.0.0.3", now.Add(16*time.Minute)) {
		t.Fatal("success clears the name's slot")
	}
}

func TestAddressKeyGroupsIPv6By64(t *testing.T) {
	if addressKey("2001:db8:1:2::1") != addressKey("[2001:db8:1:2:ffff::9]") {
		t.Error("same /64 should share a key")
	}
	if addressKey("2001:db8:1:2::1") == addressKey("2001:db8:1:3::1") {
		t.Error("different /64s should differ")
	}
	if addressKey("::ffff:10.0.0.1") != "10.0.0.1" {
		t.Error(addressKey("::ffff:10.0.0.1"))
	}
}

func TestCallerLimits(t *testing.T) {
	read := entities.Caller{Admin: true, RoleCap: entities.RoleViewer}
	if read.Effective(entities.RoleOwner) != entities.RoleViewer || read.CanAdminister() {
		t.Error("a read token acts as viewer and can't administer")
	}
	bound := entities.Caller{Admin: true, RoleCap: entities.RoleOwner, WorkspaceID: 7}
	if bound.CanAdminister() || bound.MayUse(8) || !bound.MayUse(7) {
		t.Error("a bound admin token is limited to its workspace and can't administer")
	}
	session := entities.Caller{Admin: true}
	if session.Effective(entities.RoleEditor) != entities.RoleEditor || !session.CanAdminister() {
		t.Error("a session has no cap")
	}
}

func TestPasswords(t *testing.T) {
	h, err := HashPassword("correct-horse")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(h, "correct-horse") || VerifyPassword(h, "wrong-horse") || VerifyPassword("", "anything") {
		t.Error("verify")
	}
	if RequireStrongPassword("short") == nil {
		t.Error("short password accepted")
	}
}

func TestSecretBoxBindsContext(t *testing.T) {
	dir := t.TempDir()
	b := NewSecretBox(&config.Config{DataDir: dir}, slog.New(slog.DiscardHandler))
	sealed, err := b.Seal("sk-123", "llm-key:1")
	if err != nil {
		t.Fatal(err)
	}
	// The generated key is private, and no temporary copy of it is left behind.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "secret.key" {
		t.Fatalf("data dir holds %v", entries)
	}
	if info, err := entries[0].Info(); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("secret.key mode %v (%v)", info.Mode(), err)
	}
	// A second box reads the same key back.
	other := NewSecretBox(&config.Config{DataDir: dir}, slog.New(slog.DiscardHandler))
	if got, err := other.Open(sealed, "llm-key:1"); err != nil || got != "sk-123" {
		t.Fatalf("reopened: %q %v", got, err)
	}
	if got, err := b.Open(sealed, "llm-key:1"); err != nil || got != "sk-123" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := b.Open(sealed, "llm-key:2"); err == nil {
		t.Fatal("a ciphertext must not open for another owner")
	}
}

func TestTokenFormat(t *testing.T) {
	ok := "wbk_12_" + "abcdefghijABCDEFGHIJ0123456789-_abcdefghijk"
	if !tokenFormat.MatchString(ok) || tokenFormat.MatchString("wbk_12_short") || tokenFormat.MatchString("xbk_1_"+ok[7:]) {
		t.Error("token format")
	}
}
