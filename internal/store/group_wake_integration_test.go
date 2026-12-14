//go:build integration

package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"lunarvow/internal/qq"
)

func coolingGroup(t *testing.T) (*QQStore, qq.Policy, string, string, chan struct{}) {
	t.Helper()
	s := profileAssetDB(t)
	s.Account = "10001"
	p := qq.NewPolicy(s.Account, nil)
	ctx := t.Context()
	if ok, err := s.AcceptChat(ctx, anchorMessage(t, p, 1, "20001", "主板内存怎么选", "", s.Account), p, ChatIngress{Roster: qq.GroupRoster{SenderIsFriend: true}}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	turn, err := s.ClaimTurn(ctx, "wake-test")
	if err != nil || turn == nil {
		t.Fatal(turn, err)
	}
	if err = s.FinishTurn(ctx, turn, "先看看主板支持哪种内存", "", p); err != nil {
		t.Fatal(err)
	}
	d, err := s.Claim(ctx, "wake-send", p)
	if err != nil || d == nil {
		t.Fatal(d, err)
	}
	if err = s.Finish(ctx, d.ActionID, d.Fence, "confirmed", "receipt", "90001"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Pool.Exec(ctx, `UPDATE rsi_deliveries SET confirmed_at=now()-interval '10 seconds' WHERE action_id=$1`, d.ActionID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Pool.Exec(ctx, `UPDATE qq_group_activity SET score=85,active_until=NULL,next_check_at=now()+interval '1 hour',checked_through=1 WHERE thread_id=$1`, turn.Thread); err != nil {
		t.Fatal(err)
	}
	wake := make(chan struct{}, 1)
	s.OnGroupWake = func() {
		// A separate connection must see the committed window before notification.
		var visible bool
		read, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		if err := s.Pool.QueryRow(read, `SELECT active_until>now() AND next_check_at<=now() FROM qq_group_activity WHERE thread_id=$1`, turn.Thread).Scan(&visible); err != nil || !visible {
			t.Errorf("wake before commit: %v %v", visible, err)
		}
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	return s, p, turn.Thread, d.ActionID, wake
}

func acceptWakeMessage(t *testing.T, s *QQStore, p qq.Policy, id int, actor, body, quote string, at ...string) string {
	t.Helper()
	m := anchorMessage(t, p, id, actor, body, quote, at...)
	if !m.Observed {
		t.Fatal("test message unexpectedly direct")
	}
	if ok, err := s.AcceptChat(t.Context(), m, p, ChatIngress{BotName: "小星", Roster: qq.GroupRoster{SenderIsFriend: true}}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	var event string
	if err := s.Pool.QueryRow(t.Context(), `SELECT id::text FROM events WHERE source_id=$1 AND dedup_key=$2`, s.SourceID, m.DedupKey).Scan(&event); err != nil {
		t.Fatal(err)
	}
	return event
}

func assertWake(t *testing.T, wake <-chan struct{}, want bool) {
	t.Helper()
	select {
	case <-wake:
		if !want {
			t.Fatal("unexpected cooling wake")
		}
	default:
		if want {
			t.Fatal("missing cooling wake")
		}
	}
}

func TestAcceptWithoutChatIngressDoesNotPanic(t *testing.T) {
	s, p, thread, _, wake := coolingGroup(t)
	m := anchorMessage(t, p, 2, "20001", "星奈，快看这个", "")
	// Accept deliberately disables ordinary chat. Preserve that existing gate
	// while exercising the nil ChatIngress entry point on a familiar group.
	if ok, err := s.Accept(t.Context(), m, p); err != nil || ok {
		t.Fatal("chat-disabled ingress changed", ok, err)
	}
	assertWake(t, wake, false)
	var queued, filtered int
	if err := s.Pool.QueryRow(t.Context(), `SELECT
 (SELECT count(*) FROM qq_group_queue WHERE thread_id=$1),
 (SELECT count FROM qq_filter_counts WHERE source_id=$2 AND reason='chat_disabled')`, thread, s.SourceID).Scan(&queued, &filtered); err != nil || queued != 0 || filtered != 1 {
		t.Fatal("nil ingress bypassed its existing admission gate", queued, filtered, err)
	}
}

func TestExplicitBotQuoteActivatesIndependentlyOfCoolingRules(t *testing.T) {
	for _, mode := range []string{"expired", "takeover", "used-anchor", "second-speaker"} {
		t.Run(mode, func(t *testing.T) {
			s, p, thread, action, wake := coolingGroup(t)
			if _, err := s.Pool.Exec(t.Context(), `UPDATE group_rhythm_config SET active_at_60_sec=240,active_at_100_sec=240`); err != nil {
				t.Fatal(err)
			}
			reset := func() {
				t.Helper()
				if _, err := s.Pool.Exec(t.Context(), `UPDATE qq_group_activity SET active_until=NULL,next_check_at=now()+interval '1 hour' WHERE thread_id=$1`, thread); err != nil {
					t.Fatal(err)
				}
			}
			switch mode {
			case "expired":
				if _, err := s.Pool.Exec(t.Context(), `UPDATE rsi_deliveries SET confirmed_at=now()-interval '4 minutes' WHERE action_id=$1`, action); err != nil {
					t.Fatal(err)
				}
			case "takeover":
				for i, body := range []string{"weather sunny today", "football team won"} {
					event := acceptWakeMessage(t, s, p, 2+i, fmt.Sprint(20002+i), body, "")
					if _, err := s.Pool.Exec(t.Context(), `UPDATE qq_topic_members SET topic_id=event_id WHERE event_id=$1`, event); err != nil {
						t.Fatal(err)
					}
				}
			case "used-anchor":
				acceptWakeMessage(t, s, p, 2, "20001", "那主板用16G呢", "")
				assertWake(t, wake, true)
				reset()
			case "second-speaker":
				acceptWakeMessage(t, s, p, 2, "20002", "引用再问一下", "90001")
				assertWake(t, wake, false)
				reset()
			}
			event := acceptWakeMessage(t, s, p, 8, "20003", "引用这条继续问", "90001")
			assertWake(t, wake, false)
			var pending, queued bool
			var quoted string
			var remaining float64
			if err := s.Pool.QueryRow(t.Context(), `SELECT e.chat_pending,EXISTS(SELECT FROM qq_group_queue WHERE event_id=e.id),m.quoted_action_id::text,
 extract(epoch FROM(g.active_until-now()))::float8 FROM events e JOIN qq_topic_members m ON m.event_id=e.id JOIN qq_group_activity g ON g.thread_id=e.thread_id WHERE e.id=$1`, event).Scan(&pending, &queued, &quoted, &remaining); err != nil {
				t.Fatal(err)
			}
			if !pending || queued || quoted != action || remaining <= 90 || remaining > 240 {
				t.Fatal("verified bot quote must dispatch directly and activate the full window", pending, queued, quoted, remaining)
			}
		})
	}
}

func TestCoolingContinuationAndNameDoNotConsumeEachOther(t *testing.T) {
	for _, first := range []string{"continuation", "name"} {
		t.Run(first, func(t *testing.T) {
			s, p, thread, action, wake := coolingGroup(t)
			reset := func() {
				t.Helper()
				if _, err := s.Pool.Exec(t.Context(), `UPDATE qq_group_activity SET active_until=NULL,next_check_at=now()+interval '1 hour' WHERE thread_id=$1`, thread); err != nil {
					t.Fatal(err)
				}
			}
			if first == "continuation" {
				acceptWakeMessage(t, s, p, 2, "20001", "那主板用16G呢", "")
				assertWake(t, wake, true)
				reset()
				acceptWakeMessage(t, s, p, 3, "20002", "星奈，快看这个", "")
			} else {
				acceptWakeMessage(t, s, p, 2, "20002", "星奈，快看这个", "")
				assertWake(t, wake, true)
				reset()
				acceptWakeMessage(t, s, p, 3, "20001", "那主板用16G呢", "")
			}
			assertWake(t, wake, true)
			history := s.wakeHistory()
			history.Lock()
			stamp := history.stamps[thread]
			history.Unlock()
			if stamp.ActionID != action || stamp.CalledAt.IsZero() {
				t.Fatal("conditions lost independent history", stamp)
			}
		})
	}
}

func TestInspectionSelectsExplicitNameCallsAtThreshold50(t *testing.T) {
	for _, tc := range []struct {
		body                                   string
		friend, otherMention, otherReply, want bool
	}{
		{body: "星奈，快看这个", friend: true, want: true},
		{body: "星奈，今天好累啊", friend: true, want: true},
		{body: "星奈，救命这个报错怎么修", want: true},
		{body: "星奈，快看这个", friend: true, otherMention: true},
		{body: "星奈，快看这个", friend: true, otherReply: true},
	} {
		t.Run(fmt.Sprintf("%s/friend=%v/peer-at=%v/peer-reply=%v", tc.body, tc.friend, tc.otherMention, tc.otherReply), func(t *testing.T) {
			s, p, thread, _, wake := coolingGroup(t)
			// Include another person's source message to test explicit peer quoting.
			if tc.otherReply {
				acceptWakeMessage(t, s, p, 2, "20003", "先说个别的话题", "")
			}
			m := anchorMessage(t, p, 3, "20002", tc.body, "")
			if tc.otherMention {
				m = anchorMessage(t, p, 3, "20002", tc.body, "", "20003")
			}
			if tc.otherReply {
				m = anchorMessage(t, p, 3, "20002", tc.body, "2")
			}
			if tc.friend {
				if _, err := s.Pool.Exec(t.Context(), `INSERT INTO qq_relations(source_id,actor_id,score) VALUES($1,'20002',85) ON CONFLICT(source_id,actor_id) DO UPDATE SET score=85`, s.SourceID); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.AcceptChat(t.Context(), m, p, ChatIngress{Roster: qq.GroupRoster{SenderIsFriend: tc.friend}}); err != nil {
				t.Fatal(err)
			}
			assertWake(t, wake, tc.want)
			if _, err := s.Pool.Exec(t.Context(), `UPDATE events SET received_at=now()-interval '4 seconds' WHERE thread_id=$1 AND seq>1`, thread); err != nil {
				t.Fatal(err)
			}
			if err := s.ScheduleParticipation(t.Context(), p, !tc.want); err != nil {
				t.Fatal(err)
			}
			var selected bool
			var score int
			if err := s.Pool.QueryRow(t.Context(), `SELECT e.chat_pending,coalesce(e.qq_participation_score,0) FROM events e WHERE e.source_id=$1 AND e.dedup_key=$2`, s.SourceID, m.DedupKey).Scan(&selected, &score); err != nil {
				t.Fatal(err)
			}
			if selected != tc.want || tc.want && score < 50 {
				t.Fatal("name call lost in inspection", selected, score)
			}
		})
	}
}

func TestCoolingContinuationStaysQueuedAndUsesAnchorOnce(t *testing.T) {
	s, p, thread, _, wake := coolingGroup(t)
	event := acceptWakeMessage(t, s, p, 2, "20001", "那16G够不够呢", "")
	assertWake(t, wake, true)
	var pending, queued bool
	var remaining float64
	if err := s.Pool.QueryRow(t.Context(), `SELECT e.chat_pending,EXISTS(SELECT FROM qq_group_queue WHERE event_id=e.id),extract(epoch FROM(g.active_until-now()))::float8
 FROM events e JOIN qq_group_activity g ON g.thread_id=e.thread_id WHERE e.id=$1`, event).Scan(&pending, &queued, &remaining); err != nil {
		t.Fatal(err)
	}
	if pending || !queued || remaining <= 0 || remaining > 90 {
		t.Fatal("85-score continuation escaped queue/short window", pending, queued, remaining)
	}
	if err := s.ScheduleParticipation(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if err := s.Pool.QueryRow(t.Context(), `SELECT chat_pending FROM events WHERE id=$1`, event).Scan(&pending); err != nil || pending {
		t.Fatal("debounce skipped", pending, err)
	}
	if _, err := s.Pool.Exec(t.Context(), `UPDATE qq_group_activity SET active_until=NULL,next_check_at=now()+interval '1 hour' WHERE thread_id=$1`, thread); err != nil {
		t.Fatal(err)
	}
	acceptWakeMessage(t, s, p, 3, "20001", "再确认一下16G", "")
	assertWake(t, wake, false)
}

func TestCoolingContinuationRejectsPeerConversationAndReferences(t *testing.T) {
	for _, mode := range []string{"takeover", "other-at", "other-quote", "anonymous", "expired"} {
		t.Run(mode, func(t *testing.T) {
			s, p, thread, action, wake := coolingGroup(t)
			if mode == "takeover" || mode == "other-quote" {
				for i, body := range []string{"weather today sunny", "football team wins", "weather tomorrow rain"} {
					id := acceptWakeMessage(t, s, p, 2+i, fmt.Sprint(20002+i%2), body, "")
					if _, err := s.Pool.Exec(t.Context(), `UPDATE qq_topic_members SET topic_id=event_id WHERE event_id=$1`, id); err != nil {
						t.Fatal(err)
					}
				}
			}
			if mode == "expired" {
				if _, err := s.Pool.Exec(t.Context(), `UPDATE rsi_deliveries SET confirmed_at=now()-interval '4 minutes' WHERE action_id=$1`, action); err != nil {
					t.Fatal(err)
				}
			}
			switch mode {
			case "other-at":
				acceptWakeMessage(t, s, p, 8, "20001", "星奈，你看16G够不够", "", "0020002")
			case "other-quote":
				acceptWakeMessage(t, s, p, 8, "20001", "星奈，这个呢", "2")
			case "anonymous":
				m := anchorMessage(t, p, 8, "20001", "星奈，看看这个", "")
				m.Anonymous = true
				if _, err := s.AcceptChat(t.Context(), m, p, ChatIngress{}); err != nil {
					t.Fatal(err)
				}
			default:
				acceptWakeMessage(t, s, p, 8, "20001", "那16G呢", "")
			}
			assertWake(t, wake, false)
			var cooling bool
			if err := s.Pool.QueryRow(t.Context(), `SELECT active_until IS NULL AND next_check_at>now() FROM qq_group_activity WHERE thread_id=$1`, thread).Scan(&cooling); err != nil || !cooling {
				t.Fatal(cooling, err)
			}
		})
	}
}

func TestCoolingSameTopicFromAnotherSpeakerAndActiveWindow(t *testing.T) {
	s, p, thread, action, wake := coolingGroup(t)
	event := acceptWakeMessage(t, s, p, 2, "20002", "完全另起一段", "")
	assertWake(t, wake, false)
	if _, err := s.Pool.Exec(t.Context(), `UPDATE qq_topic_members SET topic_id=(SELECT tm.topic_id FROM actions a JOIN qq_topic_members tm ON tm.event_id=a.event_id WHERE a.id=$2) WHERE event_id=$1`, event, action); err != nil {
		t.Fatal(err)
	}
	// Use a quote to our own earlier event to retain that same topic at ingress.
	acceptWakeMessage(t, s, p, 3, "20002", "继续这个话题", "2")
	assertWake(t, wake, true)
	var before, after time.Time
	if err := s.Pool.QueryRow(t.Context(), `SELECT active_until FROM qq_group_activity WHERE thread_id=$1`, thread).Scan(&before); err != nil {
		t.Fatal(err)
	}
	acceptWakeMessage(t, s, p, 4, "20003", "星奈，在吗", "")
	assertWake(t, wake, false)
	if err := s.Pool.QueryRow(t.Context(), `SELECT active_until FROM qq_group_activity WHERE thread_id=$1`, thread).Scan(&after); err != nil || !after.Equal(before) {
		t.Fatal("existing window changed", before, after, err)
	}
}

func TestCoolingWakeHonorsShortConfiguredWindow(t *testing.T) {
	s, p, thread, _, wake := coolingGroup(t)
	if _, err := s.Pool.Exec(t.Context(), `UPDATE group_rhythm_config SET active_at_60_sec=10,active_at_100_sec=10`); err != nil {
		t.Fatal(err)
	}
	acceptWakeMessage(t, s, p, 2, "20001", "那16G呢", "")
	assertWake(t, wake, true)
	var seconds float64
	if err := s.Pool.QueryRow(t.Context(), `SELECT extract(epoch FROM(active_until-now()))::float8 FROM qq_group_activity WHERE thread_id=$1`, thread).Scan(&seconds); err != nil || seconds <= 0 || seconds > 10 {
		t.Fatal(seconds, err)
	}
}

func TestCoolingNameWakeAndFrequency(t *testing.T) {
	for _, tc := range []struct {
		body string
		want bool
	}{
		{"星奈，帮我看看", true}, {"星奈你在吗", true}, {"这个怎么样 星奈？", true}, {"小星，在吗", true},
		{"星奈刚才真搞笑", false}, {"我感觉星奈挺逗的", false},
	} {
		t.Run(tc.body, func(t *testing.T) {
			s, p, thread, _, wake := coolingGroup(t)
			acceptWakeMessage(t, s, p, 2, "20002", tc.body, "")
			assertWake(t, wake, tc.want)
			if !tc.want {
				return
			}
			if _, err := s.Pool.Exec(t.Context(), `UPDATE qq_group_activity SET active_until=NULL,next_check_at=now()+interval '1 hour' WHERE thread_id=$1`, thread); err != nil {
				t.Fatal(err)
			}
			acceptWakeMessage(t, s, p, 3, "20003", "星奈，在吗", "")
			assertWake(t, wake, false)
			last := s.wakeHistory().stamps[thread]
			last.CalledAt = last.CalledAt.Add(-time.Minute)
			s.rememberGroupWake(thread, last)
			acceptWakeMessage(t, s, p, 4, "20003", "星奈，在吗", "")
			assertWake(t, wake, true)
		})
	}
}

func TestInspectionRechecksContinuationAfterDebounce(t *testing.T) {
	for _, takeover := range []bool{false, true} {
		t.Run(fmt.Sprint(takeover), func(t *testing.T) {
			s, p, thread, _, wake := coolingGroup(t)
			if _, err := s.Pool.Exec(t.Context(), `UPDATE qq_relations SET score=85 WHERE source_id=$1 AND actor_id='20001'`, s.SourceID); err != nil {
				t.Fatal(err)
			}
			event := acceptWakeMessage(t, s, p, 2, "20001", "那主板用16G够不够呢", "")
			assertWake(t, wake, true)
			if takeover {
				for i, body := range []string{"weather sunny today", "football team won"} {
					peer := acceptWakeMessage(t, s, p, 3+i, fmt.Sprint(20002+i), body, "")
					if _, err := s.Pool.Exec(t.Context(), `UPDATE qq_topic_members SET topic_id=event_id WHERE event_id=$1`, peer); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := s.Pool.Exec(t.Context(), `UPDATE events SET received_at=now()-interval '4 seconds' WHERE thread_id=$1 AND seq>1`, thread); err != nil {
				t.Fatal(err)
			}
			if err := s.ScheduleParticipation(t.Context(), p); err != nil {
				t.Fatal(err)
			}
			var selected bool
			if err := s.Pool.QueryRow(t.Context(), `SELECT chat_pending FROM events WHERE id=$1`, event).Scan(&selected); err != nil {
				t.Fatal(err)
			}
			if selected == takeover {
				t.Fatal("follow-up scoring ignored takeover state", selected, takeover)
			}
		})
	}
}

func TestDirectAtNeverReentersGroupInspection(t *testing.T) {
	s, p, thread, _, _ := coolingGroup(t)
	m := anchorMessage(t, p, 2, "20001", "再问一个主板问题", "", s.Account)
	if _, err := s.AcceptChat(t.Context(), m, p, ChatIngress{}); err != nil {
		t.Fatal(err)
	}
	turn, err := s.ClaimTurn(t.Context(), "direct-at")
	if err != nil || turn == nil {
		t.Fatal(turn, err)
	}
	if err = s.FinishTurn(t.Context(), turn, "好 你说", "", p); err != nil {
		t.Fatal(err)
	}
	d, err := s.Claim(t.Context(), "direct-send", p)
	if err != nil || d == nil {
		t.Fatal(d, err)
	}
	if err = s.Finish(t.Context(), d.ActionID, d.Fence, "confirmed", "receipt", "90002"); err != nil {
		t.Fatal(err)
	}
	if err = s.ScheduleParticipation(t.Context(), p, true); err != nil {
		t.Fatal(err)
	}
	var queued, pending int
	if err = s.Pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM qq_group_queue WHERE thread_id=$1),(SELECT count(*) FROM events WHERE thread_id=$1 AND chat_pending)`, thread).Scan(&queued, &pending); err != nil || queued != 0 || pending != 0 {
		t.Fatal("direct @ selected twice", queued, pending, err)
	}
}
