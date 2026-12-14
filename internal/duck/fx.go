package duck

import (
	"log/slog"

	"go.uber.org/fx"

	"github.com/IEP/workbench/internal/config"
)

// Module provides the engine; on stop it closes every workspace database.
var Module = fx.Module("duck",
	fx.Provide(func(lc fx.Lifecycle, cfg *config.Config, log *slog.Logger) *Engine {
		e := New(cfg, log)
		lc.Append(fx.StopHook(e.Shutdown))
		return e
	}),
)
