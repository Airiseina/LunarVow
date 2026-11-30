package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/affinity"
	"lunarvow/internal/qq"
	"lunarvow/internal/redline"
)

// Enabling proactive chat starts a new delivery window and preserves all scores.
func (s *QQStore) ConfigurePrivateChat(ctx context.Context, p qq.Policy) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO qq_dm_mode(source_id,enabled,reset_at) VALUES($1,$2,CASE WHEN $2 THEN now() END)
	    ON CONFLICT(source_id) DO UPDATE SET enabled=EXCLUDED.enabled,
	    reset_at=CASE WHEN EXCLUDED.enabled THEN now() ELSE qq_dm_mode.reset_at END
	    WHERE qq_dm_mode.enabled IS DISTINCT FROM EXCLUDED.enabled`, s.SourceID, p.ProactiveDM)
	return err
}

func (s *QQStore) replyAllowed(ctx context.Context, q taskQuery, kind, actor, group, admin string, level redline.Level) (bool, error) {
	if level == redline.Severe {
		return false, nil
	}
	minimum := 0
	if level == redline.Mild {
		minimum = affinity.Familiar
	}
	var allowed bool
	err := q.QueryRow(ctx, `SELECT COALESCE((SELECT score>=$5::int FROM qq_relations WHERE source_id=$1 AND actor_id=$2),
	    $5<=5)
	    AND ($3<>'group' OR COALESCE((SELECT g.score FROM threads t JOIN qq_group_activity g ON g.thread_id=t.id
	    WHERE t.logical_key=$4),5)>=$5)`, s.SourceID, actor, kind, "qq:"+s.Account+":group:"+group, minimum).Scan(&allowed)
	return allowed, err
}

func (s *QQStore) ReplyAllowed(ctx context.Context, kind, actor, group, admin string, level redline.Level) (bool, error) {
	return s.replyAllowed(ctx, s.Pool, kind, actor, group, admin, level)
}

func (s *QQStore) PrivateReplyAllowed(ctx context.Context, kind, actor, admin string) (bool, error) {
	return s.ReplyAllowed(ctx, kind, actor, "", admin, redline.Clear)
}

func (s *QQStore) adminRelation(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread string, words []string) error {
	reply := func(text string) error { return s.participationReply(ctx, tx, m, event, thread, text) }
	if len(words) < 3 || len(words) > 4 || !qq.ID(words[2]).Positive() || words[2] == s.Account {
		return reply("用法为 /bot relation QQ号，或在末尾加「刷屏」「辱骂」「恢复」。")
	}
	actor := words[2]
	var score int
	if len(words) == 3 {
		if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT score FROM qq_relations WHERE source_id=$1 AND actor_id=$2),5)`,
			s.SourceID, actor).Scan(&score); err != nil {
			return err
		}
		return reply(fmt.Sprintf("当前好感分 %d。", score))
	}
	if score, err := strconv.Atoi(words[3]); err == nil && score >= -100 && score <= 100 {
		if _, err = setFriendScore(ctx, tx, s.SourceID, actor, score, thread, m.MessageID); err != nil {
			return err
		}
		return reply(fmt.Sprintf("当前好感分 %d。", score))
	}
	if words[3] == "禁图" || words[3] == "开图" || words[3] == "禁主动" || words[3] == "开主动" {
		var media, proactive *bool
		off := words[3] == "禁图" || words[3] == "禁主动"
		if words[3] == "禁图" || words[3] == "开图" {
			media = &off
		} else {
			proactive = &off
		}
		if err := setFriendControls(ctx, tx, s.SourceID, actor, media, proactive); err != nil {
			return err
		}
		return reply("已更新该好友的功能开关。")
	}
	reason := words[3]
	if reason != "刷屏" && reason != "辱骂" && reason != "恢复" {
		return reply("可用调整为分数、刷屏、辱骂、恢复、禁图、开图、禁主动或开主动。")
	}
	if _, err := tx.Exec(ctx, `INSERT INTO qq_relations(source_id,actor_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, s.SourceID, actor); err != nil {
		return err
	}
	var delta int
	err := tx.QueryRow(ctx, `WITH previous AS (
          SELECT score FROM qq_relations WHERE source_id=$1 AND actor_id=$2 FOR UPDATE
        ), credit AS (
          INSERT INTO affinity_ledger(source_id,thread_id,raw_message_id,target_type,target_id,change_reason,delta)
          SELECT $1,$5,$6,'friend',$2,CASE WHEN $4='恢复' THEN 'admin_restore' ELSE 'admin_moderation' END,
            (CASE WHEN $4='恢复' THEN greatest(0,score) ELSE greatest(-100,score-5) END)-score FROM previous
          ON CONFLICT DO NOTHING RETURNING delta
        ), changed AS (
          UPDATE qq_relations r SET score=r.score+c.delta FROM credit c
          WHERE r.source_id=$1 AND r.actor_id=$2 RETURNING r.score,c.delta
        ), logged AS (
          INSERT INTO qq_relation_adjustments(event_id,source_id,actor_id,reason,delta) SELECT $3,$1,$2,$4,delta FROM changed
        ) SELECT score,delta FROM changed`, s.SourceID, actor, event, reason, thread, m.MessageID).Scan(&score, &delta)
	if err != nil {
		return err
	}
	return reply(fmt.Sprintf("已记录好感分调整。当前 %d 分。", score))
}

// SchedulePrivateChat takes a fresh, authenticated OneBot friend snapshot.
// A user may reach the threshold through group interactions alone.
func (s *QQStore) SchedulePrivateChat(ctx context.Context, p qq.Policy, friends []string, now time.Time, ignoreWindow ...bool) error {
	local := now.In(time.FixedZone("Beijing", 8*60*60))
	if !p.ProactiveDM || len(friends) == 0 || (!(len(ignoreWindow) > 0 && ignoreWindow[0]) && (local.Hour() < 9 || local.Hour() >= 21)) {
		return nil
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var locked bool
	if err = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,604))`, s.SourceID).Scan(&locked); err != nil || !locked {
		return err
	}
	var actor string
	err = tx.QueryRow(ctx, `SELECT r.actor_id FROM qq_relations r JOIN qq_dm_mode mode USING(source_id)
      JOIN sources s ON s.id=r.source_id AND s.enabled
      LEFT JOIN threads t ON t.logical_key='qq:'||s.account_id||':dm:'||r.actor_id
      WHERE r.source_id=$1 AND r.actor_id=ANY($2::text[]) AND r.actor_id<>s.account_id
      AND mode.enabled AND r.score>=60 AND NOT r.proactive_optout
      AND NOT EXISTS(SELECT 1 FROM events e WHERE e.thread_id=t.id AND e.kind='qq_message'
        AND (e.received_at>now()-interval '12 hours' OR e.chat_pending))
      AND NOT EXISTS(SELECT 1 FROM turns tr WHERE tr.thread_id=t.id AND tr.status='running')
      AND NOT EXISTS(SELECT 1 FROM events e WHERE e.thread_id=t.id AND e.kind='qq_dm_open' AND e.received_at>now()-
          CASE WHEN r.score>=90 THEN interval '12 hours' WHEN r.score>=80 THEN interval '24 hours' ELSE interval '48 hours' END)
      AND (SELECT count(*) FROM events e WHERE e.source_id=$1 AND e.kind='qq_dm_open'
        AND e.received_at>=date_trunc('day',now(),'Asia/Shanghai'))<5
      ORDER BY (SELECT max(e.received_at) FROM events e WHERE e.thread_id=t.id AND e.kind='qq_dm_open') NULLS FIRST,r.actor_id LIMIT 1`,
		s.SourceID, friends).Scan(&actor)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	key := "qq:" + s.Account + ":dm:" + actor
	var thread string
	if err = tx.QueryRow(ctx, `INSERT INTO threads(logical_key,kind,owner_id) VALUES($1,'dm',$2)
      ON CONFLICT(logical_key) DO UPDATE SET logical_key=EXCLUDED.logical_key RETURNING id::text`, key, actor).Scan(&thread); err != nil {
		return err
	}
	var idle bool
	if err = tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM events WHERE thread_id=$1 AND kind='qq_message'
      AND (received_at>now()-interval '12 hours' OR chat_pending))
      AND NOT EXISTS(SELECT 1 FROM turns WHERE thread_id=$1 AND status='running')`, thread).Scan(&idle); err != nil || !idle {
		return err
	}
	dayEnd := time.Date(local.Year(), local.Month(), local.Day(), 21, 0, 0, 0, local.Location())
	expires := minTime(now.Add(2*time.Minute), dayEnd)
	if len(ignoreWindow) > 0 && ignoreWindow[0] {
		expires = now.Add(2 * time.Minute)
	}
	_, err = tx.Exec(ctx, `WITH position AS (
		UPDATE threads SET next_seq=next_seq+1 WHERE id=$2 RETURNING next_seq-1 AS seq
	) INSERT INTO events(source_id,thread_id,seq,actor_id,dedup_key,kind,occurred_at,chat_pending,proactive_until)
	SELECT $1,$2,seq,$3,'qq-dm-open:'||$2::text||':'||seq,'qq_dm_open',now(),true,$4 FROM position`, s.SourceID, thread, actor, expires)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (s *QQStore) proactiveDMActive(ctx context.Context, q taskQuery, d *QQDelivery, p qq.Policy) (bool, error) {
	if !p.ProactiveDM || d.Owner == "" {
		return false, nil
	}
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS(
      SELECT 1 FROM events e JOIN qq_dm_mode mode ON mode.source_id=e.source_id
      JOIN qq_relations r ON r.source_id=e.source_id AND r.actor_id=e.actor_id
      WHERE e.id=$1 AND e.source_id=$2 AND e.thread_id=$3 AND e.actor_id=$4 AND e.kind='qq_dm_open'
      AND (e.proactive_until IS NULL OR e.proactive_until>clock_timestamp()) AND mode.enabled AND e.received_at>=mode.reset_at AND r.score>=60 AND NOT r.proactive_optout
      AND NOT EXISTS(SELECT 1 FROM events newer WHERE newer.thread_id=e.thread_id AND newer.seq>e.seq AND newer.kind='qq_message')
      )`, d.EventID, s.SourceID, d.ThreadID, d.Owner).Scan(&ok)
	return ok, err
}
