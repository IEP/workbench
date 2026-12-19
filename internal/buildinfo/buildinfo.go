// Package buildinfo is what a workbench binary knows about its own build: its version, and the API revision the
// server and the CLI exchange in headers so a client can tell when the server behind it is older.
package buildinfo

import "runtime/debug"

// APIRevision is the revision of the RPC API this build speaks. Bump it when a change adds a request field or an
// RPC that an older server would ignore or not have: protobuf drops unknown fields silently, so without this a
// newer client against an older server would get a result that looks right but left the new option out. Changes
// that only add response fields, or that an older server rejects on its own, need no bump.
// Revision 1 is the API as of the first build that sends it: servers that send no revision speak it. Revision 2
// adds cell_id to export, estimate and analysis updates, and the assistant mode.
const APIRevision = 2

// Headers the server sets on every response, and the CLI on every request.
const (
	HeaderVersion     = "X-Workbench-Version"
	HeaderAPIRevision = "X-Workbench-Api-Revision"
)

// version is set at link time by release builds:
//
//	go build -ldflags "-X github.com/IEP/workbench/internal/buildinfo.version=v1.2.3"
var version string

// Version is the release this binary was built from: the version set at link time, else the one the go command
// recorded (a tag or pseudo-version, when built from a git checkout), else "dev".
func Version() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}
