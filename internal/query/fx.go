package query

import "go.uber.org/fx"

// Module provides the query service.
var Module = fx.Module("query", fx.Provide(NewService))
