package store

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
	"math/rand/v2"
	"time"
)

func (s *QQStore) ScheduleGroupOpen(ctx context.Context, p qq.Policy, now time.Time, manual bool, target string) (string, string, error) {
	return s.scheduleOpening(ctx, p, now, manual, target, nil)
}
func (s *QQStore) scheduleOpening(ctx context.Context, p qq.Policy, now time.Time, manual bool, target string, weather *string) (string, string, error) {
	c, err := readGroupOpenConfig(ctx, s.Pool)
	if err != nil {
		return "", "", err
	}
	if !c.Enabled {
		return "", "群主动开场已关闭", nil
	}
	dm := c.dm()
	end, inside := dm.window(now)
	if !manual && !inside {
		return "", "当前不在群开场作息窗", nil
	}
	// Persist all initial waits before selecting a due group. This standalone
	// update releases group rows before the scheduling transaction locks a thread.
	if !manual {
		if _, err = s.Pool.Exec(ctx, `UPDATE qq_group_activity g SET next_open_after=
 greatest($3::timestamptz,coalesce((SELECT max(e.received_at) FROM events e WHERE e.thread_id=g.thread_id AND e.kind='qq_message'),'-infinity'::timestamptz)+
 (CASE WHEN g.score>=90 THEN $4::int WHEN g.score>=80 THEN $5::int ELSE $6::int END)*interval '1 hour')+
 ($7::int+random()*($8::int-$7::int))*interval '1 minute'
 FROM threads t JOIN sources s ON s.id=$1 AND s.account_id=$2 AND s.enabled
 WHERE t.id=g.thread_id AND t.logical_key='qq:'||$2||':group:'||t.group_id
 AND g.next_open_after IS NULL AND g.score>=60 AND NOT g.proactive_optout AND coalesce(g.muted_until<=$3,true)
 AND NOT t.group_id=ANY($9::text[]) AND ($10='' OR t.group_id=$10) AND ($11='' OR t.group_id=$11)`,
			s.SourceID, s.Account, now, c.Cooldown90Hours, c.Cooldown80Hours, c.Cooldown60Hours, c.JitterMinMinutes, c.JitterMaxMinutes, disabledGroupIDs(p), p.TrialGroup, target); err != nil {
			return "", "", err
		}
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback(ctx)
	var lock bool
	if err = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,737))`, s.SourceID).Scan(&lock); err != nil {
		return "", "", err
	}
	if !lock {
		return "", "另一调度正在处理", nil
	}
	skip := func(reason string) (string, string, error) { return "", reason, tx.Commit(ctx) }
	var count int
	var last *time.Time
	day := dayStart(now)
	if err = tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE received_at>=$2 AND received_at<$3),max(received_at) FROM events WHERE source_id=$1 AND kind='qq_group_open'`, s.SourceID, day, day.AddDate(0, 0, 1)).Scan(&count, &last); err != nil {
		return "", "", err
	}
	if count >= c.DailyLimit {
		return skip("今日群开场已达上限")
	}
	if last != nil && now.Sub(*last) < 2*time.Minute {
		return skip("全局间隔不足两分钟")
	}
	var thread, group string
	var score int
	var lastAngle string
	err = tx.QueryRow(ctx, `SELECT t.id::text,t.group_id,g.score,coalesce(g.last_open_angle,'') FROM threads t JOIN qq_group_activity g ON g.thread_id=t.id JOIN sources s ON s.account_id=$2 AND s.id=$1 AND s.enabled WHERE t.logical_key='qq:'||$2||':group:'||t.group_id AND ($3='' OR t.group_id=$3) AND NOT t.group_id=ANY($4::text[]) AND ($5='' OR t.group_id=$5) AND g.score>=60 AND NOT g.proactive_optout AND coalesce(g.muted_until<=$6,true)
 AND ($7 OR g.next_open_after<=$6 AND NOT EXISTS(SELECT FROM events e WHERE e.thread_id=t.id AND e.kind='qq_message' AND e.received_at>$6::timestamptz-$8::int*interval '1 minute'))
 AND NOT EXISTS(SELECT FROM events WHERE thread_id=t.id AND chat_pending) AND NOT EXISTS(SELECT FROM turns WHERE thread_id=t.id AND status IN ('running','queued')) AND NOT EXISTS(SELECT FROM actions a JOIN outbox o ON o.action_id=a.id WHERE a.thread_id=t.id AND o.status IN ('pending','sending'))
 ORDER BY (SELECT max(received_at) FROM events WHERE thread_id=t.id AND kind='qq_group_open') ASC NULLS FIRST,g.score DESC,t.id FOR UPDATE OF t SKIP LOCKED LIMIT 1`, s.SourceID, s.Account, target, disabledGroupIDs(p), p.TrialGroup, now, manual, c.MinIdleMinutes).Scan(&thread, &group, &score, &lastAngle)
	if errors.Is(err, pgx.ErrNoRows) {
		return skip("暂无符合条件的群")
	}
	if err != nil {
		return "", "", err
	}
	if !p.CanSend("group", group) {
		return skip("该群已禁用")
	}
	if weather == nil && !manual && rand.Float64() >= .04+float64(score-60)*.002 {
		return skip("本轮概率心跳保持安静")
	}
	// An opening may expire while waiting for a worker, before a turn exists.
	if _, err = tx.Exec(ctx, `DELETE FROM bot_feed_claims c USING events e WHERE c.source_id=$1 AND c.owner_kind='group_open'
 AND e.source_id=c.source_id AND e.id::text=c.owner_id AND e.proactive_until<=$2
 AND NOT EXISTS(SELECT FROM actions a JOIN outbox o ON o.action_id=a.id WHERE a.event_id=e.id AND o.status IN ('pending','sending','unknown','needs_attention','confirmed'))
 AND NOT EXISTS(SELECT FROM turns t WHERE t.input_event_id=e.id AND t.status IN ('running','queued'))`, s.SourceID, now); err != nil {
		return "", "", err
	}
	var feedID *int64
	err = tx.QueryRow(ctx, `SELECT f.id FROM bot_life_feeds f WHERE f.source_id=$1 AND f.state='ready' AND f.interest_score>=7 AND f.summarized_at>=now()-interval '24 hours' AND `+availableFeed+` ORDER BY f.interest_score DESC,f.summarized_at DESC LIMIT 1`, s.SourceID).Scan(&feedID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", "", err
	}
	var memoryID *int64
	err = tx.QueryRow(ctx, `SELECT m.id `+freshGroupCare+` ORDER BY m.valid_from DESC LIMIT 1`, s.SourceID, thread).Scan(&memoryID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", "", err
	}
	var city string
	err = tx.QueryRow(ctx, `SELECT coalesce(nullif(btrim(weather_city),''),$2) FROM qq_group_activity WHERE thread_id=$1`, thread, s.WeatherCity).Scan(&city)
	if err != nil {
		return "", "", err
	}
	angle := chooseOpenAngle(lastAngle, feedID != nil, memoryID != nil, weather != nil && *weather == city && city != "")
	if angle == "" && weather == nil && city != "" {
		// Release the scheduling lock before HTTP, then recheck eligibility for this group.
		if err = tx.Rollback(ctx); err != nil {
			return "", "", err
		}
		if s.Weather.Context(ctx, city, now) == "" {
			city = ""
		}
		return s.scheduleOpening(ctx, p, now, manual, group, &city)
	}
	if angle == "" {
		if !manual {
			if _, err = tx.Exec(ctx, `UPDATE qq_group_activity SET next_open_after=now()+interval '15 minutes' WHERE thread_id=$1`, thread); err != nil {
				return "", "", err
			}
			return skip("暂无新鲜话题")
		}
		return skip("暂无新鲜话题")
	}
	if angle != "group_care" {
		memoryID = nil
	}
	if angle != "life_feed" {
		feedID = nil
	}
	expires := now.Add(2 * time.Minute)
	if !manual {
		expires = minTime(expires, end)
	}
	var event string
	if err = tx.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&event); err != nil {
		return "", "", err
	}
	if feedID != nil {
		ok, e := claimFeed(ctx, tx, s.SourceID, *feedID, "group_open", event)
		if e != nil {
			return "", "", e
		}
		if !ok {
			return skip("暂无新鲜话题")
		}
	}
	_, err = tx.Exec(ctx, `WITH position AS(UPDATE threads SET next_seq=next_seq+1 WHERE id=$2 RETURNING next_seq-1 seq) INSERT INTO events(id,source_id,thread_id,seq,actor_id,dedup_key,kind,occurred_at,received_at,chat_pending,proactive_until,proactive_manual,open_angle,open_feed_id,open_memory_id) SELECT $10,$1,$2,seq,$3,'qq-group-open:'||$2::uuid::text||':'||seq,'qq_group_open',$4,$4,true,$5,$6,$7,$8,$9 FROM position`, s.SourceID, thread, s.Account, now, expires, manual, angle, feedID, memoryID, event)
	if err != nil {
		return "", "", err
	}
	_, err = tx.Exec(ctx, `UPDATE qq_group_activity SET next_open_after=$2 WHERE thread_id=$1`, thread, now.Add(dm.base(score)+dm.jitter()))
	if err != nil {
		return "", "", err
	}
	return group, "已发起群主动开场评估", tx.Commit(ctx)
}
func dayStart(now time.Time) time.Time {
	n := now.In(beijing)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, beijing)
}

func chooseOpenAngle(last string, feed, care, weather bool) string {
	fallback := ""
	for i, ok := range []bool{feed, care, weather} {
		if !ok {
			continue
		}
		a := []string{"life_feed", "group_care", "weather_time"}[i]
		if a != last {
			return a
		}
		fallback = a
	}
	return fallback
}
