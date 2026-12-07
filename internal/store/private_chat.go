package store

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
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
		return reply("用法为 /管理 好友 QQ号 [分数|刷屏|辱骂|恢复|禁图|开图|禁主动|开主动]。")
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

// SchedulePrivateChat uses an authenticated friend snapshot; all state changes are short SQL transactions.
func (s *QQStore) SchedulePrivateChat(ctx context.Context, p qq.Policy, friends []string, now time.Time, manualFlag ...bool) (string, string, error) {
	manual := len(manualFlag) > 0 && manualFlag[0]
	if !p.ProactiveDM {
		return "", "全站主动私聊已关闭（部署开关）", nil
	}
	cfg, err := readDMConfig(ctx, s.Pool)
	if err != nil {
		return "", "", err
	}
	if !cfg.Enabled {
		return "", "全站主动私聊已关闭（面板开关）", nil
	}
	end, inside := cfg.window(now)
	if !manual && !inside {
		return "", "当前不在主动私聊作息窗内", nil
	}
	// Initial eligibility receives one persisted sliding delay, rather than redrawing it each tick.
	if !manual {
		if _, err = s.Pool.Exec(ctx, `UPDATE qq_relations r SET next_proactive_after=
    greatest($3,coalesce(r.last_interaction_at,'-infinity'::timestamptz)+CASE WHEN score>=90 THEN $4::int WHEN score>=80 THEN $5::int ELSE $6::int END*interval '1 hour')+
    ($7::int+random()*($8::int-$7::int))*interval '1 minute'
    WHERE source_id=$1 AND actor_id=ANY($2::text[]) AND score>=60 AND NOT proactive_optout AND NOT proactive_suspended AND next_proactive_after IS NULL`, s.SourceID, friends, now, cfg.Cooldown90Hours, cfg.Cooldown80Hours, cfg.Cooldown60Hours, cfg.JitterMinMinutes, cfg.JitterMaxMinutes); err != nil {
			return "", "", err
		}
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback(ctx)
	skip := func(reason string) (string, string, error) { return "", reason, tx.Commit(ctx) }
	var locked bool
	if err = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,604))`, s.SourceID).Scan(&locked); err != nil {
		return "", "", err
	}
	if !locked {
		return skip("其他主动私聊调度正在处理")
	}
	var count int
	var last *time.Time
	day := time.Date(now.In(beijing).Year(), now.In(beijing).Month(), now.In(beijing).Day(), 0, 0, 0, 0, beijing)
	if err = tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE received_at>=$2 AND received_at<$3),max(received_at) FROM events WHERE source_id=$1 AND kind='qq_dm_open'`, s.SourceID, day, day.AddDate(0, 0, 1)).Scan(&count, &last); err != nil {
		return "", "", err
	}
	if count >= cfg.DailyGlobalLimit {
		return skip("已达到今日主动私聊上限")
	}
	if last != nil && now.Sub(*last) < 2*time.Minute {
		return skip("距离上一条主动私聊不足两分钟")
	}
	if len(friends) == 0 {
		return skip("暂无可验证的 QQ 好友，请检查 QQ 连接")
	}
	if _, err = tx.Exec(ctx, `UPDATE proactive_followups SET state='expired' WHERE source_id=$1 AND state='pending' AND expires_at<=$2`, s.SourceID, now); err != nil {
		return "", "", err
	}
	rows, err := tx.Query(ctx, `SELECT r.actor_id,r.score,r.last_group_active_at,
  coalesce(f.id,0),
  CASE WHEN (SELECT count(*) FROM events e WHERE e.source_id=r.source_id AND e.actor_id=r.actor_id AND e.kind='qq_message')<20 THEN 1.0
   WHEN (SELECT count(*) FILTER(WHERE extract(hour FROM e.received_at AT TIME ZONE 'Asia/Shanghai')=$4) > count(*)/24.0 FROM events e WHERE e.source_id=r.source_id AND e.actor_id=r.actor_id AND e.kind='qq_message') THEN 1.8 ELSE 0.3 END::float8,
  coalesce((SELECT max(e.received_at) FROM events e WHERE e.thread_id=t.id AND e.kind='qq_message'),r.last_interaction_at,$3::timestamptz-interval '30 days')
 FROM qq_relations r JOIN qq_dm_mode mode USING(source_id) JOIN sources s ON s.id=r.source_id AND s.enabled
 LEFT JOIN threads t ON t.logical_key='qq:'||s.account_id||':dm:'||r.actor_id
 LEFT JOIN LATERAL(SELECT f.* FROM proactive_followups f WHERE f.source_id=r.source_id AND f.actor_id=r.actor_id AND f.state='pending' AND f.due_after<=$3 AND f.expires_at>$3
   AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=f.source_event_id)
   AND (f.source_kind<>'group_spillover' OR EXISTS(SELECT FROM events origin JOIN qq_group_activity g ON g.thread_id=origin.thread_id WHERE origin.id=f.source_event_id AND g.score>=60))
   AND (f.source_kind<>'qzone_feed' OR (SELECT browse_enabled FROM profile_config))
   ORDER BY (f.source_kind='qzone_feed') DESC,f.due_after LIMIT 1) f ON true
 WHERE r.source_id=$1 AND r.actor_id=ANY($2::text[]) AND r.actor_id<>s.account_id AND mode.enabled
 AND r.score>=60 AND NOT r.proactive_optout AND (NOT r.proactive_suspended OR f.source_kind='qzone_feed')
 AND NOT EXISTS(SELECT FROM events e WHERE e.thread_id=t.id AND (e.chat_pending OR (NOT $5 AND f.id IS NULL AND e.kind='qq_message' AND e.received_at>$3::timestamptz-$6::int*interval '1 hour')))
 AND NOT EXISTS(SELECT FROM turns tr WHERE tr.thread_id=t.id AND tr.status IN ('running','queued'))
 AND NOT EXISTS(SELECT FROM actions a JOIN outbox o ON o.action_id=a.id WHERE a.thread_id=t.id AND o.status IN ('pending','sending'))
 AND ($5 OR f.id IS NOT NULL OR r.next_proactive_after<=$3)
 ORDER BY CASE WHEN $5 THEN (SELECT max(e.received_at) FROM events e WHERE e.thread_id=t.id AND e.kind='qq_dm_open') END ASC NULLS FIRST,
 (NOT $5 AND f.id IS NOT NULL) DESC,CASE WHEN NOT $5 THEN f.due_after END,r.score DESC,r.actor_id LIMIT 64`, s.SourceID, friends, now, now.In(beijing).Hour(), manual, cfg.MinIdleHours)
	if err != nil {
		return "", "", err
	}
	type candidate struct {
		actor    string
		score    int
		group    *time.Time
		followup int64
		active   float64
		last     time.Time
	}
	var all []candidate
	for rows.Next() {
		var c candidate
		if err = rows.Scan(&c.actor, &c.score, &c.group, &c.followup, &c.active, &c.last); err != nil {
			rows.Close()
			return "", "", err
		}
		all = append(all, c)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return "", "", err
	}
	if len(all) == 0 {
		return skip("暂无满足好感度、禁主动/挂起状态和当前聊天条件的好友")
	}
	selected := -1
	if manual {
		selected = 0
	}
	for i, c := range all {
		if !manual && c.followup > 0 {
			selected = i
			break
		}
	}
	if selected < 0 {
		best := math.Inf(1)
		for i, c := range all {
			weight := (.04 + float64(c.score-60)*.002) * min(2.0, max(1.0, now.Sub(c.last).Hours()/float64(max(1, cfg.MinIdleHours)))) * c.active
			if c.group != nil && now.Sub(*c.group) <= 30*time.Minute {
				weight *= 2.5
			}
			if rand.Float64() >= min(.85, weight) {
				continue
			}
			draw := -math.Log(max(rand.Float64(), 1e-9)) / weight
			if draw < best {
				best, selected = draw, i
			}
		}
	}
	if selected < 0 {
		return skip("本轮概率心跳选择保持安静")
	}
	c := all[selected]
	var thread string
	if err = tx.QueryRow(ctx, `INSERT INTO threads(logical_key,kind,owner_id) VALUES($1,'dm',$2) ON CONFLICT(logical_key) DO UPDATE SET logical_key=excluded.logical_key RETURNING id::text`, "qq:"+s.Account+":dm:"+c.actor, c.actor).Scan(&thread); err != nil {
		return "", "", err
	}
	// Locking the thread serializes the final idle check with inbound messages.
	var idle bool
	if err = tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM events WHERE thread_id=$1 AND chat_pending) AND NOT EXISTS(SELECT FROM turns WHERE thread_id=$1 AND status IN ('running','queued'))`, thread).Scan(&idle); err != nil {
		return "", "", err
	}
	if !idle {
		return skip("该好友正在聊天，本次跳过")
	}
	expires := now.Add(2 * time.Minute)
	if !manual {
		expires = minTime(expires, end)
	}
	var event string
	if err = tx.QueryRow(ctx, `WITH position AS(UPDATE threads SET next_seq=next_seq+1 WHERE id=$2 RETURNING next_seq-1 seq)
 INSERT INTO events(source_id,thread_id,seq,actor_id,dedup_key,kind,occurred_at,received_at,chat_pending,proactive_until,proactive_manual)
 SELECT $1,$2,seq,$3,'qq-dm-open:'||$2::text||':'||seq,'qq_dm_open',$4,$4,true,$5,$6 FROM position RETURNING id::text`, s.SourceID, thread, c.actor, now, expires, manual).Scan(&event); err != nil {
		return "", "", err
	}
	if _, err = tx.Exec(ctx, `UPDATE qq_relations SET next_proactive_after=$3 WHERE source_id=$1 AND actor_id=$2`, s.SourceID, c.actor, now.Add(cfg.base(c.score)+cfg.jitter())); err != nil {
		return "", "", err
	}
	if c.followup > 0 {
		if _, err = tx.Exec(ctx, `UPDATE proactive_followups SET state='triggered',trigger_event_id=$2 WHERE id=$1`, c.followup, event); err != nil {
			return "", "", err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return "", "", err
	}
	slog.InfoContext(ctx, "主动私聊已发起评估", "actor", c.actor, "manual", manual, "followup", c.followup > 0)
	return c.actor, "已发起主动私聊评估", nil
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
      AND (NOT r.proactive_suspended OR EXISTS(SELECT FROM proactive_followups f WHERE f.trigger_event_id=e.id AND f.source_kind='qzone_feed'))
      AND (SELECT enabled FROM proactive_dm_config)
      AND NOT EXISTS(SELECT FROM proactive_followups f WHERE f.trigger_event_id=e.id AND f.source_kind='qzone_feed' AND NOT (SELECT browse_enabled FROM profile_config))
      AND NOT EXISTS(SELECT FROM proactive_followups f WHERE f.trigger_event_id=e.id AND (f.state='cancelled' OR EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=f.source_event_id)))
      AND NOT EXISTS(SELECT FROM proactive_followups f JOIN events origin ON origin.id=f.source_event_id JOIN qq_group_activity g ON g.thread_id=origin.thread_id WHERE f.trigger_event_id=e.id AND f.source_kind='group_spillover' AND g.score<60)
      AND NOT EXISTS(SELECT 1 FROM events newer WHERE newer.thread_id=e.thread_id AND newer.seq>e.seq AND newer.kind='qq_message')
      )`, d.EventID, s.SourceID, d.ThreadID, d.Owner).Scan(&ok)
	return ok, err
}
