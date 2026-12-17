package checks

import (
	"log/slog"
	"net"

	"go.uber.org/fx"

	"github.com/IEP/workbench/internal/analysis"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/ingest"
	"github.com/IEP/workbench/internal/refresh"
	"github.com/IEP/workbench/internal/registry"
)

// Module provides the checks, runs them after each refresh and registry rebuild (and holds back what
// reads a failing table), drops and renames them with their tables, and stops webhook deliveries at
// shutdown.
var Module = fx.Module("checks",
	fx.Provide(newService),
	fx.Invoke(func(s *Service, r *refresh.Refresher, reg *registry.Service, catalog *analysis.Catalog, repo domain.CheckRepo) {
		r.UseChecks(s)
		reg.UseChecks(s)
		catalog.Track(repo)
	}),
)

func newService(lc fx.Lifecycle, repo domain.CheckRepo, analyses domain.AnalysisRepo, sources domain.DataSourceRepo,
	catalog *analysis.Catalog, engine *duck.Engine, box *auth.SecretBox, cfg *config.Config, log *slog.Logger,
) *Service {
	var rule func(net.IP) bool
	if r := ingest.AddressRule(cfg); r != nil {
		rule = r
	}
	s := NewService(repo, analyses, sources, catalog, engine, box, cfg, rule, log)
	lc.Append(fx.StopHook(s.Close))
	return s
}
