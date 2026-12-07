package store

import (
	"context"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
)

func (s *QQStore) saveFollowup(ctx context.Context, tx pgx.Tx, x *Extraction) error {
	f := x.Decision.Followup
	if f == nil || x.Decision.Action == "forget" {
		return nil
	}
	if memory.HardSensitive(f.Topic + " " + f.Summary) {
		return nil
	}
	eligible, err := s.memoryEligible(ctx, tx, x.Event)
	if err != nil || !eligible {
		return err
	}
	kind := "conversation_followup"
	if x.Scope.Kind == "group" {
		if !f.GroupSpillover {
			return nil
		}
		var neglected bool
		err = tx.QueryRow(ctx, `SELECT e.qq_observed AND e.received_at<now()-interval '30 seconds' AND e.received_at>now()-interval '10 minutes'
   AND g.score>=60 AND (g.muted_until IS NULL OR g.muted_until<=now())
   AND (SELECT count(*)>=4 AND count(DISTINCT newer.actor_id)>=2 FROM events newer WHERE newer.thread_id=e.thread_id AND newer.seq>e.seq AND newer.actor_id<>e.actor_id AND newer.received_at<=e.received_at+interval '10 minutes')
   AND NOT EXISTS(SELECT FROM qq_topic_members m JOIN events newer ON newer.id=m.event_id WHERE newer.thread_id=e.thread_id AND newer.seq>e.seq AND m.quoted_event_id=e.id)
   AND NOT EXISTS(SELECT FROM actions a JOIN outbox o ON o.action_id=a.id WHERE a.event_id=e.id AND o.status IN ('pending','sending','confirmed'))
   FROM events e JOIN qq_group_activity g ON g.thread_id=e.thread_id WHERE e.id=$1`, x.Event).Scan(&neglected)
		if err != nil || !neglected {
			return err
		}
		kind = "group_spillover"
	}
	cfg, err := readDMConfig(ctx, tx)
	if err != nil {
		return err
	}
	now := time.Now()
	delay := time.Duration(f.DelayHours * float64(time.Hour))
	jitter := cfg.jitter()
	if kind == "group_spillover" {
		delay = 0
		jitter = time.Duration(120+rand.IntN(13*60+1)) * time.Second
	}
	due := now.Add(delay + jitter)
	expires := minTime(due.Add(48*time.Hour), now.Add(7*24*time.Hour))
	if kind == "group_spillover" {
		expires = due.Add(30 * time.Minute)
	}
	// Per-friend lock makes topic deduplication atomic without taking a relation row after memory scope locks.
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,709))`, s.SourceID+":"+x.Scope.Actor); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO proactive_followups(source_id,actor_id,source_kind,topic,context_summary,due_after,expires_at,source_event_id)
 SELECT $1,$2,$3,$4,$5,$6,$7,$8 WHERE NOT EXISTS(SELECT FROM proactive_followups WHERE source_id=$1 AND actor_id=$2 AND topic=$4 AND created_at>now()-interval '48 hours' AND state<>'cancelled')`, s.SourceID, x.Scope.Actor, kind, f.Topic, f.Summary, due, expires, x.Event)
	return err
}

// The outbox state transition and fatigue increment share the same transaction.
func (s *QQStore) recordProactiveDelivery(ctx context.Context, tx pgx.Tx, action string) error {
	var actor string
	var score int
	var qzone bool
	err := tx.QueryRow(ctx, `SELECT r.actor_id,r.score,EXISTS(SELECT FROM proactive_followups f WHERE f.trigger_event_id=e.id AND f.source_kind='qzone_feed') FROM actions a JOIN events e ON e.id=a.event_id JOIN qq_relations r ON r.source_id=e.source_id AND r.actor_id=e.actor_id
 WHERE a.id=$1 AND a.source_id=$2 AND a.qq_proactive='dm' AND (e.kind='qq_dm_open' OR EXISTS(SELECT FROM bot_schedules b WHERE b.id=e.schedule_id AND b.kind='external_event' AND b.target_kind='dm'))
 AND NOT EXISTS(SELECT FROM events newer WHERE newer.thread_id=e.thread_id AND newer.seq>e.seq AND newer.kind='qq_message') FOR UPDATE OF r`, action, s.SourceID).Scan(&actor, &score, &qzone)
	if err == pgx.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	cfg, err := readDMConfig(ctx, tx)
	if err != nil {
		return err
	}
	if qzone {
		_, err = tx.Exec(ctx, `UPDATE qq_relations SET next_proactive_after=$3 WHERE source_id=$1 AND actor_id=$2`, s.SourceID, actor, time.Now().Add(cfg.base(score)+cfg.jitter()))
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE qq_relations SET unanswered_proactive_count=unanswered_proactive_count+1,
 proactive_suspended=(unanswered_proactive_count+1>=2),next_proactive_after=$3
 WHERE source_id=$1 AND actor_id=$2`, s.SourceID, actor, time.Now().Add(2*cfg.base(score)+cfg.jitter()))
	return err
}

func (s *QQStore) privateActivity(ctx context.Context, tx pgx.Tx, mKind, actor, thread string, friend bool) error {
	if !friend {
		return nil
	}
	if mKind == "dm" {
		cfg, err := readDMConfig(ctx, tx)
		if err != nil {
			return err
		}
		var score int
		if err = tx.QueryRow(ctx, `SELECT score FROM qq_relations WHERE source_id=$1 AND actor_id=$2`, s.SourceID, actor).Scan(&score); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE qq_relations SET unanswered_proactive_count=0,proactive_suspended=false,next_proactive_after=$3 WHERE source_id=$1 AND actor_id=$2`, s.SourceID, actor, time.Now().Add(cfg.base(score)+cfg.jitter()))
		return err
	}
	if mKind == "group" {
		_, err := tx.Exec(ctx, `UPDATE qq_relations r SET last_group_active_at=now() WHERE source_id=$1 AND actor_id=$2 AND score>=60 AND EXISTS(SELECT FROM qq_group_activity WHERE thread_id=$3 AND score>=60)`, s.SourceID, actor, thread)
		return err
	}
	return nil
}
