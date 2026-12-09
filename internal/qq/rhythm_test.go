package qq

import (
	"testing"
	"time"
)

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
