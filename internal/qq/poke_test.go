package qq_test

import (
	"encoding/json"
	"strings"
	"testing"

	"lunarvow/internal/qq"
	"lunarvow/internal/worker/sticker"
)

func TestNormalizePoke(t *testing.T) {
	for _, tc := range []struct {
		name         string
		fields       map[string]any
		reason, kind string
	}{
		{"group", map[string]any{"group_id": 30001}, "", "group"},
		{"dm", nil, "", "dm"},
		{"fallback sender", map[string]any{"user_id": nil, "sender_id": 20001}, "", "dm"},
		{"other target", map[string]any{"target_id": 20002}, "poke_other_target", ""},
		{"self echo", map[string]any{"user_id": 10001}, "self_message", ""},
		{"wrong account", map[string]any{"self_id": 10002}, "wrong_account", ""},
		{"other notice", map[string]any{"sub_type": "honor"}, "non_message", ""},
		{"invalid actor", map[string]any{"user_id": 0}, "malformed", ""},
		{"invalid time", map[string]any{"time": 0}, "malformed", ""},
		{"disabled group", map[string]any{"group_id": 30002}, "disabled_group", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := map[string]any{"post_type": "notice", "notice_type": "notify", "sub_type": "poke", "self_id": 10001, "user_id": 20001, "target_id": 10001, "time": 1700000000}
			for k, v := range tc.fields {
				e[k] = v
			}
			raw, _ := json.Marshal(e)
			p := qq.NewPolicy("10001", []string{"30002"})
			m, why := p.Normalize(raw)
			if why != tc.reason {
				t.Fatalf("%+v %s", m, why)
			}
			if why != "" {
				return
			}
			if m.Kind != tc.kind || m.Actor != "20001" || m.Observed || m.Mentioned != (tc.kind == "group") || m.Text != "" || qq.ID(m.MessageID).ValidMessage() || !strings.HasSuffix(m.ThreadKey, map[string]string{"group": "group:30001", "dm": "dm:20001"}[tc.kind]) {
				t.Fatal(m)
			}
			again, _ := p.Normalize(raw)
			if m.DedupKey == "" || m.DedupKey != again.DedupKey || len(m.Segments) != 1 || m.Segments[0].Type != "poke" {
				t.Fatal(m)
			}
		})
	}
}

func TestExtractPokeIntent(t *testing.T) {
	for _, tc := range []struct {
		in, out string
		poke    bool
	}{
		{"干嘛 [[poke]]", "干嘛", true}, {"[[ POKE ]] 戳回去 [[poke]]", "戳回去", true},
		{"[[poke]] [[sticker:哈哈]]", "[[sticker:哈哈]]", true}, {"[[sticker:哈哈]] [[poke]]", "[[sticker:哈哈]]", true},
		{"好 [[poke", "好", false}, {"好 [[ Poke \n没结束", "好", false}, {"poke 普通词", "poke 普通词", false},
	} {
		text, poke := qq.ExtractPokeIntent(tc.in)
		if text != tc.out || poke != tc.poke {
			t.Fatal(tc, text, poke)
		}
		if strings.Contains(tc.in, "sticker:") {
			clean, query := sticker.ExtractIntent(text)
			if clean != "" || query != "哈哈" {
				t.Fatal(clean, query)
			}
		}
	}
}
