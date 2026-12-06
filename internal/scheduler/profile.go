package scheduler

import (
	"context"
	"log/slog"
	"lunarvow/internal/worker/profile"
	"time"
)

// Runtime starts one loop per module. A slow/broken space API never queues up
// profile work, the chat sender, or another scheduler's tasks.
func RunProfile(ctx context.Context, w profile.Worker, module string, log *slog.Logger, wake ...<-chan struct{}) {
	repeatWake(ctx, 10*time.Minute, firstWake(wake), func(manual bool) {
		if err := w.Tick(ctx, module); err != nil && ctx.Err() == nil {
			log.Warn("形象与空间本轮结束", "module", module, "code", "profile_tick_failed")
		}
	})
}
