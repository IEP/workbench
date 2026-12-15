// Command workbench-client is the workbench command without the server: every command but serve. It has no cgo
// (no DuckDB), so it cross-compiles to any platform Go supports, Windows included.
package main

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/IEP/workbench/internal/buildinfo"
	"github.com/IEP/workbench/internal/cli/client"
)

func main() {
	root := &cobra.Command{
		Use:   "workbench-client",
		Short: "Talk to a workbench server: import data, query it with SQL, manage notebooks",
		Long: "workbench-client talks to a running workbench server over its API: point it there with --server\n" +
			"(WORKBENCH_URL) and, in multi-user mode, a token (WORKBENCH_TOKEN). To run a server, use workbench serve.",
		Version:      buildinfo.Version(),
		SilenceUsage: true,
	}
	client.Register(root)
	os.Exit(client.ExitCode(root.Execute()))
}
