package notebook

import "go.uber.org/fx"

// Module provides the notebook service.
var Module = fx.Module("notebook", fx.Provide(NewService, NewChains))
