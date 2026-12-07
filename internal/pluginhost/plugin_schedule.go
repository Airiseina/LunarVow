package pluginhost

import (
	"context"
	"lunarvow/internal/store"
	"time"
)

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
