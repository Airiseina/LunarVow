package scheduler

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

// RunAdminTriggers uses the same persisted queue for QQ commands and the panel.
func RunAdminTriggers(ctx context.Context, s *store.QQStore, p qq.Policy, friends func(context.Context) ([]string, error), log *slog.Logger) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		db, stop := context.WithTimeout(ctx, 2*time.Second)
		t, err := s.ClaimAdminTrigger(db)
		stop()
		if err != nil || t == nil {
			continue
		}
		work, cancel := context.WithTimeout(ctx, 4*time.Minute)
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
		cancel()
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
			log.WarnContext(ctx, "管理员触发任务失败", "kind", t.Kind, "reason", err.Error())
		}
		log.InfoContext(ctx, "管理员触发任务完成", "kind", t.Kind, "id", t.ID, "progress", progress, "failed", err != nil)
		db, stop = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		finishErr := s.FinishAdminTrigger(db, t, result, err != nil)
		stop()
		if finishErr != nil {
			log.Warn("触发任务结果保存失败", "id", t.ID)
		}
	}
}
