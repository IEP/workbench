package cube

import (
	"go.uber.org/fx"

	"github.com/IEP/workbench/internal/registry"
)

// Module provides the cube service; at shutdown, running pre-aggregation builds are cancelled and
// waited for. Registry panels keep the entity registry's tables current through the registry service.
var Module = fx.Module("cube",
	fx.Provide(NewService, func(r *registry.Service) Registry { return r }),
	fx.Invoke(func(lc fx.Lifecycle, s *Service) { lc.Append(fx.StopHook(s.Stop)) }),
)
