package scheduler

import (
	"context"
	"log/slog"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/store"
	"sync"
	"time"
)

type ScheduledPlugins interface {
	ClaimDuePluginSchedules(context.Context, time.Time) ([]store.DuePluginSchedule, error)
	PullAndForward(context.Context, string, string, ...pluginhost.PullForwardOptions) (store.ExternalRun, error)
}

func RunPluginSchedules(ctx context.Context, s ScheduledPlugins, log *slog.Logger) {
	var jobs sync.WaitGroup
	defer jobs.Wait()
	repeat(ctx, 30*time.Second, func() {
		db, stop := context.WithTimeout(ctx, 3*time.Second)
		due, e := s.ClaimDuePluginSchedules(db, time.Now())
		stop()
		if e != nil {
			if ctx.Err() == nil {
				log.Warn("插件定时领取延后", "code", "plugin_schedule_claim_failed")
			}
			return
		}
		if len(due) == 0 {
			return
		}
		// The polling loop stays available while each claimed batch runs outside DB transactions.
		jobs.Add(1)
		go func() {
			defer jobs.Done()
			for _, item := range due {
				if ctx.Err() != nil {
					return
				}
				work, cancel := context.WithTimeout(ctx, 180*time.Second)
				run, e := s.PullAndForward(work, item.PluginID, "scheduled", item.Options)
				cancel()
				if e != nil || run.State != "completed" {
					log.Warn("插件定时转发失败，详情见推送历史", "plugin_id", item.PluginID, "slot", item.Slot, "run_id", run.ID, "code", "plugin_schedule_failed")
				}
			}
		}()
	})
}
