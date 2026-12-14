// Package entities holds the workbench's entities: plain values with no knowledge of storage, protobuf
// messages or HTTP.
package entities

import (
	"errors"
	"strings"
	"time"

	"github.com/IEP/workbench/internal/apperr"
)

// ErrNotFound is what repositories (package domain) return when a row doesn't exist. Services turn it into a
// caller-facing apperr.NotFound with their own wording.
var ErrNotFound = errors.New("not found")

// Role is a workspace role, ordered by privilege.
type Role int

// The workspace roles. They start at one: the zero Role is no role at all (and, in Caller.RoleCap, no cap).
const (
	// RoleViewer may browse and query.
	RoleViewer Role = iota + 1
	// RoleEditor may also import, edit notebooks, analyses and connections.
	RoleEditor
	// RoleOwner may also manage members and delete the workspace.
	RoleOwner
)

// AtLeast reports whether r carries every privilege of other.
func (r Role) AtLeast(other Role) bool { return r >= other }

// String is the role's name as stored and shown: "viewer", "editor" or "owner" ("" for no role).
func (r Role) String() string {
	switch r {
	case RoleViewer:
		return "viewer"
	case RoleEditor:
		return "editor"
	case RoleOwner:
		return "owner"
	}
	return ""
}

// ParseRole reads "owner", "editor" or "viewer".
func ParseRole(s string) (Role, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "viewer":
		return RoleViewer, nil
	case "editor":
		return RoleEditor, nil
	case "owner":
		return RoleOwner, nil
	}
	return 0, apperr.Invalid("role must be owner, editor or viewer")
}

// Now is the current time in UTC, at the precision the metadata store keeps (milliseconds).
func Now() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }
