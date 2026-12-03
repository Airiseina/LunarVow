package scheduler

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

// Each kind has one bounded consumer. A slow briefing/summary cannot occupy the
// worker for a DM or group trigger. The five-minute DB lease exceeds work+finish.
func RunAdminTriggers(ctx context.Context, s *store.QQStore, p qq.Policy, friends func(context.Context) ([]string, error), log *slog.Logger) {
	var workers sync.WaitGroup
	for _, kind := range []string{"briefing", "sticker_patrol", "memory", "rsi", "group", "dm"} {
		workers.Add(1)
		go func() {
			defer workers.Done()
			consumeAdminTriggerKind(ctx, kind, time.Second, 4*time.Minute,
				func(c context.Context, k string) (*store.AdminTrigger, error) { return s.ClaimAdminTrigger(c, k) },
				func(c context.Context, t *store.AdminTrigger) (string, bool, error) {
					return executeAdminTrigger(c, s, t, p, friends)
				},
				s.FinishAdminTrigger, log)
		}()
	}
	workers.Wait()
}

type triggerClaim func(context.Context, string) (*store.AdminTrigger, error)
type triggerWork func(context.Context, *store.AdminTrigger) (string, bool, error)
type triggerFinish func(context.Context, *store.AdminTrigger, string, bool) error

func consumeAdminTriggerKind(ctx context.Context, kind string, interval, timeout time.Duration, claim triggerClaim, execute triggerWork, finish triggerFinish, log *slog.Logger) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		db, stop := context.WithTimeout(ctx, 2*time.Second)
		t, err := claim(db, kind)
		stop()
		if err != nil || t == nil {
			continue
		}
		work, cancel := context.WithTimeout(ctx, timeout)
		result, progress, err := execute(work, t)
		if err == nil {
			err = work.Err()
			if err != nil {
				result = "任务已超时或停止，请查看链路日志。"
				progress = false
			}
		}
		cancel()
		if err != nil {
			if result == "" {
				result = "本轮未完成，请查看链路日志。"
			}
			log.WarnContext(ctx, "管理员触发任务失败", "kind", kind, "id", t.ID, "reason", err.Error())
		}
		log.InfoContext(ctx, "管理员触发任务完成", "kind", kind, "id", t.ID, "progress", progress, "failed", err != nil)
		db, stop = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		finishErr := finish(db, t, result, err != nil)
		stop()
		if finishErr != nil {
			log.WarnContext(ctx, "触发任务结果保存失败", "kind", kind, "id", t.ID)
		}
	}
}

func executeAdminTrigger(work context.Context, s *store.QQStore, t *store.AdminTrigger, p qq.Policy, friends func(context.Context) ([]string, error)) (string, bool, error) {
	var err error
	now := time.Now()
	progress := false
	dmResult := ""
	switch t.Kind {
	case "briefing":
		dmResult, err = s.RunBriefing(work, now, true)
		progress = err == nil
	case "sticker_patrol":
		dmResult, err = s.RunStickerPatrol(work, now, true)
		progress = err == nil
	case "memory":
		progress, err = s.RunMemoryBatch(work, now, true)
	case "rsi":
		if s.RSI != nil {
			progress, err = s.RSI.RunBatch(work, s.SourceID, now, true)
		}
	case "group":
		err = s.ScheduleParticipation(work, p, true)
		progress = err == nil
	case "dm":
		var ids []string
		if friends != nil {
			ids, err = friends(work)
		}
		if err == nil {
			if t.Target != "" {
				if slices.Contains(ids, t.Target) {
					ids = []string{t.Target}
				} else {
					ids = nil
				}
			}
			var actor, reason string
			actor, reason, err = s.SchedulePrivateChat(work, p, ids, now, true)
			progress = actor != "" && err == nil
			if progress {
				dmResult = "已向好友 " + actor + " 发起主动私聊评估，请查看聊天窗口与链路日志。"
			} else {
				dmResult = "未触发：" + reason
			}
		}
	}
	result := "本轮完成，暂无符合条件的新数据。"
	if progress {
		result = "本轮处理完成，可在对应页面查看结果。"
	}
	if dmResult != "" {
		result = dmResult
	}
	if err != nil {
		if t.Kind == "briefing" {
			result = "热点简报：" + err.Error()
		} else {
			result = "本轮未完成，请查看链路日志。"
		}
	}
	return result, progress, err
}
