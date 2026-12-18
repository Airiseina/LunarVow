package qqruntime

import (
	"context"

	"lunarvow/internal/gateway"
	"lunarvow/internal/qq"
)

type VideoInspector = gateway.VideoInspector

func (r Runtime) videoContext(ctx context.Context, m qq.Message) string {
	return gateway.VideoContext(ctx, r.VideoInspector, r.Chat, qq.ExtractBilibiliVideoRefs(m))
}
