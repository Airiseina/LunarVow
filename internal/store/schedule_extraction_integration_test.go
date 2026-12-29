//go:build integration

package store

import (
	"strconv"
	"testing"
	"time"

	"lunarvow/internal/memory"
)

func observeDM(t *testing.T, s *QQStore, thread string, seq int, text string) string {
	t.Helper()
	event := batchEvent(t, s, thread, seq, "20001", "qq_message", strconv.Itoa(seq), "", nil)
	batch2Exec(t, s, `UPDATE qq_messages SET text_body=$2,memory_eligible=true,sender_is_friend=true WHERE event_id=$1`, event, text)
	ctx := t.Context()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	a := AccessScope{Source: s.SourceID, Thread: thread, Actor: "20001", Kind: "dm"}
	if err = s.observeMemory(ctx, tx, a, event, text); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return event
}

func claimDM(t *testing.T, s *QQStore, event string) *Extraction {
	t.Helper()
	x, err := s.ClaimExtraction(t.Context(), "fixture")
	if err != nil || x == nil || x.Event != event {
		t.Fatalf("missing semantic extraction for %s: %v", event, err)
	}
	return x
}

func TestScheduleConfirmationAfterCommit(t *testing.T) {
	s := profileAssetDB(t)
	s.Memory.ClassifyConversations = true
	thread := batchThread(t, s, "dm")
	ctx := t.Context()
	batch2Exec(t, s, `INSERT INTO qq_relations(source_id,actor_id,score) VALUES($1,'20001',85)`, s.SourceID)
	batch2Exec(t, s, `UPDATE schedule_config SET reminder_pending_limit=1`)
	now := time.Now().Truncate(time.Second)
	propose := func(seq int) *Extraction {
		t.Helper()
		x := claimDM(t, s, observeDM(t, s, thread, seq, "提醒我喝水"))
		x.Decision = memory.Decision{Action: "none", Schedules: []memory.Schedule{
			{Kind: "reminder", Target: "dm", FireAt: now.Add(-time.Hour), Summary: "过期"},
			{Kind: "reminder", Target: "group", FireAt: now.Add(time.Hour), Summary: "跨会话"},
			{Kind: "reminder", Target: "dm", FireAt: now.Add(3 * time.Hour), Summary: "超额"},
			{Kind: "reminder", Target: "dm", FireAt: now.Add(2 * time.Hour), Summary: "喝水"},
		}}
		return x
	}
	complete := func(x *Extraction, want int) {
		t.Helper()
		if err := s.CompleteExtraction(ctx, x, true, nil); err != nil || len(x.CommittedSchedules) != want {
			t.Fatal("committed count", len(x.CommittedSchedules), err)
		}
	}
	x := propose(1)
	complete(x, 1)
	row := x.CommittedSchedules[0]
	if row.ID == 0 || row.Summary != "喝水" || !row.FireAt.Equal(now.Add(2*time.Hour)) || batch2Count(t, s, `SELECT count(*) FROM bot_schedules WHERE state='cancelled' AND skip_reason='pending_limit'`) != 1 {
		t.Fatal(row)
	}
	complete(x, 0) // the same (now stale) lease cannot report another commit
	x = propose(2)
	x.Decision.Schedules[3].FireAt = now.Add(time.Hour)
	complete(x, 0)
	if batch2Count(t, s, `SELECT count(*) FROM bot_schedules WHERE state='pending' AND id=$1`, row.ID) != 1 {
		t.Fatal("new proposal cancelled a previously confirmed reminder")
	}
	x = propose(3)
	x.Decision.Schedules = x.Decision.Schedules[:2]
	complete(x, 0)
	x = propose(4)
	batch2Exec(t, s, `UPDATE qq_relations SET score=59`)
	complete(x, 0)
	if batch2Count(t, s, `SELECT count(*) FROM bot_schedules WHERE origin_event_id=$1`, x.Event) != 0 {
		t.Fatal("ineligible event scheduled")
	}
	batch2Exec(t, s, `UPDATE qq_relations SET score=85`)
	x = propose(5)
	x.Decision.CancelScheduleIDs = []int64{row.ID}
	complete(x, 1)
	if batch2Count(t, s, `SELECT count(*) FROM bot_schedules WHERE id=$1 AND state='cancelled' AND skip_reason='creator_cancelled'`, row.ID) != 1 {
		t.Fatal("cancellation did not free the quota")
	}
}
