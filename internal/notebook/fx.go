package notebook

import (
	"go.uber.org/fx"

	"github.com/IEP/workbench/internal/analysis"
)

// Module provides the notebook service, and has analyses made from a cell refuse SQL that reads
// other cells.
var Module = fx.Module("notebook",
	fx.Provide(NewService, NewChains),
	fx.Invoke(func(a *analysis.Service, c *Chains) { a.UseCells(c) }),
)
