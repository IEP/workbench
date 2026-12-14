package ingest

import (
	"context"
	"log/slog"

	"go.uber.org/fx"

	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/ingest/remote"
	"github.com/IEP/workbench/internal/netaddr"
	"github.com/IEP/workbench/internal/refresh"
)

// Module provides imports (files, pasted text, remote sources), connections and staging, and removes
// expired drafts in the background.
var Module = fx.Module("ingest",
	fx.Provide(
		NewStaging,
		func(engine *duck.Engine, box *auth.SecretBox, cfg *config.Config) *remote.Importer {
			return remote.NewImporter(engine, box, cfg, AddressRule(cfg))
		},
		remote.NewConnections,
		NewService,
		func(s *Service) refresh.SourceRefresher { return s },
	),
	fx.Invoke(expireDrafts),
)

// expireDrafts runs the draft expiry loop from start to stop; stopping waits for a sweep in progress
// to end (it is cancelled) unless the stop deadline passes first.
func expireDrafts(lc fx.Lifecycle, s *Service, log *slog.Logger) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	lc.Append(fx.Hook{
		OnStart: func(context.Context) error {
			go func() {
				defer close(done)
				s.expireLoop(ctx, log)
			}()
			return nil
		},
		OnStop: func(stop context.Context) error {
			cancel()
			select {
			case <-done:
				return nil
			case <-stop.Done():
				return stop.Err()
			}
		},
	})
}

// AddressRule is the rule for addresses the server reaches on a user's behalf (URL downloads, S3
// endpoints, database hosts): public addresses only, unless imports.allow_private_hosts allows
// private ones (the default in single-user mode).
func AddressRule(cfg *config.Config) remote.AddressRule {
	if cfg.AllowPrivateImportHosts() {
		return nil
	}
	return netaddr.IsPublic
}
