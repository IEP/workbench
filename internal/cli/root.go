// Package cli is the workbench command: `serve` runs the server, the other commands talk to one.
package cli

import (
	"github.com/spf13/cobra"

	"github.com/IEP/workbench/internal/buildinfo"
	"github.com/IEP/workbench/internal/cli/client"
)

// Root is the workbench command tree.
func Root() *cobra.Command {
	root := &cobra.Command{
		Use:   "workbench",
		Short: "A self-hosted data workbench: import data, analyze it with SQL (DuckDB) in notebooks",
		Long: "workbench serve runs the server. Every other command talks to a running server over its API:\n" +
			"point it there with --server (WORKBENCH_URL) and, in multi-user mode, a token (WORKBENCH_TOKEN).",
		Version:      buildinfo.Version(),
		SilenceUsage: true,
	}
	root.AddCommand(serveCmd())
	client.Register(root)
	return root
}
