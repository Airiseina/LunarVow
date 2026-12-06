package scheduler

import (
	"context"
	"log/slog"
	"lunarvow/internal/store"
	"lunarvow/internal/task"
	"lunarvow/internal/worker/surf"
	"time"
)

type SurfSignals struct {
	Manual   <-chan struct{}
	LifeFeed func()
}

func RunSurf(ctx context.Context, s *store.QQStore, w surf.Worker, log *slog.Logger, signals ...SurfSignals) {
	var signal SurfSignals
	if len(signals) > 0 {
		signal = signals[0]
	}
	repeatWake(ctx, 30*time.Second, signal.Manual, func(manual bool) {
		if w.Lookup == nil {
			if manual {
				log.Warn("自主上网未执行", "code", "surf_unavailable", "reason", "search_unconfigured")
			}
			return
		}
		now := time.Now()
		db, stop := context.WithTimeout(ctx, 3*time.Second)
		var slot int
		var ok bool
		var err error
		if manual {
			slot, err = s.ClaimManualSurf(db, now)
			ok = err == nil
		} else {
			slot, ok, err = s.ClaimSurf(db, now)
		}
		stop()
		if err != nil {
			log.Warn("自主上网领取延后", "code", "surf_failed", "stage", "claim", "reason", failureReason(err))
			return
		}
		if !ok {
			return
		}
		items := 2
		cfgCtx, cfgStop := context.WithTimeout(ctx, 2*time.Second)
		if cfg, cfgErr := s.ScheduleConfig(cfgCtx); cfgErr == nil && cfg.SurfItemsPerRun > 0 {
			items = cfg.SurfItemsPerRun
		}
		cfgStop()
		log.Info("自主上网开始", "manual", manual, "slot", slot, "items", items)
		work, cancel := context.WithTimeout(ctx, time.Duration(50+max(0, items-2)*5)*time.Second)
		tags, err := s.SurfTags(work)
		stage := "material"
		var hits []task.Hit
		if err == nil {
			stage = "explore"
			hits, err = w.Run(work, true, tags, items)
		}
		cancel()
		save, finish := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		saveErr := s.FinishSurf(save, now, slot, hits, err != nil)
		finish()
		if saveErr != nil {
			log.Warn("自主上网保存延后", "code", "surf_failed", "stage", "save", "reason", failureReason(saveErr))
			return
		}
		if err != nil && ctx.Err() == nil {
			log.Warn("自主上网本轮结束", "code", "surf_failed", "stage", stage, "reason", failureReason(err))
			return
		}
		log.Info("自主上网完成", "manual", manual, "hits", len(hits))
		if len(hits) > 0 && signal.LifeFeed != nil {
			signal.LifeFeed()
		}
	})
}
