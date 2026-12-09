package store

import (
	"lunarvow/internal/memory"
	"lunarvow/internal/qq"
	"slices"
	"strings"
	"testing"
)

func TestMemorySocialContextPreservesCommandsAndReplyMarker(t *testing.T) {
	in := memory.Input{Kind: "group", Text: "记住：偏好=星露谷",
		History:       []memory.Statement{{Role: "assistant", Text: "到点了", Event: "schedule"}, {Role: "assistant", Text: "行", Event: "current"}},
		GroupActivity: []memory.Statement{{Role: "李四", Text: "[回复原消息] 我在听", Event: "reply"}, {Role: "王五", Text: "比赛几点开始", Event: "other"}},
	}
	names := map[string]string{"10001": "星奈", "20001": "张三", "20002": "李四", "20003": "王五"}
	social := map[string]socialContext{
		"current": {Account: "10001", Actor: "20001", Speaker: "张三", Names: names, Segments: []qq.Segment{{Type: "at", Data: map[string]string{"qq": "20002"}}}},
		"reply":   {Account: "10001", Actor: "20002", Speaker: "李四", Names: names, Quoted: true, QuoteActor: "20001", QuoteText: "有点难过"},
		"other":   {Account: "10001", Actor: "20003", Speaker: "王五", Names: names},
	}
	renderMemoryInput(&in, "current", social)
	if in.Text != "记住：偏好=星露谷" || in.MessageContext != "[张三]: @李四 记住：偏好=星露谷" {
		t.Fatal("current message was polluted", in.Text, in.MessageContext)
	}
	if got := memory.LocalDecision(in); got.Action != "upsert" || got.Value != "星露谷" {
		t.Fatal(got)
	}
	if in.History[0].Text != "到点了" || in.History[1].Text != "[你回复 张三]: 行" {
		t.Fatal("assistant recipient missing or invented", in.History)
	}
	if got := in.GroupActivity[0].Text; got != "[回复原消息] [李四]: [回复 张三: \"有点难过\"] 我在听" {
		t.Fatal("original reply contract lost", got)
	}
	if strings.Contains(in.GroupActivity[1].Text, "[回复原消息]") {
		t.Fatal("ordinary activity relabeled as reply")
	}
}

func TestEmptyQuoteUsesRecipientWithoutEmptyExcerpt(t *testing.T) {
	c := socialContext{Account: "10001", Quoted: true, QuoteActor: "20002", QuoteText: " \t\n", Names: map[string]string{"20002": "李四"}}
	if got := renderSocial("哈哈", c, true); got != "[回复 李四] 哈哈" {
		t.Fatal(got)
	}
	c.QuoteBot = true
	if got := renderSocial("", c, true); got != "[回复 你(星奈)]" {
		t.Fatal(got)
	}
}

func TestGroupSocialRendering(t *testing.T) {
	c := socialContext{Account: "10001", Actor: "20001", Names: map[string]string{"10001": "星奈", "20001": "张三", "20002": "李四", "20003": "王五"}}
	c.Segments = []qq.Segment{{Type: "at", Data: map[string]string{"qq": "20003"}}, {Type: "mface", Data: map[string]string{"summary": "[无语]"}}}
	c.Quoted = true
	c.QuoteActor = "20002"
	c.QuoteText = "你说的那件事"
	got := renderSocial("咋回事", c, true)
	for _, want := range []string{"[回复 李四: \"你说的那件事\"]", "@王五", "[表情包: 无语]"} {
		if !strings.Contains(got, want) {
			t.Fatal(got, want)
		}
	}
	if socialDirection(c) != "@王五 / 回复李四" {
		t.Fatal(socialDirection(c))
	}
	c.QuoteBot = true
	c.Segments = []qq.Segment{{Type: "at", Data: map[string]string{"qq": "10001"}}, {Type: "at", Data: map[string]string{"qq": "all"}}}
	got = renderSocial("在吗", c, true)
	if !strings.Contains(got, "[回复 你(星奈)") || !strings.Contains(got, "@你(星奈) @全体成员") || socialDirection(c) != "@你 / @全体成员 / 回复你" {
		t.Fatal(got, socialDirection(c))
	}
	if displayMember(nil, "12345678") != "群友·5678" {
		t.Fatal("unreadable fallback")
	}
}

func TestMediaHistoryPlaceholders(t *testing.T) {
	for _, tc := range []struct {
		seg  qq.Segment
		want string
	}{
		{qq.Segment{Type: "image"}, "[图片]"},
		{qq.Segment{Type: "image", Data: map[string]string{"sub_type": "1"}}, "[表情包]"},
		{qq.Segment{Type: "mface", Data: map[string]string{"summary": "[无语]"}}, "[表情包: 无语]"},
		{qq.Segment{Type: "face"}, "[QQ表情]"},
	} {
		if got := renderSocial("", socialContext{Segments: []qq.Segment{tc.seg}}, false); got != tc.want {
			t.Fatal(got, tc.want)
		}
	}
}

func TestStickerBattleAndCooldown(t *testing.T) {
	face := []qq.Segment{{Type: "face"}}
	photo := []qq.Segment{{Type: "image", Data: map[string]string{"sub_type": "0"}}}
	if stickerBattleHint(face, "", nil) == "" || stickerBattleHint(face, "笑死", [][]qq.Segment{face}) == "" {
		t.Fatal("battle hint missing")
	}
	if stickerBattleHint(photo, "", nil) != "" || stickerBattleHint(face, "嗯", [][]qq.Segment{photo, face}) != "" {
		t.Fatal("ordinary photo or interrupted run counted as battle")
	}
	for _, tc := range []struct {
		pure, sent bool
		user       string
		want       bool
	}{{false, true, "哈哈", true}, {true, false, "", true}, {false, false, "来个表情包", true}, {false, false, "哈哈", false}} {
		if stickerSkipsCooldown(tc.pure, tc.user, tc.sent) != tc.want {
			t.Fatal(tc)
		}
	}
}

func TestStickerKeywordExpansion(t *testing.T) {
	for query, wants := range map[string][]string{"笑死 无语": {"笑死", "哈哈", "翻白眼"}, "震惊得绷不住了": {"震惊", "吃惊", "哈哈", "不住"}, "困": {"晚安", "摸鱼"}} {
		words := stickerKeywords(query)
		for _, want := range wants {
			if !slices.Contains(words, want) {
				t.Fatal(query, words, want)
			}
		}
	}
}

func TestDirectGroupDialogueExcludesUnrelatedActors(t *testing.T) {
	if mainGroupCandidate(false, false, false, false, false, false) {
		t.Fatal("unrelated group message admitted to main dialogue")
	}
	for i := 0; i < 6; i++ {
		var flags [6]bool
		flags[i] = true
		if !mainGroupCandidate(flags[0], flags[1], flags[2], flags[3], flags[4], flags[5]) {
			t.Fatal("related history or proactive timeline excluded", i)
		}
	}
}
