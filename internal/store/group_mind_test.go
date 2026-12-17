package store

import (
	"context"
	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"testing"
	"time"
)

func TestGroupMindFallbackAndActions(t *testing.T) {
	b := groupBatch{target: "original", decision: model.GroupDecision{Action: "reply_message", Willingness: 66}}
	s := QQStore{JudgeGroup: func(context.Context, string, []string) (model.GroupDecision, error) {
		return model.GroupDecision{}, context.DeadlineExceeded
	}}
	s.directGroup(t.Context(), &b)
	if b.target != "original" || b.decision.Willingness != 66 || b.judged {
		t.Fatal(b)
	}
	if quoteParticipation("chime_in_group", 5, 4, true) || !quoteParticipation("reply_message", 0, 0, true) {
		t.Fatal("quote routing")
	}
	if text, poke, q := participationIntent("sticker_only", "", "多余 [[sticker:吃瓜]]"); text != "" || poke || q != "吃瓜" {
		t.Fatal(text, poke, q)
	}
	if text, poke, q := participationIntent("sticker_only", "补刀 表情意图：偷笑", "笑死"); text != "" || poke || q != "偷笑" {
		t.Fatal(text, poke, q)
	}
	if text, poke, q := participationIntent("sticker_only", "", "笑死"); text != "笑死" || poke || q != "" {
		t.Fatal(text, poke, q)
	}
	if text, poke, _ := participationIntent("poke_and_reply", "", "在呢"); text != "在呢" || !poke {
		t.Fatal(text, poke)
	}
	base := qq.EffectiveThreshold(50, 0, time.Hour, 0)
	if base != 50 || qq.EffectiveThreshold(50, .7, time.Hour, 0) <= base || qq.EffectiveThreshold(50, 0, time.Hour, 2) <= base || qq.EffectiveThreshold(50, 0, time.Second, 0) <= base {
		t.Fatal("social damping")
	}
}
func TestDormantEpisodes(t *testing.T) {
	old := time.Now().Add(-49 * time.Hour)
	for _, tc := range []struct {
		q          string
		sim        float64
		open, want bool
	}{{"下午好", .61, false, false}, {"那台主机", .62, false, true}, {"还记得吗", 0, false, true}, {"机械键盘", 0, false, true}, {"还记得机械键盘", 1, true, false}} {
		if episodeAllowed(AccessScope{opener: tc.open}, tc.q, old, "机械键盘换轴", tc.sim) != tc.want {
			t.Fatal(tc)
		}
	}
	if !episodeAllowed(AccessScope{opener: true}, "", time.Now(), "", 0) {
		t.Fatal("fresh episode")
	}
}
