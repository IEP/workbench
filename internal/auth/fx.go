package auth

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"time"

	"go.uber.org/fx"

	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/workspace"
)

// Module provides identity, accounts, sessions, tokens and the secret box. At start it makes sure
// someone can use the server: the local user in single-user mode, the bootstrap administrator in
// multi-user mode.
var Module = fx.Module("auth",
	fx.Provide(NewLocalUser, NewSessions, NewTokens, NewLoginThrottle, NewSecretBox, NewAccounts, NewIdentity),
	fx.Invoke(bootstrap, housekeeping),
)

func bootstrap(lc fx.Lifecycle, cfg *config.Config, local *LocalUser, accounts *Accounts, workspaces *workspace.Service, log *slog.Logger) {
	lc.Append(fx.StartHook(func(ctx context.Context) error {
		if cfg.Mode == config.ModeMulti {
			// Computed now, so the first sign-in with an unknown username costs no more than any other.
			dummyHash()
			admin, created, err := accounts.BootstrapAdmin(ctx)
			if err != nil || !created {
				return err
			}
			if _, err := workspaces.CreateFor(ctx, admin.ID, "Default"); err != nil {
				return err
			}
			log.Info("multi-user mode: created the administrator; remove the bootstrap settings now", "username", admin.Username)
			return nil
		}
		if !cfg.Single.AllowRemote && !loopback(cfg.Addr) {
			return fmt.Errorf("single-user mode has no authentication but addr=%s is not a loopback address; "+
				"bind to 127.0.0.1 or set single.allow_remote = true", cfg.Addr)
		}
		u, err := workspaces.EnsureLocalUser(ctx, LocalUsername)
		if err != nil {
			return fmt.Errorf("prepare the local user: %w", err)
		}
		local.Set(u)
		log.Info("single-user mode: no login", "user_id", u.ID)
		return nil
	}))
}

// loopback says whether a listen address only accepts local connections.
func loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// housekeeping purges expired sessions hourly and forgets idle sign-in throttling every 5 minutes.
func housekeeping(lc fx.Lifecycle, sessions *Sessions, throttle *LoginThrottle, log *slog.Logger) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	lc.Append(fx.Hook{
		OnStart: func(context.Context) error {
			go func() {
				defer close(done)
				expire := time.NewTicker(5 * time.Minute)
				purge := time.NewTicker(time.Hour)
				defer expire.Stop()
				defer purge.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case now := <-expire.C:
						throttle.Expire(now)
					case <-purge.C:
						if err := sessions.PurgeExpired(ctx); err != nil {
							log.Warn("purge expired sessions", "err", err)
						}
					}
				}
			}()
			return nil
		},
		OnStop: func(context.Context) error {
			cancel()
			<-done
			return nil
		},
	})
}
