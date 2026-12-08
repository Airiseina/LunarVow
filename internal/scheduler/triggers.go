package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

// Each kind has one bounded consumer. A slow summary cannot occupy the
// worker for a DM or group trigger. The five-minute DB lease exceeds work+finish.
func RunAdminTriggers(ctx context.Context, s *store.QQStore, p qq.Policy, friends func(context.Context) ([]string, error), log *slog.Logger) {
	var workers sync.WaitGroup
	for _, kind := range []string{"sticker_patrol", "memory", "rsi", "group", "dm", "group_open"} {
		workers.Add(1)
		timeout := 4 * time.Minute
		if kind == "memory" || kind == "rsi" {
			timeout = 6 * time.Minute
		}
		go func(k string, budget time.Duration) {
			defer workers.Done()
			consumeAdminTriggerKind(ctx, k, time.Second, budget,
				func(c context.Context, k string) (*store.AdminTrigger, error) { return s.ClaimAdminTrigger(c, k) },
				func(c context.Context, t *store.AdminTrigger) (string, bool, error) {
					return executeAdminTrigger(c, s, t, p, friends)
				},
				s.FinishAdminTrigger, log)
		}(kind, timeout)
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
	case "sticker_patrol":
		dmResult, err = s.RunStickerPatrol(work, now, true)
		progress = err == nil
	case "memory":
		dmResult, progress, err = runManualMemory(work, s, now)
	case "rsi":
		if s.RSI != nil {
			batches := 0
			for batches < 3 && work.Err() == nil {
				var next bool
				next, err = s.RSI.RunBatch(work, s.SourceID, now, true)
				if err != nil || !next {
					break
				}
				batches++
			}
			progress = batches > 0
			dmResult = fmt.Sprintf("本轮 RSI 已推进 %d 批（每批最多3条）。", batches)
		}
	case "group":
		err = s.ScheduleParticipation(work, p, true)
		progress = err == nil
	case "group_open":
		var group, reason string
		group, reason, err = s.ScheduleGroupOpen(work, p, now, true, t.Target)
		progress = group != "" && err == nil
		dmResult = reason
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
		if t.Kind != "memory" {
			result = "本轮未完成，请查看链路日志。"
		}
	}
	return result, progress, err
}

func runManualMemory(work context.Context, s NightMemory, now time.Time) (string, bool, error) {
	completed := 0
	err := work.Err()
	for round := 0; round < 24 && err == nil; round++ {
		var progress bool
		if decoupled, ok := s.(decoupledNightLedger); ok {
			progress, err = decoupled.RunMemoryOnlyBatch(work, now, true)
		} else {
			progress, err = s.RunMemoryBatch(work, now, true)
		}
		if progress {
			completed++
		}
		if err == nil {
			err = work.Err()
		}
		if err != nil || !progress {
			break
		}
	}
	if err != nil {
		return fmt.Sprintf("本轮记忆整理已推进 %d 个阶段切片，后续处理失败或超时，请查看链路日志。", completed), completed > 0, err
	}
	if completed == 0 {
		return "当前暂无待整理的记忆切片。", false, nil
	}
	if completed == 24 {
		return "本轮记忆整理已推进 24 个阶段切片，已达到单次上限；如有剩余可再次触发。", true, nil
	}
	return fmt.Sprintf("本轮记忆整理完成，共推进 %d 个阶段切片（含 L1 摘要 / L2 树与图谱 / L3 画像）。", completed), true, nil
}
