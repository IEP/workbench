package cube

import "go.uber.org/fx"

// Module provides the cube service; at shutdown, running pre-aggregation builds are cancelled and
// waited for.
var Module = fx.Module("cube",
	fx.Provide(NewService),
	fx.Invoke(func(lc fx.Lifecycle, s *Service) { lc.Append(fx.StopHook(s.Stop)) }),
)
