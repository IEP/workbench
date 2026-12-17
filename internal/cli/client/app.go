package client

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/IEP/workbench/gen/workbench/v1/workbenchv1connect"
)

// app holds the persistent flag values and the clients built from them.
type app struct {
	serverFlag    string
	tokenFlag     string
	workspaceFlag string
	json          bool
	flags         *pflag.FlagSet

	// stderr is the running command's error output, where the server version check warns.
	stderr io.Writer
	svc    *services
}

// services are the server's RPC clients.
type services struct {
	http       *http.Client
	baseURL    string
	headers    http.Header
	workspaces workbenchv1connect.WorkspaceServiceClient
	catalog    workbenchv1connect.CatalogServiceClient
	query      workbenchv1connect.QueryServiceClient
	notebooks  workbenchv1connect.NotebookServiceClient
	imports    workbenchv1connect.ImportServiceClient
	conns      workbenchv1connect.ConnectionServiceClient
	analyses   workbenchv1connect.AnalysisServiceClient
	cubes      workbenchv1connect.CubeServiceClient
	entities   workbenchv1connect.EntityServiceClient
	checks     workbenchv1connect.CheckServiceClient
}

// setting is the flag's value when given, else the environment variable, else the flag default.
func (a *app) setting(flag, env, value string) string {
	if a.flags.Changed(flag) {
		return value
	}
	if v, ok := os.LookupEnv(env); ok && v != "" {
		return v
	}
	return value
}

func (a *app) server() string {
	return strings.TrimRight(a.setting("server", envServer, a.serverFlag), "/")
}

func (a *app) token() string { return a.setting("token", envToken, a.tokenFlag) }

func (a *app) workspaceRef() string { return a.setting("workspace", envWorkspace, a.workspaceFlag) }

// clients builds the RPC clients on first use.
func (a *app) clients() *services {
	if a.svc == nil {
		a.svc = newServices(a.server(), a.token(), a.stderr)
	}
	return a.svc
}

func newServices(baseURL, token string, stderr io.Writer) *services {
	h := requestHeaders(token)
	hc := &http.Client{Transport: &versionCheck{next: http.DefaultTransport, out: stderr}}
	opt := connectOptions(h)
	return &services{
		http:       hc,
		baseURL:    baseURL,
		headers:    h,
		workspaces: workbenchv1connect.NewWorkspaceServiceClient(hc, baseURL, opt...),
		catalog:    workbenchv1connect.NewCatalogServiceClient(hc, baseURL, opt...),
		query:      workbenchv1connect.NewQueryServiceClient(hc, baseURL, opt...),
		notebooks:  workbenchv1connect.NewNotebookServiceClient(hc, baseURL, opt...),
		imports:    workbenchv1connect.NewImportServiceClient(hc, baseURL, opt...),
		conns:      workbenchv1connect.NewConnectionServiceClient(hc, baseURL, opt...),
		analyses:   workbenchv1connect.NewAnalysisServiceClient(hc, baseURL, opt...),
		cubes:      workbenchv1connect.NewCubeServiceClient(hc, baseURL, opt...),
		entities:   workbenchv1connect.NewEntityServiceClient(hc, baseURL, opt...),
		checks:     workbenchv1connect.NewCheckServiceClient(hc, baseURL, opt...),
	}
}

// run wraps a command body: usage is not printed for errors past argument parsing, Ctrl-C cancels
// the context (which stops streams and the server queries behind them), and RPC errors become
// readable messages.
func (a *app) run(fn func(ctx context.Context, cmd *cobra.Command, args []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true
		a.stderr = cmd.ErrOrStderr()
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
		defer stop()
		if err := fn(ctx, cmd, args); err != nil {
			return describeError(err, a.server())
		}
		return nil
	}
}

// group is a parent command that only holds subcommands.
func group(use, short string, aliases []string, children ...*cobra.Command) *cobra.Command {
	c := &cobra.Command{Use: use, Short: short, Aliases: aliases}
	c.AddCommand(children...)
	return c
}
