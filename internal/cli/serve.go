package cli

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/spf13/cobra"
	"go.uber.org/fx"
	"go.uber.org/fx/fxevent"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/assistant"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/checks"
	"github.com/IEP/workbench/internal/cli/client"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/cube"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/ingest"
	"github.com/IEP/workbench/internal/live"
	"github.com/IEP/workbench/internal/notebook"
	"github.com/IEP/workbench/internal/query"
	"github.com/IEP/workbench/internal/reference"
	"github.com/IEP/workbench/internal/refresh"
	"github.com/IEP/workbench/internal/registry"
	"github.com/IEP/workbench/internal/search"
	"github.com/IEP/workbench/internal/server"
	"github.com/IEP/workbench/internal/server/rpc"
	"github.com/IEP/workbench/internal/store"
	"github.com/IEP/workbench/internal/workspace"
)

func serveCmd() *cobra.Command {
	var configFile string
	var useHome, verbose bool
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the workbench server",
		Long: "Runs the server. Settings come from a TOML file (--config or WORKBENCH_CONFIG), then WORKBENCH_* " +
			"environment variables; see workbench.example.toml. Data (metadata database, secret key, staged uploads) " +
			"goes in ./.workbench under the current directory unless data_dir says otherwise, or ~/.workbench with --home.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			level := slog.LevelInfo
			if verbose {
				level = slog.LevelDebug
			}
			log := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: level}))
			app := fx.New(
				fx.Supply(log),
				fx.WithLogger(func() fxevent.Logger { return &fxevent.SlogLogger{Logger: log.With("component", "fx")} }),
				fxQuiet(verbose),
				Modules(configFile, useHome),
			)
			return run(cmd.Context(), app)
		},
	}
	cmd.Flags().StringVar(&configFile, "config", "", "TOML settings file (default: $WORKBENCH_CONFIG)")
	cmd.Flags().BoolVar(&useHome, "home", false, "keep data in ~/.workbench instead of ./.workbench (overrides data_dir)")
	cmd.Flags().BoolVar(&verbose, "verbose", false, "log debug detail")
	return cmd
}

// run starts app, waits for a signal (SIGINT, SIGTERM) or a shutdown request, and stops it. Unlike
// fx.App.Run, which exits the process itself, it returns every failure, so main stays the one place
// that exits. A shutdown requested with a non-zero exit code is a failure with that code.
func run(ctx context.Context, app *fx.App) error {
	if err := app.Err(); err != nil {
		return err
	}
	startCtx, cancel := context.WithTimeout(ctx, app.StartTimeout())
	defer cancel()
	if err := app.Start(startCtx); err != nil {
		return fmt.Errorf("start the server: %w", err)
	}
	sig := <-app.Wait()
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), app.StopTimeout())
	defer cancel()
	if err := app.Stop(stopCtx); err != nil {
		return fmt.Errorf("stop the server: %w", err)
	}
	if sig.ExitCode != 0 {
		return &client.Error{Message: fmt.Sprintf("the server stopped unexpectedly (exit code %d)", sig.ExitCode), Code: sig.ExitCode}
	}
	return nil
}

// Modules is the server: every package's fx module.
func Modules(configFile string, useHome bool) fx.Option {
	return fx.Options(
		config.Module(configFile, useHome),
		store.Module,
		duck.Module,
		live.Module,
		workspace.Module,
		auth.Module,
		query.Module,
		notebook.Module,
		analysis.Module,
		search.Module,
		reference.Module,
		registry.Module,
		refresh.Module,
		checks.Module,
		cube.Module,
		ingest.Module,
		assistant.Module,
		rpc.Module,
		server.Module,
	)
}

// fxQuiet keeps fx's own start-up log out of the way unless --verbose.
func fxQuiet(verbose bool) fx.Option {
	if verbose {
		return fx.Options()
	}
	return fx.NopLogger
}
