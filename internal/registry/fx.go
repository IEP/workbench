package registry

import "go.uber.org/fx"

// Module provides the entity registry.
var Module = fx.Module("registry", fx.Provide(NewService))
