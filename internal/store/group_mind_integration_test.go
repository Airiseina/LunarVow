//go:build integration

package store

import (
	"context"
	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"strings"
	"testing"
	"time"
)

func TestMindCommittedBeforeJudgment(t *testing.T) {
	s := profileAssetDB(t)
	thread := openingGroup(t, s)
	ctx := t.Context()
	p := qq.NewPolicy(s.Account, nil)
	id := acceptWakeMessage(t, s, p, 2, "20002", "新出的键盘配色不错", "")
	if _, err := s.Pool.Exec(ctx, `UPDATE events SET received_at=now()-interval '10 seconds' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE qq_group_activity SET last_proactive_reply_at=now()-interval '4 minutes' WHERE thread_id=$1`, thread); err != nil {
		t.Fatal(err)
	}
	s.JudgeGroup = func(call context.Context, scene string, images []string) (model.GroupDecision, error) {
		var through int
		err := s.Pool.QueryRow(call, `SELECT checked_through FROM qq_group_activity WHERE thread_id=$1 FOR UPDATE NOWAIT`, thread).Scan(&through)
		if err != nil || through != 2 || !strings.Contains(scene, "候选") {
			t.Errorf("claim not committed: %d %v %s", through, err, scene)
		}
		return model.GroupDecision{Action: "chime_in_group", Target: 1, Willingness: 95, Watch: "等实物"}, nil
	}
	if err := s.ScheduleParticipation(ctx, p, true); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := s.Pool.QueryRow(ctx, `SELECT chat_pending AND qq_participation_action='chime_in_group' AND watch_note='等实物' AND ignored_streak=1 FROM events e JOIN qq_group_activity g ON g.thread_id=e.thread_id WHERE e.id=$1`, id).Scan(&ok); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func TestOpeningCareWindows(t *testing.T) {
	s := profileAssetDB(t)
	thread := openingGroup(t, s)
	ctx := t.Context()
	if _, err := s.Pool.Exec(ctx, `INSERT INTO user_memories(source_id,thread_id,subject,fact_key,body,visibility,visibility_level,external_allowed,admin_curated,revision,valid_from)
 SELECT $1,$2,'20001',k,k,'GROUP_ONLY','chat_shareable',true,true,1,now()-age FROM (VALUES ('新',interval '23 hours'),('旧',interval '25 hours')) x(k,age)`, s.SourceID, thread); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		var got string
		if err := s.Pool.QueryRow(ctx, `SELECT coalesce(string_agg(fact_key,''),'') `+freshGroupCare, s.SourceID, thread).Scan(&got); err != nil || got != want {
			t.Fatal(got, err)
		}
	}
	check("新")
	if group, why, err := s.ScheduleGroupOpen(ctx, qq.NewPolicy(s.Account, nil), time.Now(), true, "30001"); err != nil || group == "" {
		t.Fatal(group, why, err)
	}
	p := qq.NewPolicy(s.Account, nil)
	turn, err := s.ClaimTurn(ctx, "care-test", true)
	if err != nil || turn == nil {
		t.Fatal(turn, err)
	}
	if err = s.FinishTurn(ctx, turn, "这次配色不错", "", p); err != nil {
		t.Fatal(err)
	}
	delivery, err := s.Claim(ctx, "care-test", p)
	if err != nil || delivery == nil {
		t.Fatal(delivery, err)
	}
	check("新")
	if err = s.Finish(ctx, delivery.ActionID, delivery.Fence, "confirmed", "receipt", "90008"); err != nil {
		t.Fatal(err)
	}
	check("")
	if _, err = s.Pool.Exec(ctx, `UPDATE proactive_memory_mentions SET mentioned_at=now()-interval '71 hours'`); err != nil {
		t.Fatal(err)
	}
	check("")
	if _, err := s.Pool.Exec(ctx, `UPDATE proactive_memory_mentions SET mentioned_at=now()-interval '73 hours'`); err != nil {
		t.Fatal(err)
	}
	check("新")
}

func TestDMHistoryWindows(t *testing.T) {
	s := profileAssetDB(t)
	thread := batchThread(t, s, "dm")
	ctx := t.Context()
	if _, err := s.Pool.Exec(ctx, `INSERT INTO qq_relations(source_id,actor_id,score) VALUES($1,'20001',90)`, s.SourceID); err != nil {
		t.Fatal(err)
	}
	var event string
	for i, h := range []int{30, 10, 1, 0} {
		event = batchEvent(t, s, thread, i+1, "20001", "qq_message", string(rune('1'+i)), "", nil)
		if _, err := s.Pool.Exec(ctx, `UPDATE events SET received_at=now()-$2*interval '1 hour' WHERE id=$1`, event, h); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Pool.Exec(ctx, `UPDATE qq_messages SET text_body='消息'||$2::text,memory_eligible=true,sender_is_friend=true WHERE event_id=$1`, event, string(rune('1'+i))); err != nil {
			t.Fatal(err)
		}
	}
	tr := &Turn{Thread: thread, Event: event, Watermark: 4, received: time.Now(), Message: qq.Message{Kind: "dm", Actor: "20001"}}
	w, err := s.readChatHistory(ctx, tr, 0)
	if err != nil || len(w.messages) != 2 {
		t.Fatal(w.messages, err)
	}
	if _, err = s.Pool.Exec(ctx, `UPDATE qq_messages SET reply_to_message_id='1' WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	w, err = s.readChatHistory(ctx, tr, 0)
	if err != nil || len(w.messages) != 3 || !strings.Contains(w.messages[0].Text, "消息1") {
		t.Fatal(w.messages, err)
	}
	tr.Proactive = true
	tr.EventKind = "qq_dm_open"
	tr.Event = batchEvent(t, s, thread, 5, "20001", "qq_dm_open", "", "", nil)
	tr.Watermark = 5
	w, err = s.readChatHistory(ctx, tr, 0)
	if err != nil || len(w.messages) != 3 {
		t.Fatal(w.messages, err)
	}
	for _, m := range w.messages {
		if m.Kind != "context" || strings.Contains(m.Text, "消息1") {
			t.Fatal(m)
		}
	}
}

func TestMindAdaptiveBurstAndImages(t *testing.T) {
	s := profileAssetDB(t)
	thread := openingGroup(t, s)
	ctx := t.Context()
	p := qq.NewPolicy(s.Account, nil)
	id := acceptWakeMessage(t, s, p, 2, "20002", "这张图好怪", "")
	if _, err := s.Pool.Exec(ctx, `UPDATE qq_messages SET segments='[{"type":"image","data":{"url":"https://multimedia.nt.qq.com/cat"}}]' WHERE event_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	acceptWakeMessage(t, s, p, 3, "20003", "怎么回事", "")
	calls := 0
	s.GroupImage = func(context.Context, qq.Segment) (string, error) { return "data:image/png;base64,AAAA", nil }
	s.JudgeGroup = func(call context.Context, scene string, images []string) (model.GroupDecision, error) {
		calls++
		if len(images) != 1 || !strings.Contains(scene, "图1") {
			t.Errorf("missing image in %s", scene)
		}
		return model.GroupDecision{Action: "stay_silent", Watch: "等解释"}, nil
	}
	if err := s.ScheduleParticipation(ctx, p, true); err != nil || calls != 0 {
		t.Fatal(calls, err)
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE events SET received_at=now()-interval '9 seconds' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if err := s.ScheduleParticipation(ctx, p, true); err != nil || calls != 1 {
		t.Fatal(calls, err)
	}
	var ok bool
	if err := s.Pool.QueryRow(ctx, `SELECT checked_through=3 AND suppressed_count=1 AND watch_note='等解释' AND NOT EXISTS(SELECT FROM qq_group_queue WHERE thread_id=$1) FROM qq_group_activity WHERE thread_id=$1`, thread).Scan(&ok); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := s.ScheduleParticipation(ctx, p, true); err != nil || calls != 1 {
		t.Fatal(calls, err)
	}
}
