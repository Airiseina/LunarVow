package store

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/affinity"
	"lunarvow/internal/qq"
	"lunarvow/internal/redline"
)

// Avoid platform reads for replays and bans. Admission repeats these checks
// transactionally after the platform snapshot, which can take up to a second.
func (s *QQStore) GroupRosterRequest(ctx context.Context, m qq.Message) (allowed, seed bool, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM qq_ingress_keys WHERE source_id=$1 AND dedup_key=$2)
	    AND COALESCE(r.score,5)>=0 AND COALESCE(g.score,5)>=0,COALESCE(g.seed_pending,true)
	    FROM (VALUES (1)) base(n) LEFT JOIN threads t ON t.logical_key=$3
	    LEFT JOIN qq_group_activity g ON g.thread_id=t.id LEFT JOIN qq_relations r ON r.source_id=$1 AND r.actor_id=$4`,
		s.SourceID, m.DedupKey, m.ThreadKey, m.Actor).Scan(&allowed, &seed)
	return
}

// The caller holds the thread lock. A missing platform list leaves a new group
// at five until a verified snapshot arrives. A manual score always takes priority.
func (s *QQStore) seedGroup(ctx context.Context, tx pgx.Tx, thread string, m qq.Message, roster qq.GroupRoster) error {
	_, err := tx.Exec(ctx, `INSERT INTO qq_group_activity(thread_id,seed_pending) VALUES($1,true) ON CONFLICT DO NOTHING`, thread)
	if err != nil || roster.MemberCount == 0 {
		return err
	}
	var familiar int
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM qq_relations WHERE source_id=$1 AND score>=60 AND actor_id=ANY($2::text[])`,
		s.SourceID, roster.FriendMembers).Scan(&familiar); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `WITH pending AS (
	    SELECT score FROM qq_group_activity WHERE thread_id=$1 AND seed_pending AND score>=0 FOR UPDATE
	  ), credited AS (
	    INSERT INTO affinity_ledger(source_id,thread_id,raw_message_id,target_type,target_id,change_reason,delta)
	    SELECT $3,$1,$4,'group',$5,'group_seed',least(100,score+$2)-score FROM pending
	    ON CONFLICT DO NOTHING RETURNING delta
	  ) UPDATE qq_group_activity SET score=score+c.delta,seed_pending=false FROM credited c WHERE thread_id=$1`,
		thread, affinity.InitialGroup(familiar, roster.MemberCount)-affinity.Initial, s.SourceID, m.MessageID, m.Group)
	return err
}

// The caller holds the target row lock. Empty origin IDs identify authenticated
// panel edits, which set an absolute score and do not consume interaction quota.
func logAffinity(ctx context.Context, tx pgx.Tx, source, thread, rawID, kind, target, reason string, delta int, interactionAt *time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO affinity_ledger(source_id,thread_id,raw_message_id,target_type,target_id,change_reason,delta,interaction_at)
	    VALUES($1,NULLIF($2,'')::uuid,COALESCE(NULLIF($3,''),gen_random_uuid()::text),$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING`,
		source, thread, rawID, kind, target, reason, delta, interactionAt)
	if err == nil && tag.RowsAffected() == 1 {
		slog.InfoContext(ctx, "好感度流水已写入", "target_type", kind, "target", target, "reason", reason, "delta", delta, "message_id", rawID)
	}
	return tag.RowsAffected() == 1, err
}

func (s *QQStore) applyAffinity(ctx context.Context, tx pgx.Tx, m qq.Message, thread string, friend bool, level redline.Level) (bool, error) {
	blocked := level == redline.Severe
	if m.Kind == "group" {
		low, err := s.changeScore(ctx, tx, m, thread, "group", m.Group, level)
		if err != nil {
			return false, err
		}
		blocked = blocked || (level == redline.Mild && low)
	}
	if !m.Anonymous && (friend || level != redline.Clear) {
		low, err := s.changeScore(ctx, tx, m, thread, "friend", m.Actor, level)
		if err != nil {
			return false, err
		}
		blocked = blocked || (level == redline.Mild && low)
	}
	return blocked, nil
}

func (s *QQStore) changeScore(ctx context.Context, tx pgx.Tx, m qq.Message, thread, kind, target string, level redline.Level) (bool, error) {
	var score int
	var err error
	if kind == "group" {
		err = tx.QueryRow(ctx, `SELECT score FROM qq_group_activity WHERE thread_id=$1 FOR UPDATE`, thread).Scan(&score)
	} else {
		if _, err = tx.Exec(ctx, `INSERT INTO qq_relations(source_id,actor_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, s.SourceID, target); err != nil {
			return false, err
		}
		err = tx.QueryRow(ctx, `SELECT score FROM qq_relations WHERE source_id=$1 AND actor_id=$2 FOR UPDATE`, s.SourceID, target).Scan(&score)
	}
	if err != nil || score < 0 {
		return true, err
	}
	reason := "interaction"
	var earned int
	var cooling bool
	var interactionAt *time.Time
	switch level {
	case redline.Severe:
		reason = "severe"
	case redline.Mild:
		reason = "mild"
	default:
		// recordInteraction supplies the server admission time. A late receipt
		// counts on the original day and cannot escape the cooldown by arriving out of order.
		interactionAt = &m.OccurredAt
		err = tx.QueryRow(ctx, `WITH bounds AS (SELECT $4::timestamptz AS instant,
		      date_trunc('day',$4::timestamptz,'Asia/Shanghai') AS day_start)
		    SELECT COALESCE(sum(delta) FILTER (WHERE interaction_at>=day_start AND interaction_at<day_start+interval '24 hours'),0),
		      COALESCE(bool_or(interaction_at>instant-interval '30 seconds' AND interaction_at<instant+interval '30 seconds'),false)
		    FROM affinity_ledger CROSS JOIN bounds
		    WHERE source_id=$1 AND target_type=$2 AND target_id=$3 AND change_reason='interaction' AND delta>0
		    AND interaction_at>=least(day_start,instant-interval '30 seconds')
		    AND interaction_at<greatest(day_start+interval '24 hours',instant+interval '30 seconds')`,
			s.SourceID, kind, target, interactionAt).Scan(&earned, &cooling)
		if err != nil {
			return false, err
		}
	}
	delta := affinity.Delta(score, earned, cooling, level)
	added, err := logAffinity(ctx, tx, s.SourceID, thread, m.MessageID, kind, target, reason, delta, interactionAt)
	if err != nil || !added || delta == 0 {
		return score < affinity.Familiar, err
	}
	if kind == "group" {
		_, err = tx.Exec(ctx, `UPDATE qq_group_activity SET score=$2,scored_at=now() WHERE thread_id=$1`, thread, score+delta)
	} else {
		_, err = tx.Exec(ctx, `UPDATE qq_relations SET score=$3,last_interaction_at=now(),
		    last_score_at=CASE WHEN $4>0 THEN now() ELSE last_score_at END WHERE source_id=$1 AND actor_id=$2`,
			s.SourceID, target, score+delta, delta)
	}
	if err == nil && kind == "group" && score >= affinity.Familiar && score+delta < affinity.Familiar {
		err = clearGroupParticipation(ctx, tx, thread)
	}
	return score < affinity.Familiar, err
}
