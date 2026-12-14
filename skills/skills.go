// Package skills holds the agent skills shipped with the workbench CLI.
package skills

import _ "embed"

// Workbench is the SKILL.md teaching an agent to use a workbench server through the CLI.
//
//go:embed workbench/SKILL.md
var Workbench string
