package scheduler

import (
	"context"
	"log/slog"
	"time"

	"lunarvow/internal/memory"
)

type NightMemory interface {
	RunMemoryBatch(context.Context, time.Time) (bool, error)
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
				log.Warn("night memory batch deferred", "code", "memory_batch_incomplete")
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
