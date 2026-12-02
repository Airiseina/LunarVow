package scheduler

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"lunarvow/internal/store"
)

func RunBriefing(ctx context.Context, s *store.QQStore, log *slog.Logger) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-timer.C:
			result, err := s.RunBriefing(ctx, now, false)
			if err != nil && ctx.Err() == nil {
				log.Warn("热点简报执行失败", "reason", err.Error())
			} else if result != "" && !strings.HasPrefix(result, "未触发") {
				log.Debug("热点简报调度检查", "result", result)
			}
			timer.Reset(30 * time.Second)
		}
	}
}
