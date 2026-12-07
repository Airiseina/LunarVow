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
		if module == "profile" {
			if cleaner, ok := w.Repo.(interface {
				CleanupProfileAssets(context.Context, bool) (int64, error)
			}); ok {
				clean, stop := context.WithTimeout(ctx, 5*time.Second)
				_, err := cleaner.CleanupProfileAssets(clean, false)
				stop()
				if err != nil {
					log.Warn("头像候选清理延后", "code", "avatar_cleanup_failed")
				}
			}
		}
		if err := w.Tick(ctx, module); err != nil && ctx.Err() == nil {
			log.Warn("形象与空间本轮结束", "module", module, "code", "profile_tick_failed")
		}
	})
}
