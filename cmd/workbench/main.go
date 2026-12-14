// Command workbench runs the workbench server (workbench serve) and talks to one (every other command).
package main

import (
	"os"

	"github.com/IEP/workbench/internal/cli"
	"github.com/IEP/workbench/internal/cli/client"
)

func main() {
	os.Exit(client.ExitCode(cli.Root().Execute()))
}
