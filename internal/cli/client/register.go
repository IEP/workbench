// Package client is the client side of the workbench CLI: commands that drive a running workbench
// server over Connect RPC.
package client

import (
	"strings"

	"github.com/spf13/cobra"
)

const (
	defaultServer = "http://127.0.0.1:8080"
	envServer     = "WORKBENCH_URL"
	envToken      = "WORKBENCH_TOKEN"
	envWorkspace  = "WORKBENCH_WORKSPACE"
)

// cmdName is the name the CLI runs under, workbench or workbench-client, for the commands that examples and
// hints tell the user to run. Register sets it from the root command.
var cmdName = "workbench"

// cmdLine is a command line to suggest to the user: args after the CLI's own name.
func cmdLine(args string) string { return cmdName + " " + args }

// Register adds the client commands and their persistent flags (--server, --token, --workspace,
// --json) to root.
func Register(root *cobra.Command) {
	cmdName = root.Name()
	a := &app{}
	pf := root.PersistentFlags()
	pf.StringVar(&a.serverFlag, "server", defaultServer, "workbench server URL (env "+envServer+")")
	pf.StringVar(&a.tokenFlag, "token", "", "access token, sent as a bearer token (env "+envToken+")")
	pf.StringVarP(&a.workspaceFlag, "workspace", "w", "", "workspace id or slug (env "+envWorkspace+")")
	pf.BoolVar(&a.json, "json", false, "machine-readable output (JSON, or NDJSON for rows)")
	a.flags = pf

	root.AddCommand(
		a.workspacesCmd(),
		a.tablesCmd(),
		a.queryCmd(),
		a.lineageCmd(),
		a.searchCmd(),
		a.notebooksCmd(),
		a.foldersCmd(),
		a.cellsCmd(),
		a.chartsCmd(),
		a.paramsCmd(),
		a.historyCmd(),
		a.sourcesCmd(),
		a.importsCmd(),
		a.connectionsCmd(),
		a.analysesCmd(),
		a.macrosCmd(),
		a.cubesCmd(),
		a.entitiesCmd(),
		a.checksCmd(),
		a.skillCmd(),
	)
	// The examples are written for workbench; under another name, they name that one.
	if cmdName != "workbench" {
		renameExamples(root)
	}
}

func renameExamples(c *cobra.Command) {
	c.Example = strings.ReplaceAll(c.Example, "workbench ", cmdName+" ")
	for _, sub := range c.Commands() {
		renameExamples(sub)
	}
}
