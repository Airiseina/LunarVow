package store

import (
	"encoding/json"
	"testing"

	"lunarvow/internal/worker/profile"
)

func TestProfileMemoriesDescribeActionsNaturally(t *testing.T) {
	for _, tc := range []struct{ action, params, summary, want string }{
		{"set_self_longnick", `{"longNick":"慢慢来"}`, "", "我把QQ个性签名改成了：慢慢来"},
		{"send_qzone_msg", `{"content":"听点爵士","images":["profile-asset:7"],"ugc_right":1}`, "", "我发了一条QQ空间说说：听点爵士（带了配图）"},
		{"send_qzone_msg", `{"content":"听点爵士","target_uins":[],"ugc_right":4}`, "", "我发了一条QQ空间说说：听点爵士"},
		{"send_qzone_msg", `{"content":"仅自己","images":["profile-asset:7"],"ugc_right":64}`, "", ""},
		{"send_qzone_msg", `{"content":"指定可见","target_uins":["12345"],"ugc_right":16}`, "", ""},
		{"send_qzone_msg", `{"content":"部分好友","target_uins":["12345"],"ugc_right":4}`, "", ""},
		{"send_qzone_msg", `{"content":"指定不可见","ugc_right":128}`, "", ""},
		{"send_qzone_msg", `{"content":"未知范围"}`, "", ""},
		{"set_qq_profile", `{"nickname":"星奈","sex":2}`, "", "我更新了QQ个人资料，昵称：星奈，性别：女"},
		{"set_qzone_profile", `{"name":"小角落","description":"随手记"}`, "", "我更新了QQ空间资料，名称：小角落，说明：随手记"},
		{"set_qzone_profile", `{"description":"新的简介"}`, "", "我更新了QQ空间资料，说明：新的简介"},
		{"set_qq_avatar", `{"file":"profile-asset:7"}`, "", "我换了新的QQ头像。"},
		{"set_qq_avatar", `{"file":"profile-asset:7"}`, "我换了新的QQ头像：月亮", "我换了新的QQ头像：月亮"},
	} {
		if got := profileMemoryBody(profile.Action{Action: tc.action, Params: json.RawMessage(tc.params), Summary: tc.summary}); got != tc.want {
			t.Fatal(got, tc.want)
		}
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
		if _, err := profile.Normalize(r); err == nil {
			t.Fatal("an incomplete post must still fail final/plugin validation")
		}
	}
	for _, raw := range []string{`{"ugc_right":999}`, `{"ugc_right":64,"images":[17]}`} {
		if _, err := normalizeProfileTest(profile.Request{Action: "send_qzone_msg", Params: json.RawMessage(raw)}); err == nil {
			t.Fatalf("invalid post options accepted: %s", raw)
		}
	}
}
