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
