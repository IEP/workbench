package analysis

import "go.uber.org/fx"

// Module provides analyses, the catalog and column profiles.
var Module = fx.Module("analysis", fx.Provide(NewDependencies, NewCatalog, NewService, NewProfiler, NewMacroLibrary))
