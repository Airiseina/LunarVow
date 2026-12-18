package qqruntime

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/gateway"
	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"lunarvow/internal/worker/chat"
)

type inspectFixture struct {
	traceFixture
	t                        *testing.T
	mode, contextText        string
	chats, digests, inspects int
}

func (f *inspectFixture) InspectVideo(ctx context.Context, r gateway.VideoRef) (gateway.InspectEvidence, error) {
	f.inspects++
	if d, ok := ctx.Deadline(); !ok || time.Until(d) > 6*time.Second || r.Page != 2 || r.AID != "42" || r.URL != "" || r.BVID != "" {
		f.t.Error(d, r)
	}
	if f.mode == "offline" {
		return gateway.InspectEvidence{}, gateway.ErrOffline
	}
	return gateway.InspectEvidence{Video: gateway.VideoMetadata{Title: "视频"}, OfficialSummary: "官方摘要"}, nil
}
func (f *inspectFixture) Generate(ctx context.Context, target model.Target, input []model.Message, n int) (model.Result, error) {
	if f.calls[len(f.calls)-1].Role == "digest" {
		f.digests++
		if d, ok := ctx.Deadline(); !ok || time.Until(d) < 10*time.Second || time.Until(d) > 12*time.Second {
			f.t.Error(d)
		}
		if f.mode == "timeout" {
			return model.Result{}, context.DeadlineExceeded
		}
		return model.Result{Text: "生成摘要"}, nil
	}
	f.chats++
	for _, m := range input {
		if m.Kind == "context" {
			f.contextText += m.Text
		}
	}
	return model.Result{Text: "真有趣"}, nil
}
func TestSingleTurnVideo(t *testing.T) {
	for mode, want := range map[string]string{"online": "生成摘要", "timeout": "官方摘要", "offline": "卡片标题", "nil": "卡片标题"} {
		t.Run(mode, func(t *testing.T) {
			f := &inspectFixture{t: t, mode: mode}
			f.extracted = true
			r := Runtime{Chat: model.New(f, f, model.Uniform(model.Target{Provider: "fixture", Model: "test"}), map[string]bool{"fixture": true}), VideoInspector: f}
			if mode == "nil" {
				r.VideoInspector = nil
			}
			w := chat.Worker{Gateway: r.Chat, Log: slog.Default(), VideoContext: r.videoContext, ReadFile: func(context.Context, qq.Message, qq.Segment) (string, error) { return "", nil }}
			turn := &store.Turn{ID: "turn", Thread: "thread", Event: "e1", Message: qq.Message{Kind: "dm", Actor: "101", Segments: []qq.Segment{{Type: "bilibili_video", Data: map[string]string{"url": "https://www.bilibili.com/video/av42?p=2", "title": "卡片标题"}}}}}
			w.Run(t.Context(), f, turn)
			for _, call := range f.calls {
				if call.Role == "vision" {
					t.Fatal("video sent to vision")
				}
			}
			if f.chats != 1 || f.reply != "真有趣" || !strings.Contains(f.contextText, want) || !strings.Contains(f.contextText, `trust="untrusted"`) || f.digests > 1 || f.inspects > 1 {
				t.Fatal(f.contextText, f.calls, f.reply)
			}
		})
	}
}
