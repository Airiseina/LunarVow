package scheduler

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"lunarvow/internal/memory"
	"lunarvow/internal/model"
)

type NightMemory interface {
	RunMemoryBatch(context.Context, time.Time, ...bool) (bool, error)
}

type decoupledNightLedger interface {
	RunMemoryOnlyBatch(context.Context, time.Time, ...bool) (bool, error)
	RunNightRSIBatch(context.Context, time.Time) (bool, error)
}

func runNightLoop(ctx context.Context, run func(context.Context, time.Time) (bool, error), warnMsg, warnCode string, log *slog.Logger) {
	for ctx.Err() == nil {
		now := time.Now()
		end, inWindow := memory.NightWindow(now)
		next := time.Minute
		if inWindow {
			work, stop := context.WithDeadline(ctx, end)
			progress, err := run(work, now)
			stop()
			if err != nil && ctx.Err() == nil {
				log.Warn(warnMsg, "code", warnCode, "reason", model.Code(err))
			}
			// A persisted per-scope retry is progress too. Keep draining ready
			// work without waiting a full minute behind the failed scope.
			if progress {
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

func RunMemory(ctx context.Context, ledger NightMemory, log *slog.Logger) {
	if decoupled, ok := ledger.(decoupledNightLedger); ok {
		// Run nightly memory compression and RSI in two genuinely independent loops
		// so a slow critic batch never delays the next memory slice.
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			runNightLoop(ctx, func(c context.Context, now time.Time) (bool, error) {
				return decoupled.RunMemoryOnlyBatch(c, now)
			}, "夜间记忆整理延后", "memory_batch_incomplete", log)
		}()
		go func() {
			defer wg.Done()
			runNightLoop(ctx, decoupled.RunNightRSIBatch, "夜间回复评判延后", "rsi_batch_incomplete", log)
		}()
		wg.Wait()
		return
	}
	runNightLoop(ctx, func(c context.Context, now time.Time) (bool, error) {
		return ledger.RunMemoryBatch(c, now)
	}, "夜间记忆整理延后", "memory_batch_incomplete", log)
}

// Daytime products have their own bounded worker and never enter the chat router.
func RunMemoryDay(ctx context.Context, ledger interface {
	RunDayMemory(context.Context, time.Time) (bool, error)
	RunEpisodeBatch(context.Context) (bool, error)
}, log *slog.Logger) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for ctx.Err() == nil {
		work, stop := context.WithTimeout(ctx, 5*time.Minute)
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
