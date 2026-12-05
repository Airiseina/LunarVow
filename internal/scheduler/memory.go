package scheduler

import (
	"context"
	"log/slog"
	"time"

	"lunarvow/internal/memory"
)

type NightMemory interface {
	RunMemoryBatch(context.Context, time.Time, ...bool) (bool, error)
}

func RunMemory(ctx context.Context, ledger NightMemory, log *slog.Logger) {
	for ctx.Err() == nil {
		now := time.Now()
		end, inWindow := memory.NightWindow(now)
		next := time.Minute
		if inWindow {
			work, stop := context.WithDeadline(ctx, end)
			progress, err := ledger.RunMemoryBatch(work, now)
			stop()
			if err != nil && ctx.Err() == nil {
				log.Warn("夜间记忆整理延后", "code", "memory_batch_incomplete", "reason", err.Error())
			}
			if err == nil && progress {
				next = 250 * time.Millisecond
			}
		} else {
			start := end.Add(-2 * time.Hour)
			if !now.Before(start) {
				start = start.AddDate(0, 0, 1)
			}
			next = start.Sub(now)
		}
		timer := time.NewTimer(next)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// Daytime products have their own bounded worker and never enter the chat router.
func RunMemoryDay(ctx context.Context, ledger interface {
	RunDayMemory(context.Context, time.Time) (bool, error)
	RunEpisodeBatch(context.Context) (bool, error)
}, log *slog.Logger) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for ctx.Err() == nil {
		work, stop := context.WithTimeout(ctx, 3*time.Minute)
		_, err := ledger.RunDayMemory(work, time.Now())
		if err == nil {
			_, err = ledger.RunEpisodeBatch(work)
		}
		stop()
		if err != nil && ctx.Err() == nil {
			log.Warn("日间记忆刷新延后", "code", "memory_day_incomplete")
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
