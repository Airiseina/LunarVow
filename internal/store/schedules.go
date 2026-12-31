package store

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
	"math/rand/v2"
	"slices"
	"time"
)

// Only SQL state changes occur under this lease. Friend discovery happens in the scheduler before entering here.
func (s *QQStore) FireDueSchedule(ctx context.Context, p qq.Policy, friends []string, now time.Time) (bool, error) {
	// Reconcile abandoned leases separately; no thread lock is held while these rows are updated.
	if _, err := s.Pool.Exec(ctx, `UPDATE bot_schedules SET state=CASE WHEN expires_at<=$2 THEN 'expired' ELSE 'pending' END,skip_reason=CASE WHEN expires_at<=$2 THEN 'expired' ELSE '' END,lease_until=NULL,updated_at=now() WHERE source_id=$1 AND ((state IN ('pending','firing') AND expires_at<=$2) OR (state='firing' AND fired_event_id IS NULL AND lease_until<=$2))`, s.SourceID, now); err != nil {
		return false, err
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE bot_schedules b SET state='failed',skip_reason='delivery_failed_or_expired',updated_at=now() WHERE b.source_id=$1 AND b.state='firing' AND b.fired_event_id IS NOT NULL AND EXISTS(SELECT FROM events e WHERE e.id=b.fired_event_id AND e.proactive_until<=$2) AND NOT EXISTS(SELECT FROM actions a JOIN outbox o ON o.action_id=a.id WHERE a.event_id=b.fired_event_id AND o.status IN ('confirmed','sending','unknown','needs_attention'))`, s.SourceID, now); err != nil {
		return false, err
	}
	claim, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer claim.Rollback(ctx)
	b, err := scanSchedule(claim.QueryRow(ctx, `SELECT `+scheduleColumns+` FROM bot_schedules WHERE source_id=$1 AND state='pending' AND fire_at<=$2 ORDER BY fire_at,id FOR UPDATE SKIP LOCKED LIMIT 1`, s.SourceID, now))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, claim.Commit(ctx)
	}
	if err != nil {
		return false, err
	}
	lease := now.Add(time.Minute)
	if _, err = claim.Exec(ctx, "UPDATE bot_schedules SET state='firing',lease_until=$2,updated_at=now() WHERE id=$1", b.ID, lease); err != nil {
		return false, err
	}
	if err = claim.Commit(ctx); err != nil {
		return false, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	// Match ingress/extraction: thread first, then this schedule. Never hold a schedule while waiting for its thread.
	if err = tx.QueryRow(ctx, `INSERT INTO threads(logical_key,kind,owner_id,group_id) VALUES($1,$2,CASE WHEN $2='dm' THEN $3 END,CASE WHEN $2='group' THEN $3 END) ON CONFLICT(logical_key) DO UPDATE SET logical_key=excluded.logical_key RETURNING id::text`, "qq:"+s.Account+":"+b.TargetKind+":"+b.TargetID, b.TargetKind, b.TargetID).Scan(&b.Thread); err != nil {
		return false, err
	}
	var owned bool
	if err = tx.QueryRow(ctx, "SELECT state='firing' AND fired_event_id IS NULL AND lease_until=$2 FROM bot_schedules WHERE id=$1 FOR UPDATE", b.ID, lease).Scan(&owned); err != nil {
		return false, err
	}
	if !owned {
		return true, tx.Commit(ctx)
	}
	finish := func(state, reason string) (bool, error) {
		_, e := tx.Exec(ctx, `UPDATE bot_schedules SET state=$2,skip_reason=$3,lease_until=NULL,updated_at=now() WHERE id=$1`, b.ID, state, reason)
		if e != nil {
			return false, e
		}
		return true, tx.Commit(ctx)
	}
	if b.FeedID > 0 {
		// Older installations could have queued several recipients for one video.
		var ownedFeed bool
		err = tx.QueryRow(ctx, `INSERT INTO bot_feed_claims AS c(source_id,feed_key,feed_id,owner_kind,owner_id)
 SELECT source_id,bot_feed_key(f),id,'schedule',$3::bigint::text FROM bot_life_feeds f WHERE source_id=$1 AND id=$2
 ON CONFLICT(source_id,feed_key) DO UPDATE SET claimed_at=c.claimed_at
 RETURNING owner_kind='schedule' AND owner_id=$3::bigint::text`, s.SourceID, b.FeedID, b.ID).Scan(&ownedFeed)
		if err != nil {
			return false, err
		}
		if !ownedFeed {
			return finish("skipped", "already_shared")
		}
	}
	if !p.CanSend(b.TargetKind, b.TargetID) {
		return finish("skipped", "session_disabled")
	}
	if b.TargetKind == "dm" && !slices.Contains(friends, b.TargetID) {
		return finish("skipped", "not_friend")
	}
	allowed, err := s.scheduleAllowed(ctx, tx, b, now)
	if err != nil {
		return false, err
	}
	if !allowed {
		return finish("skipped", "affinity_or_controls")
	}
	var busy bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM events WHERE thread_id=$1 AND chat_pending) OR EXISTS(SELECT FROM turns WHERE thread_id=$1 AND status IN ('running','queued')) OR EXISTS(SELECT FROM actions a JOIN outbox o ON o.action_id=a.id WHERE a.thread_id=$1 AND o.status IN ('pending','sending'))`, b.Thread).Scan(&busy); err != nil {
		return false, err
	}
	postpone := func(delay time.Duration) (bool, error) {
		_, e := tx.Exec(ctx, `UPDATE bot_schedules SET state='pending',thread_id=$2,fire_at=$3,lease_until=NULL,updated_at=now() WHERE id=$1`, b.ID, b.Thread, now.Add(delay))
		if e != nil {
			return false, e
		}
		return true, tx.Commit(ctx)
	}
	if busy {
		return postpone(time.Duration(60+rand.IntN(121)) * time.Second)
	}
	if b.Kind == "festival" || b.Kind == "birthday" {
		dm, e := readDMConfig(ctx, tx)
		if e != nil {
			return false, e
		}
		group, e := readGroupOpenConfig(ctx, tx)
		if e != nil {
			return false, e
		}
		window := dm
		if b.TargetKind == "group" {
			window = group.dm()
		}
		_, inside := window.window(now)
		midnight := false
		if b.Kind == "festival" && now.In(beijing).Hour() == 0 && now.In(beijing).Minute() < 30 {
			cfg, e := readScheduleConfig(ctx, tx)
			if e != nil {
				return false, e
			}
			for _, f := range cfg.Festivals {
				if f.Enabled && f.AllowMidnight && b.DedupKey == festivalKey(now, f.ID, b.TargetKind, b.TargetID) {
					midnight = true
				}
			}
		}
		if !inside && !midnight {
			return postpone(10 * time.Minute)
		}
	}
	var event string
	actor := b.Creator
	if b.TargetKind == "dm" {
		actor = b.TargetID
	}
	if actor == "" {
		actor = s.Account
	}
	err = tx.QueryRow(ctx, `WITH position AS(UPDATE threads SET next_seq=next_seq+1 WHERE id=$2 RETURNING next_seq-1 seq) INSERT INTO events(source_id,thread_id,seq,actor_id,dedup_key,kind,occurred_at,received_at,chat_pending,proactive_until,schedule_id) SELECT $1,$2,seq,$3,'qq-schedule:'||($4::bigint)::text,'qq_schedule_fire',$5,$5,true,$6,$4::bigint FROM position RETURNING id::text`, s.SourceID, b.Thread, actor, b.ID, now, minTime(b.ExpiresAt, now.Add(5*time.Minute))).Scan(&event)
	if err != nil {
		return false, err
	}
	_, err = tx.Exec(ctx, `UPDATE bot_schedules SET thread_id=$2,fired_event_id=$3,lease_until=NULL,updated_at=now() WHERE id=$1`, b.ID, b.Thread, event)
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}
func (s *QQStore) scheduleAllowed(ctx context.Context, q taskQuery, b BotSchedule, now time.Time) (bool, error) {
	var allowed bool
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT FROM sources WHERE id=$1 AND enabled) AND ($4 NOT IN ('festival','birthday') OR (SELECT festival_enabled FROM schedule_config)) AND ($4<>'festival' OR $8 NOT LIKE 'festival:%' OR EXISTS(SELECT FROM schedule_config c CROSS JOIN LATERAL jsonb_array_elements(c.festivals) f WHERE f->>'id'=split_part($8,':',3) AND f->>'enabled'='true')) AND CASE WHEN $2='dm' THEN
 EXISTS(SELECT FROM qq_relations r WHERE r.source_id=$1 AND r.actor_id=$3 AND CASE WHEN $4='reminder' THEN r.score>=0 ELSE r.score>=60 AND NOT r.proactive_optout AND NOT r.proactive_suspended END)
 ELSE EXISTS(SELECT FROM qq_group_activity g JOIN threads t ON t.id=g.thread_id WHERE t.logical_key=$5 AND coalesce(g.muted_until<=$7,true) AND CASE WHEN $4='reminder' THEN g.score>=0 AND coalesce((SELECT score>=0 FROM qq_relations WHERE source_id=$1 AND actor_id=$6),true) ELSE g.score>=60 AND NOT g.proactive_optout END) END`, s.SourceID, b.TargetKind, b.TargetID, b.Kind, "qq:"+s.Account+":group:"+b.TargetID, b.Creator, now, b.DedupKey).Scan(&allowed)
	return allowed, err
}
func (s *QQStore) scheduledActive(ctx context.Context, q taskQuery, d *QQDelivery, p qq.Policy) (bool, error) {
	var b BotSchedule
	var until time.Time
	err := q.QueryRow(ctx, `SELECT b.kind,b.target_kind,b.target_id,b.creator_actor_id,e.proactive_until,b.dedup_key FROM events e JOIN bot_schedules b ON b.id=e.schedule_id WHERE e.id=$1 AND e.source_id=$2 AND b.state='firing' AND b.fired_event_id=e.id`, d.EventID, s.SourceID).Scan(&b.Kind, &b.TargetKind, &b.TargetID, &b.Creator, &until, &b.DedupKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !time.Now().Before(until) || !p.CanSend(b.TargetKind, b.TargetID) {
		return false, nil
	}
	return s.scheduleAllowed(ctx, q, b, time.Now())
}
func (s *QQStore) recordScheduleDelivery(ctx context.Context, tx pgx.Tx, action string) error {
	_, err := tx.Exec(ctx, `UPDATE bot_schedules b SET state='fired',lease_until=NULL,updated_at=now() FROM events e JOIN actions a ON a.event_id=e.id WHERE a.id=$1 AND e.source_id=$2 AND b.id=e.schedule_id AND b.state<>'fired'`, action, s.SourceID)
	if err != nil {
		return err
	}
	cfg, err := readGroupOpenConfig(ctx, tx)
	if err != nil {
		return err
	}
	dm := cfg.dm()
	_, err = tx.Exec(ctx, `UPDATE qq_group_activity g SET next_check_at=now()+(120+random()*180)*interval '1 second',next_open_after=now()+(CASE WHEN g.score>=90 THEN $3::int WHEN g.score>=80 THEN $4::int ELSE $5::int END)*interval '1 hour'+($6::int+random()*($7::int-$6::int))*interval '1 minute' FROM events e JOIN actions a ON a.event_id=e.id WHERE a.id=$1 AND e.source_id=$2 AND e.kind='qq_group_open' AND g.thread_id=e.thread_id`, action, s.SourceID, dm.Cooldown90Hours, dm.Cooldown80Hours, dm.Cooldown60Hours, dm.JitterMinMinutes, dm.JitterMaxMinutes)
	return err
}
