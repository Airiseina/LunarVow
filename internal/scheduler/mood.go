package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"lunarvow/internal/model"
	"lunarvow/internal/store"
)

func RefreshDailyMood(ctx context.Context, s *store.RSI, g *model.Gateway, now time.Time, force bool) (store.MoodState, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	in, ok, err := s.ClaimDailyAIMood(ctx, now, force)
	if !ok || err != nil {
		return store.MoodState{}, false, err
	}
	p, err := g.ActivePersona(ctx)
	var mood store.MoodState
	if err == nil {
		var d model.DailyMoodDecision
		d, err = g.GenerateDailyMood(ctx, p, store.FormatMoodLine(in.Mood, now, ""), in.Today, in.Titles)
		if err == nil {
			mood, err = s.SaveDailyAIMood(ctx, in, d)
		}
	}
	if err != nil {
		db, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		return mood, false, errors.Join(err, s.ReleaseDailyAIMoodLease(db, in))
	}
	return mood, true, nil
}

func RunDailyMood(ctx context.Context, s *store.RSI, g *model.Gateway, log *slog.Logger) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		now := time.Now().In(time.FixedZone("Asia/Shanghai", 8*3600))
		if now.Hour() >= 7 && now.Hour() < 23 {
			if _, _, err := RefreshDailyMood(ctx, s, g, now, false); err != nil && ctx.Err() == nil {
				log.Warn("每日情绪调节延后", "reason", model.Code(err))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
