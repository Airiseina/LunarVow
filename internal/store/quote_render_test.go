package store

import (
	"lunarvow/internal/qq"
	"strings"
	"testing"
)

func TestQuoteSnapshotAndBothScenes(t *testing.T) {
	c := replySnapshot(socialContext{Account: "10001", Names: map[string]string{}, Segments: []qq.Segment{{Type: "reply", Data: map[string]string{"quoted_sender_id": "20001", "quoted_sender_name": "原昵称", "quoted_text": strings.Repeat("猫", 130)}}}})
	if !c.Quoted || c.QuoteBot || c.QuoteActor != "20001" {
		t.Fatal(c)
	}
	for _, group := range []bool{false, true} {
		got := renderSocial("嗯", c, group)
		if !strings.HasPrefix(got, "[回复 原昵称:") || !strings.Contains(got, strings.Repeat("猫", 120)) || strings.Contains(got, strings.Repeat("猫", 121)) {
			t.Fatal(got)
		}
		c.QuoteBot = true
		got = renderSocial("嗯", c, group)
		want := "[回复 你:"
		if group {
			want = "[回复 你(星奈):"
		}
		if !strings.HasPrefix(got, want) {
			t.Fatal(got)
		}
		c.QuoteBot = false
	}
	if got := renderSocial("", socialContext{Segments: []qq.Segment{{Type: "forward"}}}, false); got != "[合并转发消息]" {
		t.Fatal(got)
	}
	c.Quoted = true
	c.QuoteText = "SQL wins"
	if replySnapshot(c).QuoteText != "SQL wins" {
		t.Fatal("snapshot replaced SQL")
	}
}
