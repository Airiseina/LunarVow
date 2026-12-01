package sticker

import "testing"

func TestStickerIntentFromNaturalReplies(t *testing.T) {
	for _, tc := range []struct{ reply, text, query string }{
		{"恭喜你！[[sticker:庆祝]]", "恭喜你！", "庆祝"},
		{"抱抱 [[sticker:小猫 安慰]]", "抱抱", "小猫 安慰"},
		{"今天怎么样？", "今天怎么样？", ""},
		{"好呀[[sticker:庆", "好呀", ""},
	} {
		text, query := ExtractIntent(tc.reply)
		if text != tc.text || query != tc.query {
			t.Errorf("%q: %q %q", tc.reply, text, query)
		}
	}
}
