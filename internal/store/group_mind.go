package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"lunarvow/internal/worker/sticker"
)

type groupBatch struct {
	thread, target, scene string
	through               int64
	eligible              map[string]bool
	targets               map[int]string
	images                []qq.Segment
	fast, judged          bool
	threshold             int
	decision              model.GroupDecision
}

func (s *QQStore) runGroupBatch(ctx context.Context, group string, cfg qq.GroupRhythm, manual bool) error {
	b := groupBatch{eligible: map[string]bool{}, targets: map[int]string{}}
	db, stop := context.WithTimeout(ctx, 4*time.Second)
	err := pgx.BeginFunc(db, s.Pool, func(tx pgx.Tx) error { return s.inspectGroup(db, tx, group, cfg, manual, &b) })
	stop()
	if err != nil || b.thread == "" {
		return err
	}
	if len(b.targets) > 0 {
		call, cancel := context.WithTimeout(ctx, 18*time.Second)
		s.directGroup(call, &b)
		cancel()
	}
	db, stop = context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	return pgx.BeginFunc(db, s.Pool, func(tx pgx.Tx) error { return b.apply(db, tx) })
}

func (b *groupBatch) social(ctx context.Context, tx pgx.Tx, cfg qq.GroupRhythm) error {
	var since float64
	var bot, people, ignored int
	var note string
	err := tx.QueryRow(ctx, `UPDATE qq_group_activity SET
 ignored_streak=ignored_streak+CASE WHEN last_proactive_reply_at<=now()-interval '3 minutes' THEN 1 ELSE 0 END,
 last_proactive_reply_at=CASE WHEN last_proactive_reply_at>now()-interval '3 minutes' THEN last_proactive_reply_at END
 WHERE thread_id=$1 RETURNING ignored_streak,CASE WHEN watch_note_updated_at>now()-interval '15 minutes' THEN watch_note ELSE '' END`, b.thread).Scan(&ignored, &note)
	if err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `SELECT coalesce(extract(epoch FROM(now()-max(d.confirmed_at))),1000000)::float8,
 count(*) FILTER(WHERE d.confirmed_at>now()-interval '10 minutes'),
 (SELECT count(*) FROM events WHERE thread_id=$1 AND kind='qq_message' AND received_at>now()-interval '10 minutes')
 FROM actions a JOIN rsi_deliveries d ON d.action_id=a.id WHERE a.thread_id=$1 AND a.operation='send_group_msg'`, b.thread).Scan(&since, &bot, &people)
	if err != nil {
		return err
	}
	share := float64(bot) / float64(max(1, bot+people))
	b.threshold = qq.EffectiveThreshold(cfg.ScoreThreshold, share, time.Duration(since)*time.Second, ignored)
	b.scene = fmt.Sprintf("十分钟发言占比 %.2f，距上次发言 %.0f 秒，连续无人回应 %d 次。上轮观察：%s\n", share, since, ignored, note)
	return nil
}

func (s *QQStore) loadGroupScene(ctx context.Context, tx pgx.Tx, b *groupBatch) error {
	var interests string
	if err := tx.QueryRow(ctx, `SELECT coalesce(string_agg(label,'、'),'') FROM qq_interests WHERE source_id=$1 AND active`, s.SourceID).Scan(&interests); err != nil {
		return err
	}
	b.scene += "公开兴趣：" + interests + "\n"
	rows, err := tx.Query(ctx, `WITH scene AS (
 SELECT e.id::text AS id,e.received_at AS sent,e.seq,coalesce(nullif(q.sender_name,''),'群友·'||right(e.actor_id,4)) AS speaker,
 CASE WHEN q.sender_is_friend AND r.score>=90 THEN '挚友' WHEN q.sender_is_friend AND r.score>=60 THEN '熟人' ELSE '普通群友' END AS tier,
 left(q.text_body,450) AS body,q.segments,q.reply_to_message_id IS NOT NULL AS quoted
 FROM events e JOIN qq_messages q ON q.event_id=e.id LEFT JOIN qq_relations r ON r.source_id=e.source_id AND r.actor_id=e.actor_id
 WHERE e.thread_id=$1 AND e.seq<=$2 AND e.kind='qq_message' AND NOT q.anonymous AND coalesce(r.score,5)>=0
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
 UNION ALL
 SELECT '',d.confirmed_at,e.seq,'自己','',left(coalesce((SELECT string_agg(seg#>>'{data,text}','' ORDER BY idx) FROM jsonb_array_elements(o.payload->'message') WITH ORDINALITY part(seg,idx) WHERE seg->>'type'='text'),'[表情]'),450),'[]'::jsonb,false
 FROM actions a JOIN events e ON e.id=a.event_id JOIN outbox o ON o.action_id=a.id JOIN rsi_deliveries d ON d.action_id=a.id
 WHERE a.thread_id=$1 AND a.operation='send_group_msg' AND o.status='confirmed' AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
 ORDER BY sent DESC,seq DESC LIMIT 22)
 SELECT id,extract(epoch FROM now()-sent)::int,speaker,tier,body,segments,quoted FROM scene ORDER BY sent,seq`, b.thread, b.through)
	if err != nil {
		return err
	}
	defer rows.Close()
	for i := 1; rows.Next(); i++ {
		var id, name, tier, body, markers string
		var age int
		var segments []qq.Segment
		var quoted bool
		if err = rows.Scan(&id, &age, &name, &tier, &body, &segments, &quoted); err != nil {
			return err
		}
		if b.eligible[id] {
			b.targets[i] = id
			markers += " 候选"
		}
		if quoted {
			markers += " 引用"
		}
		for _, seg := range segments {
			if seg.Type == "at" {
				markers += " @群友"
				if seg.Data["qq"] == s.Account {
					markers += "(你)"
				}
			}
			if ref, ok := sticker.Preview(seg); ok && b.eligible[id] && len(b.images) < 4 {
				b.images = append(b.images, ref)
				markers += fmt.Sprintf(" 图%d", len(b.images))
			}
		}
		b.scene += fmt.Sprintf("[#%d] %d秒前 %s %s%s：%s\n", i, age, qq.CleanName(name), tier, markers, body)
	}
	return rows.Err()
}

func (s *QQStore) directGroup(ctx context.Context, b *groupBatch) {
	var images []string
	if s.GroupImage != nil {
		for i, ref := range b.images {
			if data, err := s.GroupImage(ctx, ref); err == nil && data != "" {
				images = append(images, data)
				b.scene += fmt.Sprintf("附件%d对应图%d\n", len(images), i+1)
			}
		}
	}
	d, err := s.JudgeGroup(ctx, b.scene, images)
	if err != nil || d.Action != "stay_silent" && b.targets[d.Target] == "" {
		return
	}
	b.target, b.decision, b.judged = b.targets[d.Target], d, true
}

func (b *groupBatch) apply(ctx context.Context, tx pgx.Tx) error {
	d := b.decision
	send := b.target != "" && d.Action != "stay_silent" && (b.fast || d.Willingness >= b.threshold)
	tag, err := tx.Exec(ctx, `UPDATE qq_group_activity g SET watch_note=CASE WHEN $3 THEN left($4,300) ELSE watch_note END,
 watch_note_updated_at=CASE WHEN $3 THEN now() ELSE watch_note_updated_at END,
 suppressed_count=suppressed_count+CASE WHEN $5 THEN 0 ELSE 1 END
 WHERE thread_id=$1 AND checked_through=$2 AND active_until>now() AND `+familiarGroup, b.thread, b.through, b.judged, d.Watch, send)
	if err != nil || tag.RowsAffected() == 0 || !send {
		return err
	}
	if d.Action == "sticker_only" {
		d.Angle += " 表情意图：" + d.Sticker
	}
	_, err = tx.Exec(ctx, `UPDATE events e SET chat_pending=true,qq_selected_at=now(),qq_participation_score=$2,
 qq_participation_detail=left($3,300),qq_participation_action=$4,qq_participation_angle=$5,qq_participation_thought=$6
 WHERE e.id=$1 AND e.qq_observed AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
 AND NOT EXISTS(SELECT FROM qq_relations r WHERE r.source_id=e.source_id AND r.actor_id=e.actor_id AND r.score<0)
 AND NOT EXISTS(SELECT FROM events newer WHERE newer.thread_id=e.thread_id AND newer.seq>$7 AND newer.kind='qq_message' AND NOT newer.qq_observed)`, b.target, d.Willingness, d.Action+" "+d.Thought, d.Action, d.Angle, d.Thought, b.through)
	return err
}

func (s *QQStore) NewGroupMessages(ctx context.Context, t *Turn) (string, error) {
	var recent string
	err := s.Pool.QueryRow(ctx, `SELECT coalesce(string_agg(body,E'\n' ORDER BY seq),'') FROM (
 SELECT e.seq,coalesce(q.sender_name,'群友')||'：'||left(q.text_body,350)||CASE WHEN q.segments @> '[{"type":"image"}]' THEN '[图片]' ELSE '' END AS body
 FROM events e JOIN qq_messages q ON q.event_id=e.id WHERE e.thread_id=$1 AND e.seq>$2 AND e.kind='qq_message' AND NOT q.anonymous
 AND ((length(btrim(q.text_body))>=2 AND btrim(q.text_body,' 哈呵嗯哦啊!?！？。，、~～')<>'') OR q.segments @> '[{"type":"image"}]' OR q.segments @> '[{"type":"forward"}]')
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
 AND NOT EXISTS(SELECT FROM qq_relations r WHERE r.source_id=e.source_id AND r.actor_id=e.actor_id AND r.score<0)
 ORDER BY e.seq DESC LIMIT 20) newer`, t.Thread, t.Watermark).Scan(&recent)
	return strings.TrimSpace(recent), err
}
func (s *QQStore) MarkGroupStale(ctx context.Context, t *Turn) error {
	_, err := s.Pool.Exec(ctx, `UPDATE qq_group_activity SET watch_note='刚才的回复已过时，留意新进展，避免重复。',watch_note_updated_at=now() WHERE thread_id=$1`, t.Thread)
	return err
}
