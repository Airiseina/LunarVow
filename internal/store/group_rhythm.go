package store

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
)

func readRhythm(ctx context.Context, q taskQuery) (qq.GroupRhythm, error) {
	var c qq.GroupRhythm
	err := q.QueryRow(ctx, `SELECT active_at_60_sec,active_at_100_sec,patrol_at_60_sec,patrol_at_100_sec,debounce_sec,score_threshold FROM group_rhythm_config`).Scan(&c.ActiveAt60Sec, &c.ActiveAt100Sec, &c.PatrolAt60Sec, &c.PatrolAt100Sec, &c.DebounceSec, &c.ScoreThreshold)
	return c, err
}
func (r Relations) Rhythm(ctx context.Context) (qq.GroupRhythm, error) {
	return readRhythm(ctx, r.Pool)
}
func (r Relations) SaveRhythm(ctx context.Context, c qq.GroupRhythm) error {
	if !c.Valid() {
		return InputError("请按页面范围填写群聊节奏参数")
	}
	_, err := r.Pool.Exec(ctx, `UPDATE group_rhythm_config SET active_at_60_sec=$1,active_at_100_sec=$2,patrol_at_60_sec=$3,patrol_at_100_sec=$4,debounce_sec=$5,score_threshold=$6`, c.ActiveAt60Sec, c.ActiveAt100Sec, c.PatrolAt60Sec, c.PatrolAt100Sec, c.DebounceSec, c.ScoreThreshold)
	return err
}
func (s *QQStore) activateGroup(ctx context.Context, tx pgx.Tx, thread string) error {
	cfg, err := readRhythm(ctx, tx)
	if err != nil {
		return err
	}
	var score int
	err = tx.QueryRow(ctx, `SELECT g.score FROM qq_group_activity g WHERE thread_id=$1 AND `+familiarGroup, thread).Scan(&score)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE qq_group_activity SET active_until=greatest(coalesce(active_until,'-infinity'),now()+$2*interval '1 second'),next_check_at=now() WHERE thread_id=$1`, thread, int(qq.ActiveWindowDuration(score, cfg).Seconds()))
	return err
}
func (s *QQStore) inspectGroup(ctx context.Context, tx pgx.Tx, group string, cfg qq.GroupRhythm, manual bool) error {
	var thread string
	var score int
	var active *time.Time
	var next time.Time
	var from, through int64
	err := tx.QueryRow(ctx, `SELECT t.id::text,g.score,g.active_until,g.next_check_at,g.checked_through,
 greatest(g.checked_through,coalesce((SELECT min(seq)-1 FROM events WHERE thread_id=t.id AND seq>g.checked_through AND received_at>now()-$2*interval '1 second'),t.next_seq-1))
 FROM threads t JOIN qq_group_activity g ON g.thread_id=t.id WHERE t.logical_key=$1 AND `+familiarGroup+` FOR UPDATE OF t,g`, "qq:"+s.Account+":group:"+group, cfg.DebounceSec).Scan(&thread, &score, &active, &next, &from, &through)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	now := time.Now()
	if active != nil && !now.Before(*active) {
		_, err = tx.Exec(ctx, `UPDATE qq_group_activity SET active_until=NULL,next_check_at=now()+$2*interval '1 second' WHERE thread_id=$1`, thread, int(qq.PatrolInterval(score, cfg).Seconds()))
		slog.InfoContext(ctx, "群聊活跃回复窗口结束，转入巡检等待间隔", "group", group)
		if !manual {
			return err
		}
		if err != nil {
			return err
		}
		active = nil
		next = now
	}
	if active == nil {
		if !manual && now.Before(next) {
			return nil
		}
		if err = s.activateGroup(ctx, tx, thread); err != nil {
			return err
		}
	}
	if through <= from {
		return nil
	}
	var busy bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM turns WHERE thread_id=$1 AND status IN ('running','queued')) OR EXISTS(SELECT FROM events WHERE thread_id=$1 AND chat_pending)`, thread).Scan(&busy); err != nil || busy {
		return err
	}
	var since float64
	var replies int
	if err = tx.QueryRow(ctx, `SELECT coalesce(extract(epoch FROM(now()-max(d.confirmed_at))),1000000)::float8,count(*) FILTER(WHERE a.qq_proactive='group' AND d.confirmed_at>now()-interval '2 minutes') FROM actions a JOIN rsi_deliveries d ON d.action_id=a.id WHERE a.thread_id=$1`, thread).Scan(&since, &replies); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT e.id::text,q.text_body,q.segments,q.sender_is_friend,coalesce(r.score,5),m.quoted_action_id IS NOT NULL,
 EXISTS(SELECT FROM actions a JOIN rsi_deliveries d ON d.action_id=a.id JOIN qq_topic_members prior ON prior.event_id=a.event_id WHERE a.thread_id=e.thread_id AND prior.topic_id=m.topic_id AND d.confirmed_at>now()-interval '10 minutes'),
 (q.text_body ~ $5 AND `+groupQuestionAnswered+`),
 EXISTS(SELECT FROM qq_interests i WHERE i.source_id=e.source_id AND i.active AND strpos(lower(q.text_body),lower(i.label))>0),
 EXISTS(SELECT FROM qq_group_queue dup JOIN qq_messages prior ON prior.event_id=dup.event_id WHERE dup.thread_id=e.thread_id AND dup.seq<e.seq AND prior.text_body=q.text_body AND q.text_body<>''),
 (m.quoted_event_id IS NOT NULL AND m.quoted_action_id IS NULL AND EXISTS(SELECT FROM events quoted WHERE quoted.id=m.quoted_event_id AND quoted.actor_id<>e.actor_id)),
 ARRAY(SELECT CASE WHEN recent.actor_id=$6 OR recent.bot_addressed THEN '' ELSE recent.actor_id END FROM (
 SELECT prior.actor_id,prior.seq,(coalesce(tm.quoted_action_id IS NOT NULL,false) OR body.segments @> jsonb_build_array(jsonb_build_object('type','at','data',jsonb_build_object('qq',$6::text))) OR EXISTS(SELECT FROM message_anchors anchor WHERE anchor.thread_id=prior.thread_id AND anchor.platform_message_id=body.reply_to_message_id)) AS bot_addressed
 FROM events prior JOIN qq_messages body ON body.event_id=prior.id LEFT JOIN qq_topic_members tm ON tm.event_id=prior.id
 WHERE prior.source_id=$1 AND prior.thread_id=e.thread_id AND prior.seq<=e.seq AND prior.received_at>=e.received_at-interval '5 minutes'
 ORDER BY prior.seq DESC LIMIT 6) recent ORDER BY recent.seq DESC)
 FROM qq_group_queue queue JOIN events e ON e.id=queue.event_id JOIN qq_messages q ON q.event_id=e.id
 LEFT JOIN qq_relations r ON r.source_id=e.source_id AND r.actor_id=e.actor_id LEFT JOIN qq_topic_members m ON m.event_id=e.id
 WHERE e.source_id=$1 AND e.thread_id=$2 AND e.qq_observed AND e.seq>$3 AND e.seq<=$4 AND coalesce(r.score,5)>=0
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id) ORDER BY e.seq DESC`, s.SourceID, thread, from, through, groupQuestionPattern, s.Account)
	if err != nil {
		return err
	}
	bestID, detail := "", ""
	best := -100000
	for rows.Next() {
		var id, body string
		var segments []qq.Segment
		var c qq.GroupCandidate
		var repeated bool
		var recent []string
		if err = rows.Scan(&id, &body, &segments, &c.Friend, &c.FriendScore, &c.QuotedBot, &c.SameTopic, &c.Answered, &c.Interest, &repeated, &c.OtherReply, &recent); err != nil {
			rows.Close()
			return err
		}
		image := false
		for _, seg := range segments {
			if seg.Type == "image" || seg.Type == "mface" || seg.Type == "face" {
				image = true
			}
			if seg.Type == "at" && seg.Data["qq"] != s.Account && qq.ID(seg.Data["qq"]).Positive() {
				c.OtherMention = true
			}
		}
		c.Substantial = image || utf8.RuneCountInString(strings.TrimSpace(body)) >= 3
		c.TwoPartyChatter = qq.TwoPartyChatter(recent)
		c.Water = repeated || (!image && utf8.RuneCountInString(strings.Trim(body, " 哈呵嗯哦啊好对是!?！？。，、~～\t\n")) == 0)
		c.SinceBot = time.Duration(since * float64(time.Second))
		c.RecentReplies = replies
		value, why := qq.ScoreGroupCandidate(c)
		slog.InfoContext(ctx, "群聊候选参与度评分", "event", id, "score", value, "detail", why)
		if value > best {
			best, bestID, detail = value, id, why
		}
	}
	rows.Close()
	if rows.Err() != nil {
		return rows.Err()
	}
	if bestID == "" {
		best, detail = 0, "本批无可参与候选"
	}
	if bestID != "" && best >= cfg.ScoreThreshold {
		_, err = tx.Exec(ctx, `UPDATE events SET chat_pending=true,qq_selected_at=now(),qq_participation_score=$2,qq_participation_detail=$3 WHERE id=$1`, bestID, best, detail)
		slog.InfoContext(ctx, "群聊候选通过参与度打分，交由机器人自主决定是否接话", "group", group, "score", best, "detail", detail)
	} else {
		_, err = tx.Exec(ctx, `UPDATE qq_group_activity SET suppressed_count=suppressed_count+1 WHERE thread_id=$1`, thread)
		slog.InfoContext(ctx, "群聊候选打分未达接话门槛，本批保持旁观", "group", group, "score", best, "detail", detail)
	}
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE qq_group_activity SET checked_through=$2 WHERE thread_id=$1`, thread, through); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM qq_group_queue WHERE thread_id=$1 AND seq<=$2`, thread, through)
	return err
}
