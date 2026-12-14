package refresh

import (
	"context"
	"time"

	"go.uber.org/fx"
)

// Module provides the refresher and runs its schedule sweep. SourceRefresher comes from the imports.
var Module = fx.Module("refresh",
	fx.Provide(NewRefresher),
	fx.Invoke(schedule),
)

const (
	sweepEvery = time.Minute
	firstSweep = 30 * time.Second
)

// schedule sweeps for due refreshes every minute, starting shortly after start-up. At shutdown running
// refreshes are cancelled (a half-built table is dropped, never swapped in) and waited for.
func schedule(lc fx.Lifecycle, r *Refresher) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	lc.Append(fx.Hook{
		OnStart: func(context.Context) error {
			go func() {
				defer close(done)
				timer := time.NewTimer(firstSweep)
				defer timer.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case now := <-timer.C:
						r.sweep(ctx, now.UTC(), false)
						timer.Reset(sweepEvery)
					}
				}
			}()
			return nil
		},
		OnStop: func(stopCtx context.Context) error {
			cancel()
			select {
			case <-done:
			case <-stopCtx.Done():
				return stopCtx.Err()
			}
			return r.Wait(stopCtx)
		},
	})
}
