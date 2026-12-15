package pluginhost

import (
	"context"
	"encoding/json"
	"lunarvow/internal/store"
	"strings"
	"time"
)

func (s *ExternalService) TriggerScheduledAction(ctx context.Context, id, slot string, opts store.PluginScheduleOptions) (int64, error) {
	action := strings.TrimSpace(opts.ActionID)
	if action == "" {
		action = "run_now"
	}
	payload := map[string]json.RawMessage{}
	if len(opts.Payload) > 0 {
		if json.Unmarshal(opts.Payload, &payload) != nil || payload == nil {
			return 0, store.InputError("定时动作 payload 须为 JSON 对象")
		}
	}
	payload["trigger_kind"] = json.RawMessage(`"scheduled"`)
	payload["slot"], _ = json.Marshal(slot)
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	return s.PluginAction(ctx, id, action, raw)
}

type pluginScheduleRepository interface {
	SavePluginSchedule(context.Context, string, store.PluginSchedule) error
	ClaimDuePluginSchedules(context.Context, time.Time) ([]store.DuePluginSchedule, error)
}

func (s *ExternalService) SavePluginSchedule(ctx context.Context, id string, in store.PluginSchedule) error {
	repo, e := s.Open(ctx)
	if e != nil {
		return e
	}
	schedule, ok := repo.(pluginScheduleRepository)
	if !ok {
		return store.InputError("插件定时存储不可用")
	}
	return schedule.SavePluginSchedule(ctx, id, in)
}
func (s *ExternalService) ClaimDuePluginSchedules(ctx context.Context, now time.Time) ([]store.DuePluginSchedule, error) {
	repo, e := s.Open(ctx)
	if e != nil {
		return nil, e
	}
	schedule, ok := repo.(pluginScheduleRepository)
	if !ok {
		return nil, store.InputError("插件定时存储不可用")
	}
	return schedule.ClaimDuePluginSchedules(ctx, now)
}
