package cli

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"go.uber.org/fx"

	"github.com/IEP/workbench/internal/cli/client"
)

// The server's dependency graph is complete: every constructor's inputs are provided.
func TestModulesResolve(t *testing.T) {
	if err := fx.ValidateApp(fx.Supply(slog.Default()), Modules("", false)); err != nil {
		t.Fatal(err)
	}
}

// run returns what fx.App.Run would exit the process for: a failed start, and a shutdown requested
// with a non-zero exit code (which becomes the command's exit code).
func TestRun(t *testing.T) {
	errBoom := errors.New("boom")
	shutdownOnStart := func(code int) fx.Option {
		return fx.Invoke(func(lc fx.Lifecycle, sd fx.Shutdowner) {
			lc.Append(fx.StartHook(func() error { return sd.Shutdown(fx.ExitCode(code)) }))
		})
	}
	cases := []struct {
		name     string
		app      fx.Option
		wantErr  error
		wantCode int
	}{
		{
			name: "start fails",
			app: fx.Invoke(func(lc fx.Lifecycle) {
				lc.Append(fx.StartHook(func() error { return errBoom }))
			}),
			wantErr:  errBoom,
			wantCode: client.ExitFailure,
		},
		{name: "clean shutdown", app: shutdownOnStart(0)},
		{name: "shutdown with a code", app: shutdownOnStart(3), wantCode: 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := run(context.Background(), fx.New(fx.NopLogger, c.app))
			if c.wantErr != nil && !errors.Is(err, c.wantErr) {
				t.Fatalf("err = %v, want %v", err, c.wantErr)
			}
			if got := client.ExitCode(err); got != c.wantCode {
				t.Fatalf("exit code %d (err %v), want %d", got, err, c.wantCode)
			}
		})
	}
}
