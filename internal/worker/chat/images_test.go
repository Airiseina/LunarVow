package chat

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	"image/png"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"lunarvow/internal/model"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

type imageStoreStub struct {
	images []store.ChatImage
	err    error
}

func (s imageStoreStub) ChatImages(context.Context, *store.Turn) ([]store.ChatImage, error) {
	return s.images, s.err
}

func (imageStoreStub) KnownChatSticker(context.Context, string, qq.Segment, []byte) (bool, []string, error) {
	return false, nil, errors.New("lookup failed")
}

func TestChatImagesFailureOnlyHintsForPreviewableSegments(t *testing.T) {
	photo := qq.Segment{Type: "image", Data: map[string]string{"file": "0123456789abcdef0123456789abcdef.png"}}
	mall := qq.Segment{Type: "mface", Data: map[string]string{"url": "https://a.qpic.cn/mface?rkey=secret"}}
	text := qq.Segment{Type: "text", Data: map[string]string{"text": "[图片]"}}
	for _, tc := range []struct {
		name     string
		segments []qq.Segment
		wantHint bool
	}{
		{"photo", []qq.Segment{text, photo, photo}, true},
		{"mall sticker", []qq.Segment{mall}, true},
		{"text", []qq.Segment{text}, false},
		{"no preview", []qq.Segment{{Type: "mface"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			w := Worker{Log: slog.New(slog.NewTextHandler(&logs, nil))}
			turn := &store.Turn{ID: "t1", Event: "e1", Message: qq.Message{Segments: tc.segments}}
			input := []model.Message{{Role: "user", EventID: "e1", Text: "[图片]"}}
			out := w.withImages(t.Context(), imageStoreStub{err: errors.New("query failed")}, turn, input, nil)
			if log := logs.String(); !strings.Contains(log, "level=WARN") || !strings.Contains(log, "读取聊天图片元数据失败") ||
				!strings.Contains(log, "turn=t1 event=e1") || !strings.Contains(log, "query failed") || strings.Contains(log, "secret") {
				t.Fatal("unexpected metadata warning", log)
			}
			if len(out) == 0 || out[0].Text != input[0].Text {
				t.Fatal("original message lost", out)
			}
			if tc.wantHint {
				if len(out) != 2 || out[1].Kind != "context" || !strings.Contains(out[1].Text, "当前消息带有图片，但这次未能读取图片内容。") {
					t.Fatal("expected one runtime hint", out)
				}
			} else if len(out) != 1 {
				t.Fatal("unexpected image hint", out)
			}
		})
	}
}

func TestKnownStickerFailureStillSendsImage(t *testing.T) {
	var raw, logs bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	w := Worker{
		Log:      slog.New(slog.NewTextHandler(&logs, nil)),
		Download: func(context.Context, qq.Segment) ([]byte, error) { return raw.Bytes(), nil },
	}
	turn := &store.Turn{ID: "t1", Event: "e1"}
	ledger := imageStoreStub{images: []store.ChatImage{{Event: "e2", Kind: "photo"}}}
	input := []model.Message{{Role: "user", EventID: "e2", Text: "[图片]"}}
	out := w.withImages(t.Context(), ledger, turn, input, func(context.Context) bool { return true })
	got := model.AssembleChat(prompt.DefaultPersona(), "", out)
	if len(got) != 3 || !strings.HasPrefix(got[2].ImageData, "data:image/jpeg;base64,") || !strings.Contains(got[1].Text, "严禁描述") {
		t.Fatal("image missing from model input after sticker lookup failed")
	}
	if log := logs.String(); !strings.Contains(log, "level=WARN") || !strings.Contains(log, "turn=t1 event=e2") ||
		!strings.Contains(log, "lookup failed") || strings.Contains(log, "base64") {
		t.Fatal("unexpected sticker lookup warning", log)
	}
}

func TestObservedCandidateImagesSurviveTranscriptAssembly(t *testing.T) {
	input := []model.Message{
		{Role: "user", Kind: "group_transcript", EventID: "old", Text: "【客观第三人称群聊实录】\n[小北 10:00]: [图片]"},
		{Role: "assistant", Kind: "group_transcript", EventID: "old", Text: "[星奈(你) 10:00]: BOT_ONLY_ANSWER"},
		{Role: "user", Kind: "group_transcript", EventID: "current", Text: "[小南 10:01]: @小北 [图片]\n对方并未 @你/引用你，请以第三人群友视角判断。"},
	}
	withImages := attachChatImages(input, map[string][]string{"old": {"old-image"}, "current": {"current-image", "current-image-2"}},
		map[string][]string{"old": {"[图片]"}, "current": {"[表情包（无语）]", "[图片]"}})
	if withImages[1].ImageData != "" || len(withImages[1].Images) != 0 || withImages[1].Role != "assistant" {
		t.Fatal("reply inherited its triggering user's image", withImages[1])
	}
	if withImages[2].ImageData != "current-image" || !strings.Contains(withImages[2].Text, "[表情包（无语）]") {
		t.Fatal(withImages)
	}
	got := model.AssembleChat(prompt.DefaultPersona(), "", withImages)
	if len(got) != 2 || got[1].Role != "user" || got[1].ImageData != "old-image" ||
		len(got[1].Images) != 2 || got[1].Images[0] != "current-image" || got[1].Images[1] != "current-image-2" {
		t.Fatal("candidate image lost during transcript merge", got)
	}
	images := append([]string{got[1].ImageData}, got[1].Images...)
	oldImages := 0
	for _, data := range images {
		if data == "old-image" {
			oldImages++
		}
	}
	if oldImages != 1 {
		t.Fatal("historical image was attached more than once", images)
	}
}

func TestImagesArePreparedSeriallyWithTurnBudget(t *testing.T) {
	// Header-only WebP fixtures exercise request budgeting without allocating
	// decoded pixels; WebP remains encoded through the standard library pipeline.
	raw := make([]byte, 1<<20)
	copy(raw, "RIFF")
	binary.LittleEndian.PutUint32(raw[4:], uint32(len(raw)-8))
	copy(raw[8:], "WEBPVP8 ")
	binary.LittleEndian.PutUint32(raw[16:], 10)
	copy(raw[23:], []byte{0x9d, 1, 0x2a})
	binary.LittleEndian.PutUint16(raw[26:], 640)
	binary.LittleEndian.PutUint16(raw[28:], 480)
	copy(raw[30:], "JUNK")
	binary.LittleEndian.PutUint32(raw[34:], uint32(len(raw)-38))
	var order []string
	worker := Worker{Download: func(context.Context, qq.Segment) ([]byte, error) {
		order = append(order, "download")
		return raw, nil
	}}
	known := func(context.Context, string, qq.Segment, []byte) (bool, []string, error) {
		order = append(order, "classify")
		return false, nil, nil
	}
	images := []store.ChatImage{{Event: "a"}, {Event: "a"}, {Event: "a"}, {Event: "a"}}
	input := []model.Message{{Role: "user", EventID: "a", Text: "[图片] [图片] [图片]"}}
	out := worker.prepareImages(t.Context(), &store.Turn{}, input, func(context.Context) bool { return true }, images, known)
	if strings.Join(order, ",") != "download,classify,download,classify,download,classify,download,classify" {
		t.Fatal("images were not processed one at a time or cap exceeded", order)
	}
	if len(out) != 2 || out[0].ImageData == "" || len(out[0].Images) != 3 {
		t.Fatal("turn budget failed", len(out), len(out[0].Images))
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.SplitN(out[0].ImageData, ",", 2)[1])
	if err != nil || len(decoded) > store.MaxChatVisionTurnBytes {
		t.Fatal(len(decoded), err)
	}
	var small bytes.Buffer
	if err := png.Encode(&small, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	order = nil
	worker.Download = func(context.Context, qq.Segment) ([]byte, error) {
		order = append(order, "download")
		return small.Bytes(), nil
	}
	out = worker.prepareImages(t.Context(), &store.Turn{}, input, func(context.Context) bool { return true }, images, known)
	if len(out) != 2 || out[0].ImageData == "" || len(out[0].Images) != 3 || strings.Join(order, ",") != "download,classify,download,classify,download,classify,download,classify" {
		t.Fatal("three-image sequential path failed", order)
	}
	var logs bytes.Buffer
	worker.Log = slog.New(slog.NewTextHandler(&logs, nil))
	worker.Download = func(context.Context, qq.Segment) ([]byte, error) {
		return nil, &url.Error{Op: "Get", URL: "https://a.qpic.cn/img?rkey=secret", Err: errors.New("unavailable")}
	}
	out = worker.prepareImages(t.Context(), &store.Turn{ID: "t1"}, input, func(context.Context) bool { return true }, images, known)
	if len(out) != 2 || !strings.Contains(out[1].Text, "未能读取图片内容") {
		t.Fatal("missing failure hint", out)
	}
	if log := logs.String(); !strings.Contains(log, "level=WARN") || !strings.Contains(log, "turn=t1 event=a err=unavailable") ||
		strings.Contains(log, "secret") {
		t.Fatal("unexpected image preparation warning", log)
	}
}

func TestImageDecodeFailureKeepsLabelsAligned(t *testing.T) {
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	ledger := imageStoreStub{images: []store.ChatImage{
		{Event: "event", Kind: "sticker", Summary: "失败图"},
		{Event: "event", Kind: "photo"},
		{Event: "event", Kind: "sticker", Summary: "损坏动图"},
		{Event: "event", Kind: "sticker", Summary: "无语"},
	}}
	data := [][]byte{[]byte("not an image"), raw.Bytes(), []byte("GIF89a corrupt"), raw.Bytes()}
	w := Worker{Download: func(context.Context, qq.Segment) ([]byte, error) {
		b := data[0]
		data = data[1:]
		return b, nil
	}}
	input := []model.Message{{Role: "user", EventID: "event", Text: "看"}}
	out := w.withImages(t.Context(), ledger, &store.Turn{}, input, func(context.Context) bool { return true })
	if out[0].ImageData == "" || len(out[0].Images) != 1 || out[0].Text != "看 [图片] [表情包（无语）]" {
		t.Fatal("image labels became offset", out[0].Text)
	}
}

func TestSlowImageBatchReservesReplyTime(t *testing.T) {
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name              string
		turn, wantElapsed time.Duration
		wantCalls         int
	}{
		{"batch cap", 90 * time.Second, 25 * time.Second, 3},
		{"short turn", 31 * time.Second, 6 * time.Second, 2},
		{"only reply time left", 18 * time.Second, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				ctx, cancel := context.WithTimeout(t.Context(), tc.turn)
				defer cancel()
				calls := 0
				w := Worker{Download: func(call context.Context, _ qq.Segment) ([]byte, error) {
					calls++
					if calls == 1 {
						return raw.Bytes(), nil
					}
					<-call.Done()
					return nil, call.Err()
				}}
				ledger := imageStoreStub{images: []store.ChatImage{{Event: "e"}, {Event: "e"}, {Event: "e"}, {Event: "e"}}}
				input := []model.Message{{Role: "user", EventID: "e", Text: "看图"}}
				out := w.withImages(ctx, ledger, &store.Turn{}, input, func(ctx context.Context) bool { return ctx.Err() == nil })
				if ctx.Err() != nil || time.Since(start) != tc.wantElapsed || calls != tc.wantCalls {
					t.Fatal(ctx.Err(), time.Since(start), calls)
				}
				if tc.wantCalls == 0 {
					if len(out) != 2 || !strings.Contains(out[1].Text, unreadableImageHint) {
						t.Fatal("missing unreadable image hint")
					}
				} else if out[0].ImageData == "" || len(out[0].Images) != 0 || len(out) < 2 || !strings.Contains(out[1].Text, partialImageHint) {
					t.Fatal("partial result lost its first image or hint")
				}
			})
		})
	}
}

func TestStickerTurnHintIsInjectedOnce(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		t.Run(map[bool]string{false: "newly classified sticker", true: "battle hint already prepared"}[prepared], func(t *testing.T) {
			turn := &store.Turn{UserSentSticker: true, StickerHintInjected: prepared}
			input := []model.Message{{Context: &model.ChatContext{StickerHint: "enabled"}}, {Role: "user", Text: "[表情包]"}}
			if prepared {
				input = append(input, model.RuntimeMessage("正在斗图"))
			}
			out := withStickerTurnHint(turn, input)
			out = withStickerTurnHint(turn, out)
			count := 0
			for _, m := range out {
				if m.Kind == "context" {
					count++
				}
			}
			if count != 1 || !turn.StickerHintInjected {
				t.Fatal("missing or duplicate turn hint", out)
			}
		})
	}
	turn := &store.Turn{UserSentSticker: true}
	input := []model.Message{{Context: &model.ChatContext{}}}
	if got := withStickerTurnHint(turn, input); len(got) != 2 || !turn.StickerHintInjected || !strings.Contains(got[1].Text, "严禁描述") || strings.Contains(got[1].Text, "回一张") {
		t.Fatal("media-disabled turn needs anti-description hint without sticker offer", got)
	}
}

func TestDownloadedStickerReplacesPhotoPlaceholder(t *testing.T) {
	if got := annotateImages("[青禾 15:04]: [图片]", []string{"[表情包]"}); got != "[青禾 15:04]: [表情包]" {
		t.Fatal(got)
	}
	if got := annotateImages("今天吃的", []string{"[图片]"}); got != "今天吃的 [图片]" {
		t.Fatal(got)
	}
	if got := annotateImages("[图片] [图片] [表情包（无语）]", []string{"[图片]", "[表情包]", "[表情包（哈哈）]"}); got != "[图片] [表情包] [表情包（哈哈）]" {
		t.Fatal(got)
	}
	if got := annotateImages("[表情包（无语）] [图片] [表情包]", []string{"[表情包（哈哈）]", "[图片]", "[表情包（抽象）]"}); got != "[表情包（哈哈）] [图片] [表情包（抽象）]" {
		t.Fatal(got)
	}
}

func TestScheduledVideoNote(t *testing.T) {
	if got := videoNote("这个好玩 [[sticker:笑]] [[poke]] https://www.bilibili.com/video/av12345?p=2"); got != "这个好玩" {
		t.Fatalf("card description %q", got)
	}
}
