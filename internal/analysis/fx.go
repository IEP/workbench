package analysis

import (
	"context"
	"log/slog"
	"sync"

	"go.uber.org/fx"

	"github.com/IEP/workbench/internal/duck"
)

// Module provides analyses, the catalog, column profiles and the macro library; macro notes are pruned
// after each write to a workspace's database.
var Module = fx.Module("analysis",
	fx.Provide(NewDependencies, NewCatalog, NewService, NewProfiler, NewMacroLibrary),
	fx.Invoke(pruneMacroNotes),
)

// pruneMacroNotes deletes a dropped macro's note once the write that dropped it is over. Each prune runs
// on its own goroutine (the engine's listeners must not block); at shutdown, new ones stop starting and
// running ones are cancelled and waited for.
func pruneMacroNotes(lc fx.Lifecycle, engine *duck.Engine, lib *MacroLibrary, log *slog.Logger) {
	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	var running sync.WaitGroup
	stopped := false
	engine.OnDataChange(func(ws int64) {
		mu.Lock()
		defer mu.Unlock()
		if stopped {
			return
		}
		running.Go(func() {
			if err := lib.PruneNotes(ctx, ws); err != nil && ctx.Err() == nil {
				log.Warn("prune macro notes", "workspace_id", ws, "error", err)
			}
		})
	})
	lc.Append(fx.StopHook(func() {
		mu.Lock()
		stopped = true
		mu.Unlock()
		cancel()
		running.Wait()
	}))
}
