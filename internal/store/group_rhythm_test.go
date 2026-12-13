package store

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"lunarvow/internal/qq"
)

func TestWakeHistorySurvivesStoreSnapshotsAndConcurrentGroups(t *testing.T) {
	s := &QQStore{groupWakes: &groupWakeHistory{}}
	snapshot := *s
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			thread := fmt.Sprint(i)
			s.rememberGroupWake(thread, groupWakeStamp{ActionID: "reply-" + thread, CalledAt: time.Now()})
		})
	}
	wg.Wait()
	history := snapshot.wakeHistory()
	history.Lock()
	defer history.Unlock()
	if len(history.stamps) != 20 || history.stamps["7"].ActionID != "reply-7" {
		t.Fatal("snapshot lost per-group stamps", history.stamps)
	}
}

func TestContinuationAndNameWakeHaveIndependentState(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	var empty groupWakeStamp
	t.Run("continuation leaves name opportunity", func(t *testing.T) {
		follow, ok := empty.next("action-1", now, true, false)
		if !ok || follow.ActionID != "action-1" || !follow.CalledAt.IsZero() {
			t.Fatal("continuation consumed name clock", follow, ok)
		}
		called, ok := follow.next("action-1", now.Add(time.Second), false, true)
		if !ok || called.ActionID != follow.ActionID || !called.CalledAt.Equal(now.Add(time.Second)) {
			t.Fatal("continuation blocked name wake", called, ok)
		}
	})
	t.Run("name leaves continuation anchor", func(t *testing.T) {
		called, ok := empty.next("action-1", now, false, true)
		if !ok || called.ActionID != "" || !called.CalledAt.Equal(now) {
			t.Fatal("name consumed action anchor", called, ok)
		}
		follow, ok := called.next("action-1", now.Add(time.Second), true, false)
		if !ok || follow.ActionID != "action-1" || !follow.CalledAt.Equal(now) {
			t.Fatal("name blocked continuation", follow, ok)
		}
		if _, ok := follow.next("action-1", now.Add(2*time.Second), true, false); ok {
			t.Fatal("anchor reused")
		}
		if _, ok := follow.next("action-1", now.Add(59*time.Second), false, true); ok {
			t.Fatal("name frequency lost after continuation")
		}
		if _, ok := follow.next("action-1", now.Add(time.Minute), false, true); !ok {
			t.Fatal("name did not recover at its own deadline")
		}
	})
	t.Run("combined signals consume one condition", func(t *testing.T) {
		stamp, ok := empty.next("action-1", now, true, true)
		if !ok || stamp.ActionID != "action-1" || !stamp.CalledAt.IsZero() {
			t.Fatal("one message consumed both conditions", stamp, ok)
		}
	})
}

func TestExplicitBotVocatives(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"星奈", true}, {"星奈，过来看看", true}, {"星奈 你怎么看", true}, {"星奈你觉得呢", true},
		{"这款怎么样 星奈？", true}, {"星奈呢", true}, {"小星，在吗", true},
		{"星奈刚才真搞笑", false}, {"星奈刚才笑死我了", false}, {"我感觉星奈挺逗的", false},
		{"刚才是星奈说的吗？", false}, {"今天碰到星奈了", false}, {"星奈同学刚走了", false},
	} {
		if got := callsBot(tc.text, "星奈", "小星"); got != tc.want {
			t.Fatalf("%q: %v", tc.text, got)
		}
	}
}

func TestOtherMentionNormalizesHistoricalSegmentIDs(t *testing.T) {
	for _, tc := range []struct {
		id   string
		want bool
	}{
		{"10001", false}, {" 10001 ", false}, {"0010001", false},
		{"all", false}, {" all ", false}, {"", false}, {"not-a-qq", false},
		{" 20002 ", true}, {"0020002", true},
	} {
		seg := qq.Segment{Type: "at", Data: map[string]string{"qq": tc.id, "name": "星奈"}}
		if got := isOtherMention(seg, "10001"); got != tc.want {
			t.Fatalf("%q => OtherMention=%v, want %v", tc.id, got, tc.want)
		}
	}
	if isOtherMention(qq.Segment{Type: "text", Data: map[string]string{"qq": "20002"}}, "10001") {
		t.Fatal("non-at segment became OtherMention")
	}
}
