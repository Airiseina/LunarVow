package model

import (
	"context"
	"testing"
)

func TestClassifyCommentImage(t *testing.T) {
	const meme = `{"decision":"sticker","sticker_tag":"好耶","sticker_description":"欢呼"}`
	const avatar = `{"decision":"avatar","avatar_score":13,"avatar_description":"蓝色"}`
	for _, tc := range []struct {
		reply, provider   string
		stickers, avatars bool
		want              string
		calls             int
	}{
		{meme, "fixture", true, true, "sticker", 1},
		{avatar, "fixture", true, true, "avatar", 1},
		{`{"decision":"none"}`, "fixture", true, true, "none", 1},
		{`{"decision":"sticker","sticker_tag":"1234567890123"}`, "fixture", true, true, "none", 1},
		{`{"decision":"sticker"}`, "fixture", true, true, "none", 1},
		{meme, "fixture", false, true, "none", 1},
		{avatar, "fixture", true, false, "none", 1},
		{meme, "disabled", true, true, "none", 0},
		{meme, "missing", true, true, "none", 0},
		{meme, "fixture", false, false, "none", 0},
	} {
		l := &videoLedger{}
		calls := 0
		b := Uniform(Target{Provider: "fixture", Model: "test"})
		b["vision"] = Target{Provider: tc.provider, Model: "vision"}
		g := New(l, rsiAdapter(func(context.Context, Target, []Message, int) (Result, error) {
			calls++
			return Result{Text: tc.reply}, nil
		}), b, map[string]bool{"fixture": true})
		d, e := g.ClassifyCommentImage(t.Context(), "data:image/png;base64,AA==", tc.stickers, tc.avatars)
		if e != nil || calls != tc.calls || d.Decision != tc.want || calls > 0 && (l.call.Lane != "sticker" || l.call.Role != "vision") || d.Decision == "avatar" && d.AvatarScore != 10 || d.Decision == "sticker" && d.StickerTag != "好耶" {
			t.Fatal(tc, d, e, calls, l.call)
		}
	}
}
