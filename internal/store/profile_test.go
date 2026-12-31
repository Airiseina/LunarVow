package store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/worker/profile"
)

func TestMentionsBotProfile(t *testing.T) {
	for _, text := range []string{"你空间刚发的说说啥意思", "动态", "个签", "签名", "怎么换头像了", "在线状态", "资料", "网名", "昵称", "简介", "QZone", "your PROFILE", "Avatar", "your signature"} {
		if !mentionsBotProfile("为啥发那个", text) {
			t.Errorf("missed %q", text)
		}
	}
	if mentionsBotProfile() || mentionsBotProfile("", "今晚吃什么", "为啥发那个", "What's up?") {
		t.Fatal("unrelated text triggered profile history")
	}
}

func TestProfileHistoryLine(t *testing.T) {
	at := time.Date(2026, 1, 1, 20, 5, 0, 0, time.UTC)
	for _, tc := range []struct{ action, summary, content, want string }{
		{"send_qzone_msg", "ignored", "吹晚风", "说说：吹晚风"},
		{"send_qzone_msg", `send_qzone_msg {"images":["base64://secret"]}`, " ", "说说：发了一条配图/表情包说说"},
		{"set_self_longnick", "", "月色如水", "个签：月色如水"},
		{"set_diy_online_status", "", "听歌", "在线状态：听歌"},
		{"set_qq_avatar", "蓝色小猫", "base64://secret", "头像：蓝色小猫"},
		{"set_qq_avatar", "set_qq_avatar {}", "", "头像：换了新头像"},
		{"set_qq_profile", "", "星奈", "昵称：星奈"},
		{"set_qzone_profile", "", "小角落，随手记", "空间资料：小角落，随手记"},
	} {
		if got := profileHistoryLine(at, tc.action, tc.summary, tc.content); got != "01-02 04:05 "+tc.want {
			t.Errorf("%s: %q", tc.action, got)
		}
	}
}

func TestProfileHistoryRequiresPublicActions(t *testing.T) {
	if !strings.Contains(publicProfileHistorySQL, "AND "+publicProfileAction) ||
		!strings.Contains(publicProfileAction, "IN ('1','4')") || !strings.Contains(publicProfileAction, "target_uins") {
		t.Fatal("history must exclude restricted and targeted posts")
	}
}

func TestProfileTestAllowsPostOptionsWithoutContent(t *testing.T) {
	for _, raw := range []string{
		`{"ugc_right":64}`,
		`{"ugc_right":64,"images":["https://example.com/a.gif"]}`,
		`{"content":"  ","ugc_right":64}`,
	} {
		r, err := normalizeProfileTest(profile.Request{Action: "send_qzone_msg", Params: json.RawMessage(raw)})
		var got map[string]json.RawMessage
		if err != nil || json.Unmarshal(r.Params, &got) != nil || string(got["ugc_right"]) != "64" || got["content"] != nil {
			t.Fatalf("%s: %s, %v", raw, r.Params, err)
		}
		if _, err := profile.Normalize(r); (err == nil) != (got["images"] != nil) {
			t.Fatal("an incomplete post must still fail final/plugin validation")
		}
	}
	for _, raw := range []string{`{"ugc_right":999}`, `{"ugc_right":64,"images":[17]}`} {
		if _, err := normalizeProfileTest(profile.Request{Action: "send_qzone_msg", Params: json.RawMessage(raw)}); err == nil {
			t.Fatalf("invalid post options accepted: %s", raw)
		}
	}
}
