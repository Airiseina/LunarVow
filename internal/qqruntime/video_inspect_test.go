package qqruntime

import (
	"bytes"
	"context"
	"image"
	"image/png"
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
	if d, ok := ctx.Deadline(); !ok || time.Until(d) > 8*time.Second || r.Page != 2 || r.AID != "42" || r.URL != "" || r.BVID != "" {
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
		if d, ok := ctx.Deadline(); !ok || time.Until(d) < 10*time.Second || time.Until(d) > 14*time.Second {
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
	for mode, want := range map[string]string{"online": "生成摘要", "timeout": "官方摘要", "offline": "", "nil": ""} {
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
			if want == "" {
				if f.chats != 0 || f.reply != "" {
					t.Fatal(f.reply)
				}
				return
			}
			if f.chats != 1 || f.reply != "真有趣" || !strings.Contains(f.contextText, want) || !strings.Contains(f.contextText, `trust="untrusted"`) || f.digests > 1 || f.inspects > 1 {
				t.Fatal(f.contextText, f.calls, f.reply)
			}
		})
	}
}

type mediaFixture struct {
	traceFixture
	image, fail   bool
	plain, vision string
	code          string
}

func (f *mediaFixture) ChatImages(context.Context, *store.Turn) ([]store.ChatImage, error) {
	if f.image {
		return []store.ChatImage{{Event: "e1", Kind: "photo"}}, nil
	}
	return nil, nil
}
func (*mediaFixture) ChatFiles(context.Context, *store.Turn) ([]store.ChatImage, error) {
	return nil, nil
}
func (*mediaFixture) KnownChatSticker(context.Context, string, qq.Segment, []byte) (bool, []string, error) {
	return false, nil, nil
}
func (*mediaFixture) PrepareContext(_ context.Context, t *store.Turn) ([]model.Message, error) {
	return []model.Message{{Context: &model.ChatContext{EventID: t.Event, EventKind: "qq_message"}}, {Role: "user", Text: t.Message.Text, EventID: t.Event}}, nil
}
func (f *mediaFixture) FinishTurn(_ context.Context, _ *store.Turn, text, code string, _ qq.Policy) error {
	f.reply, f.code = text, code
	return nil
}
func (f *mediaFixture) Generate(_ context.Context, _ model.Target, input []model.Message, _ int) (model.Result, error) {
	var all string
	var image bool
	for _, m := range input {
		all += m.Text
		image = image || m.ImageData != ""
	}
	if image {
		f.vision = all
		if f.fail {
			return model.Result{}, model.Failure{Code: "upstream"}
		}
	} else {
		f.plain = all
	}
	return model.Result{Text: "行呀"}, nil
}
func TestVisionFailureAndRecovery(t *testing.T) {
	f := &mediaFixture{fail: true}
	f.extracted = true
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	bindings := model.Uniform(model.Target{Provider: "fixture", Model: "test"})
	bindings["vision"] = bindings["chat"]
	w := chat.Worker{Gateway: model.New(f, f, bindings, map[string]bool{"fixture": true}), Log: slog.Default(), Download: func(context.Context, qq.Segment) ([]byte, error) { return raw.Bytes(), nil }}
	run := func(text, want string, photo bool) {
		f.image, f.plain, f.vision = photo, "", ""
		turn := &store.Turn{ID: "turn", Thread: t.Name(), Event: "e1", Message: qq.Message{Kind: "dm", Actor: "101", Text: text}, ParticipationAction: "sticker"}
		w.Run(t.Context(), f, turn)
		if f.reply != want || f.code != "" || want == "" && turn.ParticipationAction != "" {
			t.Fatal(text, f.reply, f.code, turn.ParticipationAction)
		}
	}
	run("[图片]今晚有空吗", "行呀", true)
	if f.vision == "" || !strings.Contains(f.plain, "今晚有空吗") || strings.Contains(f.plain, "[图片]") || strings.Contains(f.plain, "本轮带有图片") {
		t.Fatal("bad plain retry", f.plain)
	}
	run("普通文字", "行呀", false)
	for i := 2; i <= 7; i++ {
		want := ""
		if i == 5 {
			want = chat.MediaComplaint
		}
		run("[图片]", want, true)
		if f.plain != "" {
			t.Fatal("unexpected text retry")
		}
	}
	run("[图片]今晚有空吗", "行呀", true)
	if strings.Contains(f.plain, chat.MediaRecoveryHint) {
		t.Fatal("false recovery")
	}
	f.fail = false
	for i := range 2 {
		run("[图片]", "行呀", true)
		if strings.Contains(f.vision, chat.MediaRecoveryHint) != (i == 0) {
			t.Fatal("wrong recovery count", i)
		}
	}
}
