package qq

import (
	"strings"
	"testing"
	"time"
)

func TestGroupReplayAtThreshold50(t *testing.T) {
	base := GroupCandidate{Friend: true, FriendScore: 85, Substantial: true, SinceBot: time.Hour}
	for _, tc := range []struct {
		name   string
		change func(*GroupCandidate)
		want   bool
	}{
		{"哈哈笑死", func(c *GroupCandidate) { c.Water = true }, false},
		{"确实如此", func(c *GroupCandidate) { c.Water = true }, false},
		{"我也觉得", func(c *GroupCandidate) { c.Water = true }, false},
		{"熟人分享近况", func(c *GroupCandidate) {}, true},
		{"这主板怎么选？", func(c *GroupCandidate) { c.Question = true }, true},
		{"新番更新了", func(c *GroupCandidate) { c.Interest = true }, true},
		{"接着上个话题", func(c *GroupCandidate) { c.SameTopic = true }, true},
		{"那换成16G呢", func(c *GroupCandidate) { c.BotFollowUp = true; c.SinceBot = time.Second; c.RecentReplies = 1 }, true},
		{"引用Bot", func(c *GroupCandidate) { c.QuotedBot = true; c.SinceBot = time.Second; c.RecentReplies = 2 }, true},
		{"星奈，快看这个", func(c *GroupCandidate) { c.CalledBot = true; c.SinceBot = time.Second }, true},
		{"星奈，今天好累啊", func(c *GroupCandidate) { c.CalledBot = true; c.SinceBot = 20 * time.Second }, true},
		{"非好友喊名问报错", func(c *GroupCandidate) {
			c.Friend = false
			c.CalledBot = true
			c.Question = true
			c.SinceBot = time.Second
		}, true},
		{"非好友喊名非问句", func(c *GroupCandidate) { c.Friend = false; c.CalledBot = true; c.SinceBot = time.Second }, true},
		{"喊名但@别人", func(c *GroupCandidate) { c.CalledBot = true; c.Question = true; c.OtherMention = true }, false},
		{"喊名但引用别人", func(c *GroupCandidate) { c.CalledBot = true; c.OtherReply = true }, false},
		{"喊名但复读", func(c *GroupCandidate) { c.CalledBot = true; c.Water = true }, false},
		{"@别人提问", func(c *GroupCandidate) { c.Question = true; c.SameTopic = true; c.OtherMention = true }, false},
		{"引用别人提问", func(c *GroupCandidate) { c.Question = true; c.OtherReply = true }, false},
		{"二人交替", func(c *GroupCandidate) { c.Question = true; c.TwoPartyChatter = true }, false},
		{"已有回答", func(c *GroupCandidate) { c.Question = true; c.Answered = true }, false},
		{"复读", func(c *GroupCandidate) { c.SameTopic = true; c.Water = true }, false},
		{"连回两轮", func(c *GroupCandidate) { c.RecentReplies = 2; c.Question = true }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := base
			tc.change(&c)
			score, detail := ScoreGroupCandidate(c)
			if (score >= 50) != tc.want {
				t.Fatal(score, detail)
			}
		})
	}
	for _, age := range []time.Duration{time.Second, 20 * time.Second, 45 * time.Second, time.Hour} {
		c := base
		c.BotFollowUp = true
		c.SinceBot = age
		score, detail := ScoreGroupCandidate(c)
		if score != 63 || strings.Contains(detail, "近期发言") || strings.Contains(detail, "刚刚发言") {
			t.Fatal(score, detail)
		}
		c.BotFollowUp = false
		c.CalledBot = true
		score, detail = ScoreGroupCandidate(c)
		if score != 68 || strings.Contains(detail, "近期发言") || strings.Contains(detail, "刚刚发言") {
			t.Fatal("called bot lost direct-address protection", score, detail)
		}
	}
}

func TestOtherMentionUsesOneStrongPointToPointPenalty(t *testing.T) {
	base := GroupCandidate{Friend: true, FriendScore: 85, Substantial: true, SinceBot: time.Hour}
	plain, _ := ScoreGroupCandidate(base)
	base.OtherMention = true
	mentioned, _ := ScoreGroupCandidate(base)
	base.OtherReply = true
	both, _ := ScoreGroupCandidate(base)
	if mentioned != plain-60 || both != mentioned || mentioned >= 40 {
		t.Fatal("@peer escaped suppression or quote was double-counted", plain, mentioned, both)
	}
}

func TestSocialCandidatePenalties(t *testing.T) {
	base := GroupCandidate{Substantial: true, SinceBot: time.Hour}
	score, _ := ScoreGroupCandidate(base)
	for _, tc := range []struct {
		reply, chatter bool
		penalty        int
	}{{true, false, 35}, {false, true, 20}, {true, true, 55}} {
		c := base
		c.OtherReply = tc.reply
		c.TwoPartyChatter = tc.chatter
		got, _ := ScoreGroupCandidate(c)
		if got != score-tc.penalty {
			t.Fatal(got, score, tc)
		}
	}
	for _, tc := range []struct {
		actors []string
		want   bool
	}{{[]string{"a", "b", "a"}, true}, {[]string{"a", "b", "c"}, false}, {[]string{"a", "a", "b"}, false}, {[]string{"a", "", "a"}, false}, {[]string{"a", "b"}, false}} {
		if TwoPartyChatter(tc.actors) != tc.want {
			t.Fatal(tc)
		}
	}
}
