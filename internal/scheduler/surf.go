package scheduler

import (
	"context"
	"log/slog"
	"lunarvow/internal/store"
	"lunarvow/internal/worker/surf"
	"time"
)

func RunSurf(ctx context.Context, s *store.QQStore, w surf.Worker, log *slog.Logger) {
	repeat(ctx, 30*time.Second, func() {
		now := time.Now()
		db, stop := context.WithTimeout(ctx, 3*time.Second)
		slot, ok, err := s.ClaimSurf(db, now)
		stop()
		if err != nil || !ok {
			return
		}
		work, cancel := context.WithTimeout(ctx, 50*time.Second)
		tags, err := s.SurfTags(work)
		if err == nil {
			var hitsErr error
			hits, hitsErr := w.Run(work, true, tags)
			cancel()
			save, finish := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer finish()
			err = s.FinishSurf(save, now, slot, hits, hitsErr != nil)
			if err == nil {
				err = hitsErr
			}
		} else {
			cancel()
			save, finish := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			_ = s.FinishSurf(save, now, slot, nil, true)
			finish()
		}
		if err != nil && ctx.Err() == nil {
			log.Warn("自主上网本轮结束", "code", "surf_failed")
		}
	})
}
