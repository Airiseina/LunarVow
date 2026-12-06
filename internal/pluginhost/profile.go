package pluginhost

import (
	"context"
	"lunarvow/internal/store"
	"lunarvow/internal/worker/profile"
)

type ProfileRepository interface {
	EnqueueProfile(context.Context, profile.Request, string, string) (int64, error)
}

func (s *ExternalService) RequestProfileAction(ctx context.Context, id string, r profile.Request) (int64, error) {
	repo, err := s.Platform(ctx)
	if err != nil {
		return 0, err
	}
	writer, ok := repo.(ProfileRepository)
	if !ok {
		return 0, store.InputError("形象执行队列不可用")
	}
	return writer.EnqueueProfile(ctx, r, "plugin", id)
}
