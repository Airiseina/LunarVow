package qq

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBilibiliShares(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{"meta":{"detail_1":{"qqdocurl":"https://www.bilibili.com/video/BV1xx411c7mD?token=x&p=2","desc":"视频标题"}}}`, "https://www.bilibili.com/video/BV1xx411c7mD?p=2"},
		{`{"meta":{"news":{"jumpUrl":"https://b23.tv/Ab12?share_source=qq","title":"视频标题"}}}`, "https://b23.tv/Ab12"},
	} {
		seg := Segment{Type: "json", Data: map[string]string{"data": tc.raw}}
		for _, text := range []string{"", "看看这个"} {
			m, reason := NewPolicy("10001", nil).Normalize(fixture(t, map[string]any{"message": []Segment{seg, {Type: "text", Data: map[string]string{"text": text}}}}))
			if reason != "" || m.Text != text || len(m.VideoCards) != 1 || m.VideoCards[0].URL != tc.want || m.VideoCards[0].Title != "视频标题" {
				t.Fatal(m, reason)
			}
			m.VideoCards = nil
			refs := ExtractBilibiliVideoRefs(m)
			if len(refs) != 1 || refs[0].URL != tc.want || strings.Contains(m.Segments[0].Data["url"], "token") {
				t.Fatal(refs)
			}
		}
		seg.Data["data"] = strings.Repeat(" ", 32<<10) + tc.raw
		m, _ := NewPolicy("10001", nil).Normalize(fixture(t, map[string]any{"message": []Segment{seg}}))
		if len(m.VideoCards) > 0 || len(m.Segments) > 0 {
			t.Fatal("oversize")
		}
	}
	refs := ExtractBilibiliVideoRefs(Message{Text: "看https://m.bilibili.com/video/av42?p=2&token=x bilibili.com/video/av42?p=2 b23.tv/abc b23.tv/def"})
	if len(refs) != 2 || refs[0].AID != "42" || refs[0].Page != 2 || refs[1].URL != "https://b23.tv/abc" {
		t.Fatal(refs)
	}
}

func TestNormalizeMentionIdentityAndDisplayFallback(t *testing.T) {
	for _, tc := range []struct {
		value, want string
		mentioned   bool
	}{
		{" 10001 ", "10001", true}, {"0010001", "10001", true},
		{" all ", "all", false}, {"20002", "20002", false},
		{"+10001", "", false}, {"10001.0", "", false}, {"零", "", false},
	} {
		m, reason := NewPolicy("10001", nil).Normalize(fixture(t, map[string]any{"message": []any{
			map[string]any{"type": "at", "data": map[string]any{"qq": tc.value, "name": " 星奈\n\u200b "}},
		}}))
		if reason != "" || m.Mentioned != tc.mentioned || m.Segments[0].Data["qq"] != tc.want || m.Segments[0].Data["name"] != "星奈" {
			t.Fatalf("%q: %+v %s", tc.value, m, reason)
		}
		if m.Observed == m.Mentioned {
			t.Fatal("display name affected actual @ admission", m)
		}
	}
}

func TestNormalizeRetainsMediaSummary(t *testing.T) {
	for _, kind := range []string{"image", "mface"} {
		m, reason := NewPolicy("10001", nil).Normalize(fixture(t, map[string]any{"message": []any{map[string]any{"type": kind, "data": map[string]any{"summary": "[无语]", "url": "https://gchat.qpic.cn/preview", "sub_type": 1}}}}))
		if reason != "" || len(m.Segments) != 1 || m.Segments[0].Data["summary"] != "[无语]" || m.Segments[0].Data["url"] == "" {
			t.Fatalf("%s: %+v %s", kind, m, reason)
		}
	}
}

func fixture(t *testing.T, changes map[string]any) []byte {
	t.Helper()
	e := map[string]any{"post_type": "message", "self_id": 10001, "user_id": 20001, "message_id": -123, "time": 1794144000, "message_type": "group", "group_id": 30001, "sub_type": "normal", "message": []any{map[string]any{"type": "at", "data": map[string]any{"qq": "10001"}}, map[string]any{"type": "text", "data": map[string]any{"text": "hi"}}}}
	for k, v := range changes {
		e[k] = v
	}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func TestAdmissionUsesSegmentsAndNeverRetainsFilteredBody(t *testing.T) {
	p := NewPolicy("10001", []string{"30002"})
	for _, tt := range []struct {
		name   string
		change map[string]any
		reason string
	}{
		{"actual mention", nil, ""},
		{"disabled mention", map[string]any{"group_id": 30002}, "disabled_group"},
		{"text CQ spoof", map[string]any{"message": []any{map[string]any{"type": "text", "data": map[string]any{"text": "[CQ:at,qq=10001]"}}}}, "observed"},
		{"string CQ", map[string]any{"message": "[CQ:at,qq=10001]"}, "observed"},
		{"at all", map[string]any{"message": []any{map[string]any{"type": "at", "data": map[string]any{"qq": "all"}}}}, "observed"},
		{"only reply", map[string]any{"message": []any{map[string]any{"type": "reply", "data": map[string]any{"id": "9"}}}}, "observed"},
		{"own echo", map[string]any{"user_id": 10001}, "self_message"},
		{"outbound report", map[string]any{"post_type": "message_sent"}, "self_message"},
		{"wrong account", map[string]any{"self_id": 10002}, "wrong_account"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, reason := p.Normalize(fixture(t, tt.change))
			if tt.reason == "observed" {
				if reason != "" || !m.Observed || m.Mentioned {
					t.Fatalf("ordinary message admitted for immediate reply: reason=%q observed=%v mentioned=%v", reason, m.Observed, m.Mentioned)
				}
				return
			}
			if reason != tt.reason {
				t.Fatalf("got %q want %q", reason, tt.reason)
			}
			if reason != "" && (m.Text != "" || len(m.Segments) != 0) {
				t.Fatal("filtered body retained")
			}
		})
	}
}
func TestThreadIsolationAndNormalizedMetadata(t *testing.T) {
	p := NewPolicy("10001", nil)
	keys := map[string]bool{}
	cases := []map[string]any{
		{"message_type": "private", "sub_type": "friend", "group_id": nil},
		{"message_type": "private", "sub_type": "group"},
		{"message_type": "private", "sub_type": "other", "group_id": nil},
		nil, {"group_id": 30002},
	}
	for _, c := range cases {
		m, r := p.Normalize(fixture(t, c))
		if r != "" {
			t.Fatal(r)
		}
		if keys[m.ThreadKey] {
			t.Fatal("threads merged", m.ThreadKey)
		}
		keys[m.ThreadKey] = true
		if m.Kind == "temp" && p.CanSend(m.Kind, m.Group) {
			t.Fatal("unverified temp routed")
		}
	}
	m, r := p.Normalize(fixture(t, map[string]any{"sub_type": "anonymous", "anonymous": map[string]any{"id": 88, "name": "name"}}))
	if r != "" || m.Actor != "anonymous" {
		t.Fatal("anonymous actor became a real identity")
	}
	first, _ := p.Normalize(fixture(t, nil))
	again, _ := p.Normalize(fixture(t, nil))
	if first.DedupKey != again.DedupKey {
		t.Fatal("unstable dedup key")
	}
	big := []byte(`{"post_type":"message","message_type":"private","sub_type":"friend","self_id":"10001","user_id":9007199254740993,"message_id":-2147483648,"time":1794144000,"message":[{"type":"reply","data":{"id":"-100"}},{"type":"text","data":{"text":"literal [CQ:at,qq=10001]"}}]}`)
	m, r = p.Normalize(big)
	if r != "" || m.Actor != "9007199254740993" || m.ReplyID != "-100" {
		t.Fatalf("IDs lost: %s %v", r, m)
	}
}
