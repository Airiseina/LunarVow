package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/calendar"
	"lunarvow/internal/memory"
)

func (s *QQStore) saveExtractedSchedules(ctx context.Context, tx pgx.Tx, x *Extraction) ([]memory.PendingSchedule, error) {
	if x.BindingID != "" || (x.Scope.Kind != "dm" && x.Scope.Kind != "group") {
		return nil, nil
	}
	// Cancellation is scoped to the speaker's own schedules in this conversation, including after affinity drops.
	if len(x.Decision.CancelScheduleIDs) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE bot_schedules SET state='cancelled',skip_reason='creator_cancelled',updated_at=now() WHERE source_id=$1 AND creator_actor_id=$2 AND thread_id=$3 AND state IN ('pending','firing') AND id=ANY($4::bigint[])`, s.SourceID, x.Scope.Actor, x.Scope.Thread, x.Decision.CancelScheduleIDs); err != nil {
			return nil, err
		}
	}
	if x.Decision.Action == "forget" || len(x.Decision.Schedules)+len(x.Decision.Anniversaries) == 0 {
		return nil, nil
	}
	eligible, err := s.memoryEligible(ctx, tx, x.Event)
	if err != nil || !eligible {
		return nil, err
	}
	now := time.Now()
	var target, name string
	if err = tx.QueryRow(ctx, `SELECT CASE WHEN t.kind='group' THEN t.group_id ELSE t.owner_id END,q.sender_name FROM events e JOIN threads t ON t.id=e.thread_id JOIN qq_messages q ON q.event_id=e.id WHERE e.id=$1`, x.Event).Scan(&target, &name); err != nil {
		return nil, err
	}
	var ids []int64
	for i, b := range x.Decision.Schedules {
		if !b.Valid(now, x.Scope.Kind) {
			continue
		}
		visibility := "private_only"
		if x.Scope.Kind == "group" {
			visibility = "chat_shareable"
		}
		var id int64
		err = tx.QueryRow(ctx, insertSchedule, s.SourceID, b.Kind, x.Scope.Kind, target, x.Scope.Thread, x.Scope.Actor, name, "chat", b.FireAt, b.FireAt.Add(24*time.Hour), b.Summary, visibility, x.Event, int64(0), int64(0), fmt.Sprintf("chat:%s:%d", x.Event, i)).Scan(&id)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if len(ids) > 0 {
		// The thread lock serializes extraction. Keep existing commitments ahead
		// of new proposals, then prefer the earliest reminders within this turn.
		if _, err = tx.Exec(ctx, `UPDATE bot_schedules SET state='cancelled',skip_reason='pending_limit',updated_at=now()
			WHERE id=ANY($4::bigint[]) AND id IN (SELECT id FROM bot_schedules
				WHERE source_id=$1 AND thread_id=$2 AND creator_actor_id=$3 AND kind IN ('reminder','self_timer') AND state='pending'
				ORDER BY (id=ANY($4::bigint[])),fire_at,id OFFSET (SELECT reminder_pending_limit FROM schedule_config))`,
			s.SourceID, x.Scope.Thread, x.Scope.Actor, ids); err != nil {
			return nil, err
		}
	}
	for _, a := range x.Decision.Anniversaries {
		if a.Kind != "birthday" && a.Kind != "anniversary" {
			continue
		}
		if a.Calendar != "solar" && a.Calendar != "lunar" {
			continue
		}
		if a.Month < 1 || a.Month > 12 || a.Day < 1 {
			continue
		}
		valid := false
		if a.Calendar == "solar" {
			d := time.Date(2000, time.Month(a.Month), a.Day, 0, 0, 0, 0, beijing)
			valid = int(d.Month()) == a.Month && d.Day() == a.Day && !a.Leap
		} else {
			for year := 2000; year <= 2100 && !valid; year++ {
				_, e := calendar.LunarToSolar(year, a.Month, a.Day, a.Leap)
				valid = e == nil
			}
		}
		if !valid {
			continue
		}
		_, err = tx.Exec(ctx, `INSERT INTO memory_anniversaries(source_id,actor_id,kind,calendar,month,day,leap,memory_id,source_event_id) VALUES($1,$2,$3,$4,$5,$6,$7,(SELECT id FROM user_memories WHERE source_id=$1 AND subject=$2 AND active AND source_event_id=$8 ORDER BY id DESC LIMIT 1),$8) ON CONFLICT(source_id,actor_id,kind) DO UPDATE SET calendar=excluded.calendar,month=excluded.month,day=excluded.day,leap=excluded.leap,memory_id=excluded.memory_id,source_event_id=excluded.source_event_id`, s.SourceID, x.Scope.Actor, a.Kind, a.Calendar, a.Month, a.Day, a.Leap, x.Event)
		if err != nil {
			return nil, err
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `SELECT id,context_summary,fire_at FROM bot_schedules
		WHERE id=ANY($1::bigint[]) AND state='pending' ORDER BY fire_at,id`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[memory.PendingSchedule])
}

func cancelMemorySchedules(ctx context.Context, tx pgx.Tx, a AccessScope, key string, id int64, groupOnly bool) error {
	args := []any{a.Source, a.Actor, key, id}
	if _, err := tx.Exec(ctx, `UPDATE bot_schedules b SET state='cancelled',skip_reason='memory_withdrawn',updated_at=now() WHERE b.source_id=$1 AND b.creator_actor_id=$2 AND b.state IN ('pending','firing') AND (NOT $5::boolean OR b.target_kind='group') AND (b.memory_id IN (SELECT id FROM user_memories WHERE source_id=$1 AND subject=$2 AND (id=$4 OR fact_key=$3)) OR b.origin_event_id IN(SELECT source_event_id FROM user_memories WHERE source_id=$1 AND subject=$2 AND (id=$4 OR fact_key=$3)) OR b.origin_event_id IN(SELECT me.event_id FROM memory_evidence me JOIN user_memories m ON m.id=me.memory_id WHERE m.source_id=$1 AND m.subject=$2 AND (m.id=$4 OR m.fact_key=$3)))`, append(args, groupOnly)...); err != nil {
		return err
	}
	if groupOnly {
		return nil
	}
	_, err := tx.Exec(ctx, `DELETE FROM memory_anniversaries WHERE source_id=$1 AND actor_id=$2 AND (memory_id IN(SELECT id FROM user_memories WHERE source_id=$1 AND subject=$2 AND (id=$4 OR fact_key=$3)) OR source_event_id IN(SELECT source_event_id FROM user_memories WHERE source_id=$1 AND subject=$2 AND (id=$4 OR fact_key=$3)))`, args...)
	return err
}
