package workspace

import "go.uber.org/fx"

// Module provides workspace management and table locks.
var Module = fx.Module("workspace",
	fx.Provide(NewService, NewTableLocks),
)
