package scheduler

import (
	"context"
	"log/slog"
	"time"

	"lunarvow/internal/store"
)

func RunStickerPatrol(ctx context.Context, s *store.QQStore, log *slog.Logger) {
	retryAfter := time.Time{}
	for ctx.Err() == nil {
		cleanup, stop := context.WithTimeout(ctx, 45*time.Second)
		if err := (store.Library{Pool: s.Pool, Account: s.Account, Blobs: s.Blobs}).CleanupStickerGarbage(cleanup); err != nil && ctx.Err() == nil {
			log.Warn("表情存储清理延后", "reason", err.Error())
		}
		stop()
		if !time.Now().Before(retryAfter) {
			work, cancel := context.WithTimeout(ctx, 90*time.Second)
			_, err := s.RunStickerPatrol(work, time.Now(), false)
			cancel()
			if err != nil && ctx.Err() == nil {
				log.Warn("表情定期巡视延后", "reason", err.Error())
				// Failed/invalid summaries never trigger minute-by-minute paid retries.
				retryAfter = time.Now().Add(time.Hour)
			}
		}
		timer := time.NewTimer(time.Minute)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
