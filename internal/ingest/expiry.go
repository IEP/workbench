package ingest

import (
	"context"
	"log/slog"
	"time"

	"github.com/IEP/workbench/internal/domain/entities"
)

// ExpireDrafts deletes the drafts past their expiry, then their staged files, and says how many.
func (s *Service) ExpireDrafts(ctx context.Context) (int, error) {
	var expired []entities.ImportDraft
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		var err error
		if expired, err = s.drafts.Expired(ctx, entities.Now()); err != nil {
			return err
		}
		for _, d := range expired {
			if err := s.drafts.Delete(ctx, d.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, d := range expired {
		s.forgetFile(d)
	}
	return len(expired), nil
}

const (
	expiryDelay = time.Minute
	expiryEvery = 10 * time.Minute
)

// expireLoop removes abandoned drafts and their staged files, first a minute after start, then every
// ten minutes, until ctx is cancelled.
func (s *Service) expireLoop(ctx context.Context, log *slog.Logger) {
	timer := time.NewTimer(expiryDelay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if n, err := s.ExpireDrafts(ctx); err != nil {
				log.Warn("remove expired import drafts", "err", err)
			} else if n > 0 {
				log.Info("removed expired import drafts", "count", n)
			}
			timer.Reset(expiryEvery)
		}
	}
}
