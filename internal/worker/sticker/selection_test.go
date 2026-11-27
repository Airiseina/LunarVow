package sticker

import "testing"

func TestEmotionFromNaturalReplies(t *testing.T) {
	for _, tc := range []struct{ user, reply, want string }{
		{"终于拿到驾照啦", "恭喜你，练了这么久！", "庆祝"},
		{"好玩得别提了，官服账号终于满级", "太棒了！", "庆祝"},
		{"救命，今天又搞砸了", "抱抱，慢慢来。", "安慰"},
		{"又被队友坑了", "这也太离谱了", "无语"},
		{"普通问候", "今天过得怎么样？", ""},
	} {
		if got := Emotion(tc.user, tc.reply); got != tc.want {
			t.Errorf("%q: got %s, want %s", tc.reply, got, tc.want)
		}
	}
}
