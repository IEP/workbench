package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/IEP/workbench/internal/config"
)

// LoginThrottle slows password guessing with two sliding 15-minute windows per attempt.
//
//   - Per username: one fixed-size table for every name, existing or not (identical code path, so the
//     answers never reveal whether an account exists). Slots are chosen by an HMAC with a random
//     per-process key, so nobody can aim collisions at a particular account; memory is fixed.
//   - Per address (IPv6 grouped by /64). Bounded: when full, new addresses aren't tracked and the
//     username limit still protects every account. Deliberately no global counter: under a
//     distributed flood that would lock everyone out.
//
// An attempt is reserved before the password is checked, so concurrent guesses can't all slip past.
//
// Trade-off, chosen deliberately: real and made-up names share the table, so someone spraying names
// can collide with a real account's slot. With the keyed hash they can't aim at one account; exact
// counters for real accounts would avoid that but reveal which accounts exist.
type LoginThrottle struct {
	max  int
	key  [32]byte
	mu   sync.Mutex
	ring []time.Time // per slot, the last max attempt times
	next []int
	// Per address, attempt times within the window.
	addresses map[string][]time.Time
}

const (
	throttleWindow = 15 * time.Minute
	throttleSlots  = 1 << 16
	maxAddresses   = 100_000
)

// NewLoginThrottle allows cfg.Multi.MaxFailedLogins attempts per username (and three times as many
// per address) in each window. Its tables are allocated up front.
func NewLoginThrottle(cfg *config.Config) *LoginThrottle {
	m := max(1, cfg.Multi.MaxFailedLogins)
	t := &LoginThrottle{
		max: m, ring: make([]time.Time, throttleSlots*m), next: make([]int, throttleSlots),
		addresses: map[string][]time.Time{},
	}
	_, _ = rand.Read(t.key[:]) // never fails: crypto/rand crashes the program instead
	return t
}

// TryAttempt reserves an attempt, or reports false when the username or address is over its limit.
func (t *LoginThrottle) TryAttempt(username, address string, now time.Time) bool {
	cutoff := now.Add(-throttleWindow)
	slot := t.slot(username)
	addr := addressKey(address)
	t.mu.Lock()
	defer t.mu.Unlock()
	// The oldest entry of a full ring still inside the window means max attempts within the window.
	nameBlocked := t.ring[slot*t.max+t.next[slot]].After(cutoff)
	a, tracked := t.addresses[addr]
	if !tracked && len(t.addresses) < maxAddresses {
		tracked = true
	}
	if !tracked {
		if nameBlocked {
			return false
		}
		t.record(slot, now)
		return true
	}
	a = prune(a, cutoff)
	if nameBlocked || len(a) >= t.max*3 {
		t.addresses[addr] = a
		return false
	}
	t.record(slot, now)
	t.addresses[addr] = append(a, now)
	return true
}

// Succeeded clears the username's slot and gives back the address's reserved attempt.
func (t *LoginThrottle) Succeeded(username, address string) {
	slot := t.slot(username)
	addr := addressKey(address)
	t.mu.Lock()
	defer t.mu.Unlock()
	clear(t.ring[slot*t.max : slot*t.max+t.max])
	t.next[slot] = 0
	if a := t.addresses[addr]; len(a) > 0 {
		t.addresses[addr] = a[:len(a)-1]
	}
}

// Expire forgets addresses with no attempt in the window.
func (t *LoginThrottle) Expire(now time.Time) {
	cutoff := now.Add(-throttleWindow)
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, a := range t.addresses {
		if a = prune(a, cutoff); len(a) == 0 {
			delete(t.addresses, k)
		} else {
			t.addresses[k] = a
		}
	}
}

func (t *LoginThrottle) record(slot int, now time.Time) {
	t.ring[slot*t.max+t.next[slot]] = now
	t.next[slot] = (t.next[slot] + 1) % t.max
}

func (t *LoginThrottle) slot(username string) int {
	mac := hmac.New(sha256.New, t.key[:])
	mac.Write([]byte(username))
	h := mac.Sum(nil)
	return (int(h[0])<<8 | int(h[1])) & (throttleSlots - 1)
}

func prune(a []time.Time, cutoff time.Time) []time.Time {
	i := 0
	for i < len(a) && !a[i].After(cutoff) {
		i++
	}
	return a[i:]
}

// addressKey is an IPv4 address as is, an IPv6 address by its /64 (a host or ISP customer typically
// gets a whole /64).
func addressKey(address string) string {
	ip, err := netip.ParseAddr(strings.Trim(address, "[]"))
	if err != nil {
		return address
	}
	ip = ip.Unmap()
	if ip.Is4() {
		return ip.String()
	}
	b := ip.As16()
	return fmt.Sprintf("v6:%x", b[:8])
}
