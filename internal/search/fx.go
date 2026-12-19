package search

import "go.uber.org/fx"

// Module provides workspace search.
var Module = fx.Module("search", fx.Provide(NewService))
