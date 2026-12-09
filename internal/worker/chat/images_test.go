package chat

import (
	"bytes"
	"image"
	"image/png"
	"lunarvow/internal/model"
	"lunarvow/internal/store"
	"testing"
)

func TestImageDecodeFailureKeepsLabelsAligned(t *testing.T) {
	byEvent, labels := map[string][]string{}, map[string][]string{}
	addChatImage(byEvent, labels, "event", []byte("not an image"), "[表情包（失败图）]")
	if len(byEvent["event"]) != 0 || len(labels["event"]) != 0 {
		t.Fatal("invalid image retained", labels)
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	addChatImage(byEvent, labels, "event", raw.Bytes(), "[图片]")
	addChatImage(byEvent, labels, "event", []byte("GIF89a corrupt"), "[表情包（损坏动图）]")
	addChatImage(byEvent, labels, "event", raw.Bytes(), "[表情包（无语）]")
	if len(byEvent["event"]) != 2 || len(labels["event"]) != 2 || labels["event"][0] != "[图片]" || labels["event"][1] != "[表情包（无语）]" {
		t.Fatal("image labels became offset", labels)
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
	if got := withStickerTurnHint(turn, input); len(got) != 1 || turn.StickerHintInjected {
		t.Fatal("media-disabled turn received hint", got)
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
