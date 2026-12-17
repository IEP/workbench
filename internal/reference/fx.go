package reference

import "go.uber.org/fx"

// Module provides reference table editing.
var Module = fx.Module("reference", fx.Provide(NewService))
