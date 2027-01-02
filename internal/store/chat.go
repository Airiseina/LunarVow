package store

import (
	"context"
	"encoding/json"
	"errors"
	"lunarvow/internal/memory"
	"lunarvow/internal/memory/retriever"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/model"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
	"lunarvow/internal/task"
	"lunarvow/internal/worker/sticker"
)

type Turn struct {
	VideoShare                               *qq.VideoShare
	VideoCandidates                          []qq.VideoCard
	VideoFeed, VideoReply                    string
	ScheduledVideo                           *qq.VideoCard
	ParticipationAction, ParticipationAngle  string
	EventIDs                                 []string
	ID, Thread, Event                        string
	Message                                  qq.Message
	Watermark                                int64
	Fence                                    int64
	Deadline                                 *time.Time
	MemoryEpoch                              int64
	Lookup                                   task.SearchEvidence
	lookupID, lookupRevision                 int64
	EventKind, ScheduleKind, ScheduleSummary string
	Proactive                                bool
	ParticipationScore                       int
	SendMedia                                bool
	UserSentSticker                          bool
	StickerHintInjected                      bool
	GroupNames                               map[string]string
	received                                 time.Time
	topic                                    topicReference
}

// Accept already holds the thread lock; command authorization is independent of the model.
func (s *QQStore) acceptChat(ctx context.Context, tx pgx.Tx, event string) error {
	_, err := tx.Exec(ctx, `UPDATE events SET chat_pending=true WHERE id=$1`, event)
	return err
}

func (s *QQStore) ClaimTurn(ctx context.Context, worker string, allowProactive ...bool) (*Turn, error) {
	background := len(allowProactive) > 0 && allowProactive[0]
	if _, err := s.Pool.Exec(ctx, `UPDATE turns SET status=CASE WHEN deadline_at<=now() THEN 'expired' ELSE 'failed' END,
        outcome_code=CASE WHEN deadline_at<=now() THEN 'deadline' ELSE 'lease_expired' END,lease_owner=NULL,lease_until=NULL
        WHERE status='running' AND lease_until<=now() AND input_event_id IN (SELECT id FROM events WHERE source_id=$1)`, s.SourceID); err != nil {
		return nil, err
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE events e SET chat_pending=false FROM threads t
        WHERE t.id=e.thread_id AND t.kind='group' AND e.source_id=$1 AND e.chat_pending
        AND COALESCE(e.qq_selected_at,e.received_at)+CASE WHEN e.qq_observed THEN interval '120 seconds' ELSE interval '180 seconds' END<=now()`, s.SourceID); err != nil {
		return nil, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	t := &Turn{Fence: 1}
	var firstActor string
	var evidence []byte
	err = tx.QueryRow(ctx, `SELECT t.id::text,t.logical_key,t.kind,COALESCE(t.group_id,''),p.id::text,p.actor_id,p.seq,p.received_at,
        COALESCE(p.topic_id::text,''),COALESCE(p.quoted_event_id::text,''),COALESCE(p.quoted_action_id::text,''),
        (p.qq_observed OR p.kind IN ('qq_dm_open','qq_group_open','qq_schedule_fire')), coalesce(k.id,0),coalesce(k.input_revision,0),w.external_result::jsonb,
        CASE WHEN p.kind IN ('qq_dm_open','qq_group_open','qq_schedule_fire') THEN p.proactive_until WHEN k.id IS NOT NULL THEN k.deadline_at WHEN t.kind='group' THEN COALESCE(p.qq_selected_at,p.received_at)+
          CASE WHEN p.qq_observed THEN interval '120 seconds' ELSE interval '180 seconds' END END,p.qq_participation_score,p.kind,p.qq_participation_action,p.qq_participation_angle
        FROM threads t JOIN LATERAL(
          SELECT e.id,e.actor_id,e.seq,e.received_at,m.topic_id,m.quoted_event_id,m.quoted_action_id,e.qq_observed,e.qq_selected_at,e.kind,e.proactive_until,e.qq_participation_score,e.qq_participation_action,e.qq_participation_angle
          FROM events e LEFT JOIN qq_topic_members m ON m.event_id=e.id
          WHERE e.source_id=$1 AND e.thread_id=t.id AND e.chat_pending AND ($2 OR (NOT e.qq_observed AND e.kind NOT IN ('qq_dm_open','qq_group_open','qq_schedule_fire')))
          ORDER BY (e.qq_observed OR e.kind IN ('qq_dm_open','qq_group_open','qq_schedule_fire')),e.seq LIMIT 1
        ) p ON true
        LEFT JOIN event_assignments assignment ON assignment.event_id=p.id AND assignment.intent_part=0 AND assignment.handler='chat'
        LEFT JOIN tickets k ON k.id=assignment.ticket_id AND k.workflow='chat.lookup.v1'
        LEFT JOIN worker_states w ON w.ticket_id=k.id
        WHERE NOT EXISTS(SELECT 1 FROM turns WHERE thread_id=t.id AND status IN ('queued','running'))
        AND NOT EXISTS(SELECT 1 FROM events prior WHERE prior.thread_id=t.id AND (prior.seq<p.seq OR p.qq_observed)
          AND `+unresolvedLookup+`)
        AND EXISTS(SELECT 1 FROM sources WHERE id=$1 AND enabled)
        ORDER BY (p.qq_observed OR p.kind IN ('qq_dm_open','qq_group_open','qq_schedule_fire')),p.received_at,t.id LIMIT 1 FOR UPDATE OF t SKIP LOCKED`, s.SourceID, background).
		Scan(&t.Thread, &t.Message.ThreadKey, &t.Message.Kind, &t.Message.Group, &t.Event, &firstActor, &t.Watermark,
			&t.received, &t.topic.topicID, &t.topic.eventID, &t.topic.actionID, &t.Proactive, &t.lookupID, &t.lookupRevision, &evidence, &t.Deadline, &t.ParticipationScore, &t.EventKind, &t.ParticipationAction, &t.ParticipationAngle)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, tx.Commit(ctx)
	}
	if err != nil {
		return nil, err
	}
	if len(evidence) > 0 {
		if err = json.Unmarshal(evidence, &t.Lookup); err != nil {
			return nil, err
		}
	}
	t.Message.Actor = firstActor
	if t.EventKind == "qq_schedule_fire" {
		if err = tx.QueryRow(ctx, "SELECT kind,context_summary FROM bot_schedules WHERE fired_event_id=$1", t.Event).Scan(&t.ScheduleKind, &t.ScheduleSummary); err != nil {
			return nil, err
		}
	}
	// Private chat keeps its existing coalescing. A group turn can receive only
	// consecutive, explicit supplements to its own topic from the same sender.
	if !t.Proactive && t.lookupID == 0 {
		if err = tx.QueryRow(ctx, `WITH span AS (
          SELECT e.seq,e.actor_id,e.received_at,e.chat_pending,m.topic_id,m.basis
          FROM events e LEFT JOIN qq_topic_members m ON m.event_id=e.id
          WHERE e.source_id=$1 AND e.thread_id=$2 AND e.seq>=$3
          AND NOT EXISTS(SELECT FROM event_assignments a WHERE a.event_id=e.id AND a.ticket_id IS NOT NULL)
          AND e.seq<$3+CASE WHEN $5 THEN 3 ELSE 12 END
          AND NOT EXISTS(SELECT 1 FROM events prior WHERE prior.thread_id=e.thread_id AND prior.seq>$3 AND prior.seq<=e.seq
            AND `+unresolvedLookup+`)
        )
        SELECT COALESCE(MAX(seq),$3) FROM span WHERE chat_pending
        AND seq<COALESCE((SELECT MIN(seq) FROM span WHERE seq>$3 AND
          (actor_id<>$4 OR (NOT $5 AND topic_id IS DISTINCT FROM NULLIF($6,'')::uuid)
            OR ($5 AND (NOT chat_pending OR NULLIF($6,'') IS NULL OR topic_id IS DISTINCT FROM NULLIF($6,'')::uuid
            OR basis IS DISTINCT FROM 'supplement'
            OR received_at NOT BETWEEN $7::timestamptz-interval '2 seconds' AND $7::timestamptz+interval '2 seconds')))),
          9223372036854775807)`,
			s.SourceID, t.Thread, t.Watermark, firstActor, t.Message.Kind == "group", t.topic.topicID, t.received).Scan(&t.Watermark); err != nil {
			return nil, err
		}
	}
	if err = tx.QueryRow(ctx, `SELECT coalesce(c.text_body,q.text_body),q.sender_name,
 coalesce(q.reply_to_message_id,(SELECT reply_to_message_id FROM qq_messages WHERE event_id=$3),'')
 FROM events e JOIN qq_messages q ON q.event_id=e.id LEFT JOIN conversation_messages_cold c ON c.event_id=e.id
 WHERE e.thread_id=$1 AND e.seq=$2`, t.Thread, t.Watermark, t.Event).Scan(&t.Message.Text, &t.Message.DisplayName, &t.Message.ReplyID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if err = tx.QueryRow(ctx, `INSERT INTO turns(thread_id,input_event_id,input_actor,input_watermark,status,lease_owner,lease_until,fence,deadline_at)
        VALUES($1,$2,$3,$4,'running',$5,now()+interval '100 seconds',1,$6) RETURNING id::text`,
		t.Thread, t.Event, firstActor, t.Watermark, worker, t.Deadline).Scan(&t.ID); err != nil {
		return nil, err
	}
	if err = tx.QueryRow(ctx, `WITH claimed AS (UPDATE events SET chat_pending=false WHERE source_id=$1 AND thread_id=$2 AND chat_pending
        AND seq BETWEEN (SELECT seq FROM events WHERE id=$4) AND $3 AND (qq_observed OR kind IN ('qq_dm_open','qq_group_open','qq_schedule_fire'))=$5
        RETURNING id,seq) SELECT array_agg(id::text ORDER BY seq) FROM claimed`, s.SourceID, t.Thread, t.Watermark, t.Event, t.Proactive).Scan(&t.EventIDs); err != nil {
		return nil, err
	}
	return t, tx.Commit(ctx)
}

type historyWindow struct {
	trajectories                []DiagnosticTrajectory
	messages                    []model.Message
	firstSeq                    int64
	hasQuote                    bool
	hasTrigger                  bool
	triggerText, triggerSpeaker string
	triggerDirection            string
}

// Resolve just the direct quote. A confirmed bot card can have no chat turn
// (a bound QQ share), and its Ark fields live outside the history text.
func (s *QQStore) addQuotedVideos(ctx context.Context, t *Turn) error {
	var quoted qq.Message
	var title string
	err := s.Pool.QueryRow(ctx, `SELECT body,segments,title FROM (
 SELECT coalesce(c.text_body,q.text_body) AS body,coalesce(c.segments,q.segments) AS segments,'' AS title,false AS bot
 FROM qq_messages q JOIN events e ON e.id=q.event_id LEFT JOIN conversation_messages_cold c ON c.event_id=e.id
 WHERE e.source_id=$1 AND e.thread_id=$2 AND q.platform_message_id=$3 AND e.seq<$4 AND NOT q.anonymous
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
 AND NOT EXISTS(SELECT FROM event_assignments x WHERE x.event_id=e.id AND x.handler NOT IN ('chat','task'))
 UNION ALL
 SELECT coalesce(o.payload#>>'{qq_video,webUrl}',c.segments#>>'{0,data,text}',o.payload#>>'{message,0,data,text}',''),
 '[]'::jsonb,coalesce(o.payload#>>'{qq_video,title}',''),true
 FROM actions a JOIN outbox o ON o.action_id=a.id JOIN events e ON e.id=a.event_id
 JOIN threads th ON th.id=a.thread_id LEFT JOIN turns tr ON tr.id=a.turn_id
 LEFT JOIN conversation_replies_cold c ON c.action_id=a.id
 WHERE a.source_id=$1 AND a.thread_id=$2 AND e.source_id=$1 AND e.thread_id=$2 AND e.seq<$4 AND o.status='confirmed'
 AND (o.platform_message_id=$3 OR EXISTS(SELECT FROM message_anchors anchor
 WHERE anchor.source_id=$1 AND anchor.thread_id=$2 AND anchor.platform_message_id=$3 AND anchor.action_id=a.id))
 AND NOT EXISTS(SELECT FROM events input JOIN memory_hidden_events h ON h.event_id=input.id
 WHERE input.thread_id=$2 AND input.seq BETWEEN e.seq AND coalesce(tr.input_watermark,e.seq))
 AND `+validMemoryReferences+`
 ) refs ORDER BY bot DESC LIMIT 1`, s.SourceID, t.Thread, t.Message.ReplyID, t.Watermark).
		Scan(&quoted.Text, &quoted.Segments, &title)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	refs := qq.ExtractBilibiliVideoRefs(quoted)
	if len(refs) > 0 && title != "" {
		refs[0].Title = title
	}
	t.Message.VideoCards = qq.ExtractBilibiliVideoRefs(qq.Message{VideoCards: append(t.Message.VideoCards, refs...)})
	return nil
}

func (s *QQStore) readChatHistory(ctx context.Context, t *Turn, coldBefore int64, includeLatestReply ...bool) (historyWindow, error) {
	cutoff := t.received.Add(-topicWarmWindow)
	if t.Message.Kind == "group" {
		cutoff = t.received.Add(-10 * time.Minute)
	}
	limit := 16
	if t.Message.Kind == "dm" {
		limit = 20
		cutoff = t.received.Add(-6 * time.Hour)
	}
	opener := t.Proactive && t.Message.Kind == "dm"
	if opener {
		cutoff = t.received.Add(-24 * time.Hour)
	}
	if opener {
		limit = 10
	} else if coldBefore > 0 {
		limit = 6
	}
	rows, err := s.Pool.Query(ctx, `WITH RECURSIVE topology(event_id,depth,path) AS (
 SELECT $5::uuid,0,ARRAY[$5::uuid]
 UNION ALL
 SELECT ref.event_id,walk.depth+1,walk.path||ref.event_id FROM topology walk
 JOIN qq_messages q ON q.event_id=walk.event_id LEFT JOIN qq_topic_members tm ON tm.event_id=q.event_id
 LEFT JOIN conversation_messages_cold cold ON cold.event_id=q.event_id
 CROSS JOIN LATERAL (
  SELECT tm.quoted_event_id AS event_id WHERE tm.quoted_event_id IS NOT NULL
  UNION SELECT a.event_id FROM actions a WHERE a.id=tm.quoted_action_id AND a.source_id=$1 AND a.thread_id=$2
  UNION SELECT original.id FROM qq_messages target JOIN events original ON original.id=target.event_id
   WHERE target.platform_message_id=q.reply_to_message_id AND original.thread_id=$2 AND original.source_id=$1
  UNION SELECT a.event_id FROM message_anchors anchor
   JOIN actions a ON (a.id=anchor.action_id OR (anchor.action_id IS NULL AND EXISTS(SELECT FROM outbox legacy WHERE legacy.action_id=a.id AND legacy.platform_message_id=anchor.platform_message_id)))
    AND a.thread_id=anchor.thread_id AND a.source_id=anchor.source_id
   JOIN outbox o ON o.action_id=a.id WHERE anchor.thread_id=$2 AND anchor.source_id=$1 AND anchor.platform_message_id=q.reply_to_message_id AND o.status='confirmed'
 ) ref WHERE walk.depth<5 AND NOT ref.event_id=ANY(walk.path)
), social AS (
 SELECT e.id FROM events e JOIN qq_messages q ON q.event_id=e.id
 JOIN qq_messages trigger ON trigger.event_id=$5
 WHERE $4 AND e.thread_id=$2 AND e.received_at>=$15::timestamptz-interval '5 minutes' AND e.seq<=$3
 AND (q.segments @> jsonb_build_array(jsonb_build_object('type','at','data',jsonb_build_object('qq',$14::text)))
 OR (EXISTS(SELECT FROM jsonb_array_elements(trigger.segments) seg WHERE seg->>'type'='at' AND seg#>>'{data,qq}'=e.actor_id AND e.actor_id<>$17::text)))
), entries AS (
        SELECT e.seq,0 AS offset_order,'user' AS role,
			left(q.text_body,1600) AS body,
            e.id AS event_id,NULL::uuid AS action_id,tm.topic_id,e.received_at
        FROM events e JOIN LATERAL (
          SELECT hot.text_body,hot.segments FROM qq_messages hot WHERE hot.event_id=e.id AND (hot.text_body<>'' OR hot.segments<>'[]')
          UNION ALL SELECT cold.text_body,cold.segments FROM conversation_messages_cold cold WHERE cold.event_id=e.id AND NOT EXISTS(SELECT FROM qq_messages hot WHERE hot.event_id=e.id AND (hot.text_body<>'' OR hot.segments<>'[]'))
        ) q ON true
        LEFT JOIN qq_topic_members tm ON tm.event_id=e.id
        WHERE e.source_id=$1 AND e.thread_id=$2 AND e.seq<=$3 AND $13::boolean IS NOT NULL AND (NOT e.qq_observed OR $4 OR e.id=$5)
		AND (btrim(q.text_body,E' \t\r\n')<>'' OR q.segments @> '[{"type":"image"}]' OR q.segments @> '[{"type":"mface"}]' OR q.segments @> '[{"type":"forward"}]' OR q.segments @> '[{"type":"face"}]' OR q.segments @> '[{"type":"bilibili_video"}]' OR q.segments @> '[{"type":"poke"}]')
        AND NOT EXISTS(SELECT 1 FROM memory_hidden_events mh WHERE mh.event_id=e.id)
        AND (NOT EXISTS(SELECT 1 FROM event_assignments a WHERE a.event_id=e.id AND a.handler<>'chat')
          OR EXISTS(SELECT 1 FROM tickets k JOIN actions a ON a.ticket_id=k.id JOIN outbox o ON o.action_id=a.id
                    WHERE k.origin_event_id=e.id AND k.workflow='chat.lookup.v1' AND o.status='confirmed'))
        UNION ALL
		SELECT tr.input_watermark,1,'assistant',`+assistantHistoryBody+`,
            first.id,a.id,tm.topic_id,first.received_at FROM turns tr
        JOIN threads th ON th.id=tr.thread_id
        JOIN events first ON first.id=tr.input_event_id LEFT JOIN qq_topic_members tm ON tm.event_id=first.id
        JOIN actions a ON a.turn_id=tr.id JOIN outbox o ON o.action_id=a.id
		LEFT JOIN qq_media_items m ON m.id=a.qq_media_id
        LEFT JOIN conversation_replies_cold c ON c.action_id=a.id
        WHERE tr.thread_id=$2 AND a.source_id=$1 AND (tr.input_watermark<$3 OR ($18 AND tr.input_watermark=$3)) AND o.status='confirmed'
        AND `+validMemoryReferences+`
        AND NOT EXISTS(SELECT FROM memory_hidden_events mh WHERE mh.event_id=first.id)
        UNION ALL
		SELECT e.seq,1,'assistant',`+assistantHistoryBody+`,
            e.id,a.id,tm.topic_id,e.received_at
        FROM tickets k JOIN events e ON e.id=k.origin_event_id JOIN actions a ON a.ticket_id=k.id JOIN outbox o ON o.action_id=a.id
		LEFT JOIN qq_media_items m ON m.id=a.qq_media_id
        LEFT JOIN qq_topic_members tm ON tm.event_id=e.id LEFT JOIN conversation_replies_cold c ON c.action_id=a.id
        WHERE k.thread_id=$2 AND k.source_id=$1 AND k.workflow='chat.lookup.v1' AND a.turn_id IS NULL AND (e.seq<$3 OR ($18 AND e.seq=$3)) AND o.status='confirmed'
        AND NOT EXISTS(SELECT 1 FROM memory_hidden_events mh WHERE mh.event_id=e.id)
        UNION ALL
		SELECT e.seq,1,'assistant',`+assistantHistoryBody+`,e.id,a.id,NULL::uuid,e.received_at
        FROM events e JOIN actions a ON a.event_id=e.id JOIN outbox o ON o.action_id=a.id
        LEFT JOIN qq_media_items m ON m.id=a.qq_media_id LEFT JOIN conversation_replies_cold c ON c.action_id=a.id
        WHERE e.source_id=$1 AND e.thread_id=$2 AND e.seq<$3 AND a.turn_id IS NULL AND o.status='confirmed'
          AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
          AND ((e.kind='qq_video_forward' AND e.id IN (SELECT event_id FROM topology))
            OR (NOT $4 AND e.kind IN ('qq_dm_open','qq_group_open','qq_schedule_fire') AND a.qq_proactive='dm'
              AND NOT EXISTS(SELECT 1 FROM events newer WHERE newer.thread_id=e.thread_id AND newer.kind='qq_message'
                AND newer.seq>e.seq AND newer.seq<(SELECT seq FROM events WHERE id=$5))))
        ), marked AS (
          SELECT *,COALESCE(CASE WHEN $9<>'' THEN action_id=NULLIF($9,'')::uuid
              ELSE action_id IS NULL AND event_id=NULLIF($8,'')::uuid END,false) AS quoted
          FROM entries WHERE body IS NOT NULL
        )
        SELECT role,body,seq,quoted,event_id=$5 AND action_id IS NULL,
          CASE WHEN $4 THEN coalesce((SELECT CASE WHEN q.anonymous THEN '匿名群友' ELSE q.sender_name END FROM qq_messages q WHERE q.event_id=chosen.event_id),'')
            ELSE '' END,event_id::text,received_at,
 (event_id IN(SELECT event_id FROM topology) OR event_id IN(SELECT id FROM social) OR EXISTS(SELECT FROM events e WHERE e.id=chosen.event_id AND e.actor_id=$14 AND e.received_at>=$15::timestamptz-interval '120 seconds')),
 coalesce(topic_id=NULLIF($6,'')::uuid,false),EXISTS(SELECT FROM events e WHERE e.id=chosen.event_id AND e.actor_id=$14),coalesce(topic_id::text,'') FROM (
          SELECT role,CASE WHEN $10::bigint>0 THEN left(body,140) ELSE body END AS body,seq,offset_order,quoted,event_id,action_id,received_at,topic_id
          FROM marked WHERE CASE WHEN $12 THEN received_at>=$7 AND EXISTS(SELECT FROM events e WHERE e.id=marked.event_id AND (e.kind IN ('qq_dm_open','qq_schedule_fire') OR `+eligibleMemoryEvent+`))
			WHEN $10>0
            THEN topic_id=NULLIF($6,'')::uuid AND (seq<$10 OR quoted)
              AND EXISTS(SELECT 1 FROM events e WHERE e.id=marked.event_id AND `+eligibleMemoryEvent+`)
            ELSE event_id=$5 OR received_at>=$7 OR event_id IN (SELECT event_id FROM topology) END
          ORDER BY (event_id=$5) DESC,(event_id IN (SELECT event_id FROM topology)) DESC,
 CASE WHEN NOT $4 AND $10=0 AND NOT $12 THEN seq END DESC,
 (event_id IN (SELECT id FROM social)) DESC,
 (EXISTS(SELECT FROM events e WHERE e.id=marked.event_id AND e.actor_id=$14 AND e.received_at>=$15::timestamptz-interval '120 seconds')) DESC,
 (0.35*CASE WHEN topic_id=NULLIF($6,'')::uuid THEN 1 ELSE 0 END+
  0.20*CASE WHEN EXISTS(SELECT FROM events e WHERE e.id=marked.event_id AND e.actor_id=$14) THEN 1 ELSE 0 END+
  0.25*exp(-greatest(0,extract(epoch FROM ($15::timestamptz-received_at)))/900)+
  0.20*CASE WHEN strpos(lower(body),lower($16))>0 THEN 1 ELSE 0 END) DESC,
 seq DESC,offset_order DESC LIMIT $11
        ) chosen ORDER BY seq DESC,offset_order DESC`,
		s.SourceID, t.Thread, t.Watermark, t.Message.Kind == "group", t.Event, t.topic.topicID, cutoff,
		t.topic.eventID, t.topic.actionID, coldBefore, func() int {
			if t.Message.Kind == "group" && coldBefore == 0 {
				return 48
			}
			return limit
		}(), opener, t.Proactive && t.Message.Kind == "group", t.Message.Actor, t.received, t.Message.Text, s.Account, len(includeLatestReply) > 0 && includeLatestReply[0])
	if err != nil {
		return historyWindow{}, err
	}
	defer rows.Close()

	type candidate struct {
		topic                                       string
		m                                           model.Message
		seq                                         int64
		quoted, trigger, hard, sameTopic, sameActor bool
		score                                       float64
	}
	var candidates []candidate
	var docs []memory.Fact
	query := t.Message.Text
	for rows.Next() {
		var c candidate
		if err = rows.Scan(&c.m.Role, &c.m.Text, &c.seq, &c.quoted, &c.trigger, &c.m.Speaker, &c.m.EventID, &c.m.Timestamp, &c.hard, &c.sameTopic, &c.sameActor, &c.topic); err != nil {
			return historyWindow{}, err
		}
		c.m.OriginalText = c.m.Text
		if c.trigger {
			query = c.m.Text
		}
		candidates = append(candidates, c)
		docs = append(docs, memory.Fact{ID: int64(len(candidates)), Body: c.m.Text})
	}
	if err = rows.Err(); err != nil {
		return historyWindow{}, err
	}
	rows.Close()
	ids := []string{}
	for _, c := range candidates {
		if !opener {
			ids = append(ids, c.m.EventID)
		}
	}
	social, err := loadSocialContext(ctx, s.Pool, s.SourceID, t.Thread, s.Account, ids, t.GroupNames)
	if err != nil {
		return historyWindow{}, err
	}
	filtered := candidates[:0]
	for _, c := range candidates {
		if t.Message.Kind == "group" && !mainGroupCandidate(t.Proactive, c.trigger, c.quoted, c.hard, c.sameTopic, c.sameActor) {
			continue
		}
		if opener {
			filtered = append(filtered, c)
			continue
		}
		meta := social[c.m.EventID]
		if c.m.Role == "user" {
			if t.Message.Kind == "group" {
				c.m.Speaker = meta.Speaker
			}
			// A DM may coalesce a share and a later question. Keep only
			// references from this turn, before sticker context replaces Segments.
			if coldBefore == 0 && (c.trigger || slices.Contains(t.EventIDs, c.m.EventID)) {
				t.Message.VideoCards = qq.ExtractBilibiliVideoRefs(qq.Message{VideoCards: t.Message.VideoCards, Text: c.m.Text, Segments: meta.Segments})
			}
			c.m.Text = renderSocial(c.m.Text, meta, t.Message.Kind == "group")
			if c.trigger {
				t.Message.Segments = meta.Segments
			}
		} else {
			c.m.Text = projectAssistantHistory(c.m.Text, c.m.Speaker, meta)
			c.m.Speaker = ""
		}
		c.m.OriginalText = c.m.Text
		filtered = append(filtered, c)
	}
	if coldBefore == 0 && !opener && t.Message.ReplyID != "" {
		if err := s.addQuotedVideos(ctx, t); err != nil {
			return historyWindow{}, err
		}
	}
	candidates = filtered
	docs = nil
	for i, c := range candidates {
		docs = append(docs, memory.Fact{ID: int64(i + 1), Body: c.m.Text})
	}
	if t.Message.Kind == "group" && coldBefore == 0 {
		lexical := map[int64]float64{}
		for _, v := range retriever.KeywordScores(query, docs) {
			lexical[v.ID] = v.Score / (1 + v.Score)
		}
		for i := range candidates {
			c := &candidates[i]
			c.score = .25*math.Exp(-max(0, t.received.Sub(c.m.Timestamp).Seconds())/900) + .20*lexical[int64(i+1)]
			if c.sameActor {
				c.score += .20
			}
			if c.sameTopic {
				c.score += .35
			}
		}
		sort.SliceStable(candidates, func(i, j int) bool {
			a, b := candidates[i], candidates[j]
			if a.trigger != b.trigger {
				return a.trigger
			}
			if a.hard != b.hard {
				return a.hard
			}
			return a.score > b.score
		})
		candidates = candidates[:min(limit, len(candidates))]
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.seq != b.seq {
			return a.seq > b.seq
		}
		return a.m.Role == "assistant" && b.m.Role != "assistant"
	})
	var window historyWindow
	remaining := 9000
	for _, c := range candidates {
		m := c.m
		if m.Speaker != "" {
			m.Text = "[" + m.Speaker + " " + m.Timestamp.In(beijing).Format("15:04") + "]: " + m.Text
		}
		if len(m.Text) > remaining {
			break
		}
		remaining -= len(m.Text)
		m.Kind = "dialogue"
		if opener {
			m.Kind = "context"
			label := "仅供避免重复，禁止接续或回复：user "
			if m.Role == "assistant" {
				label = "你之前已发过（严禁重复相同或相近话题/措辞）：assistant "
			}
			m.Text = prompt.Background("recent_dm", "history", "untrusted", label+m.Text)
			m.Role = "user"
		}
		window.messages = append(window.messages, m)
		window.trajectories = append(window.trajectories, DiagnosticTrajectory{Role: m.Role, Speaker: m.Speaker, Body: trajectoryBody(m.OriginalText, 240), ReceivedAt: m.Timestamp, Track: "main", TopicID: c.topic, InTopology: c.hard})
		window.firstSeq = c.seq
		window.hasQuote = window.hasQuote || c.quoted
		if c.trigger {
			window.hasTrigger = true
			window.triggerText = m.OriginalText
			window.triggerSpeaker = m.Speaker
			window.triggerDirection = socialDirection(social[m.EventID])
		}
	}
	for i, j := 0, len(window.messages)-1; i < j; i, j = i+1, j-1 {
		window.messages[i], window.messages[j] = window.messages[j], window.messages[i]
		window.trajectories[i], window.trajectories[j] = window.trajectories[j], window.trajectories[i]
	}

	if t.Message.Kind == "dm" && !opener && len(window.messages) > 0 {
		now := time.Now()
		if !window.messages[0].Timestamp.IsZero() {
			window.messages[0].Text = historyTimeAnchor(window.messages[0].Timestamp, now) + "\n" + window.messages[0].Text
		}
		for i := 1; i < len(window.messages); i++ {
			previous, current := window.messages[i-1].Timestamp, window.messages[i].Timestamp
			if current.Sub(previous) >= 5*time.Minute || current.In(beijing).Format("2006-01-02") != previous.In(beijing).Format("2006-01-02") {
				window.messages[i].Text = historyTimeGapAnchor(previous, current, now) + "\n" + window.messages[i].Text
			}
		}
	}
	if t.Proactive && t.Message.Kind == "group" && coldBefore == 0 && window.hasTrigger {
		current := social[t.Event]
		window.messages = groupTranscript(window.messages, botName(current.Names, s.Account), window.triggerSpeaker, window.triggerDirection, addressedToBot(current))
	}
	return window, rows.Err()
}

func projectAssistantHistory(text, originalSpeaker string, meta socialContext) string {
	speakers := []string{originalSpeaker, qq.CleanName(originalSpeaker), meta.Speaker}
	if meta.Actor != "" {
		speakers = append(speakers, "群友·"+memberSuffix(meta.Actor))
		if originalSpeaker != "" {
			speakers = append(speakers, originalSpeaker+"·"+memberSuffix(meta.Actor))
		}
	}
	return cleanAssistantHistory(text, speakers...)
}

// Only the exact historical recipient annotation is removed, in this read
// projection. The immutable reply ledger and ordinary user text are untouched.
func cleanAssistantHistory(text string, speakers ...string) string {
	for {
		cleaned := false
		for _, speaker := range speakers {
			if speaker == "" {
				continue
			}
			prefix := "[你回复 " + speaker + "]"
			if !strings.HasPrefix(text, prefix) {
				continue
			}
			rest := strings.TrimLeft(strings.TrimPrefix(text, prefix), " \t")
			if strings.HasPrefix(rest, ":") {
				rest = strings.TrimPrefix(rest, ":")
			} else if strings.HasPrefix(rest, "：") {
				rest = strings.TrimPrefix(rest, "：")
			} else {
				continue
			}
			text = strings.TrimLeft(rest, " \t")
			cleaned = true
			break
		}
		if !cleaned {
			return text
		}
	}
}

// Each record retains its event identity until image attachment. AssembleChat
// joins these records into one objective transcript input after images load.
func groupTranscript(history []model.Message, bot, speaker, direction string, addressed bool) []model.Message {
	for i := range history {
		m := &history[i]
		if m.Role == "assistant" {
			m.Speaker = bot + "(你)"
			m.Text = "[" + m.Speaker + " " + m.Timestamp.In(beijing).Format("15:04") + "]: " + m.Text
		}
		m.Kind = "group_transcript"
	}
	if len(history) > 0 {
		history[0].Text = "【客观第三人称群聊实录】\n" + history[0].Text
		last := &history[len(history)-1]
		instruction := "对方并未 @你/引用你，请以第三人群友视角判断是否自然插嘴或输出「保持沉默」。"
		if addressed {
			instruction = "对方正在与你接话，请结合群聊实录判断是否自然回应或输出「保持沉默」。"
		}
		last.Text += "\n【当前候选消息】发言人：" + speaker + "；实际对象：" + direction + "。" + instruction
	}
	return history
}

const assistantMediaSuffix = `CASE WHEN a.qq_media_attached OR EXISTS(SELECT FROM jsonb_array_elements(CASE WHEN jsonb_typeof(o.payload->'message')='array' THEN o.payload->'message' ELSE '[]'::jsonb END) seg WHERE seg->>'type' IN ('image','mface','face')) THEN
 CASE WHEN coalesce(nullif(m.tag,''),m.tags[1],'')<>'' THEN ' [[sticker:'||left(coalesce(nullif(m.tag,''),m.tags[1]),40)||']]' ELSE ' [[sticker:表情]]' END ELSE '' END`

const assistantHistoryBody = `nullif(btrim(left(coalesce((SELECT string_agg(seg#>>'{data,text}','' ORDER BY idx) FROM jsonb_array_elements(CASE WHEN jsonb_typeof(coalesce(c.segments,o.payload->'message'))='array' THEN coalesce(c.segments,o.payload->'message') ELSE '[]'::jsonb END) WITH ORDINALITY part(seg,idx) WHERE seg->>'type'='text'),''),1200)||` + assistantMediaSuffix + `),'')`

func (s *QQStore) TurnRunning(ctx context.Context, t *Turn) bool {
	var running bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM turns WHERE id=$1 AND fence=$2 AND status='running'
      AND lease_until>now() AND (deadline_at IS NULL OR deadline_at>now()))`, t.ID, t.Fence).Scan(&running)
	return err == nil && running
}
func (s *QQStore) FinishTurn(ctx context.Context, t *Turn, text, code string, p qq.Policy) error {
	text, wantPoke, stickerQuery := participationIntent(t.ParticipationAction, t.ParticipationAngle, text)
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT id FROM threads WHERE id=$1 FOR UPDATE`, t.Thread); err != nil {
		return err
	}
	var status string
	if t.MemoryEpoch != 0 {
		epoch, err := currentMemory(ctx, tx, s.scope(t.Thread, t.Message), true)
		if err != nil {
			return err
		}
		refs, err := memoryReferencesCurrent(ctx, tx, t.ID, false)
		if err != nil {
			return err
		}
		if epoch != t.MemoryEpoch || !refs {
			text, stickerQuery = "", ""
			code = "memory_scope_changed"
		}
	}
	err = tx.QueryRow(ctx, `UPDATE turns SET status=CASE WHEN deadline_at<=clock_timestamp() THEN 'expired'
        WHEN $3<>'' THEN 'failed' ELSE 'completed' END,
        outcome_code=CASE WHEN deadline_at<=clock_timestamp() THEN 'deadline' ELSE NULLIF($3,'') END, lease_owner=NULL,lease_until=NULL
        WHERE id=$1 AND fence=$2 AND status='running' AND lease_until>clock_timestamp() RETURNING status`, t.ID, t.Fence, code).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	enqueued := false
	skipReason := ""
	commit := func() error {
		if t.ScheduleKind != "" && !enqueued {
			state, reason := "skipped", "model_silence"
			if status == "expired" {
				state, reason = "expired", "turn_expired"
			} else if code != "" {
				state, reason = "failed", code
			} else if skipReason != "" {
				reason = skipReason
			}
			if _, err := tx.Exec(ctx, "UPDATE bot_schedules SET state=$2,skip_reason=$3,updated_at=now() WHERE fired_event_id=$1 AND state='firing'", t.Event, state, reason); err != nil {
				return err
			}
		}
		return tx.Commit(ctx)
	}
	if !p.CanSend(t.Message.Kind, t.Message.Group) {
		skipReason = "policy_revoked"
	}
	if status != "expired" && (text != "" || (code == "" && stickerQuery != "")) && p.CanSend(t.Message.Kind, t.Message.Group) {
		if allowed, err := s.replyAllowed(ctx, tx, t.Message.Kind, t.Message.Actor, t.Message.Group, p.CheckText(text)); err != nil || !allowed {
			if err != nil {
				return err
			}
			skipReason = "policy_revoked"
			return commit()
		}
		if t.Proactive && text != "" {
			duplicate, err := s.isRecentProactiveDuplicate(ctx, tx, t.Event, t.Thread, text)
			if err != nil {
				return err
			}
			if duplicate {
				skipReason = "recent_opening"
				if _, err = tx.Exec(ctx, `UPDATE turns SET outcome_code='recent_opening' WHERE id=$1`, t.ID); err != nil {
					return err
				}
				if _, err = tx.Exec(ctx, `DELETE FROM bot_feed_claims WHERE source_id=$1 AND owner_kind='group_open' AND owner_id=$2`, s.SourceID, t.Event); err != nil {
					return err
				}
				return commit()
			}
		}
		meta := taskReply{MemoryEpoch: t.MemoryEpoch}
		if status == "completed" && t.VideoShare != nil && text != "" &&
			(t.Message.Kind == "dm" || t.Message.Kind == "group" && t.ScheduledVideo != nil) {
			meta.Video = t.VideoShare
		}
		if t.ScheduleKind == "reminder" {
			target := t.Message.Actor
			if t.Message.Kind == "group" {
				if err = tx.QueryRow(ctx, `SELECT coalesce((SELECT creator_actor_id FROM bot_schedules WHERE fired_event_id=$1),'')`, t.Event).Scan(&target); err != nil {
					return err
				}
			}
			if qq.ID(target).Positive() {
				meta.PokeTarget = target
			}
		} else if status == "completed" && wantPoke && t.Message.Actor != "anonymous" && qq.ID(t.Message.Actor).Positive() {
			pokeBack := isPokeMessage(t.Message)
			if !pokeBack {
				if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_messages WHERE event_id=$1 AND segments @> '[{"type":"poke"}]')`, t.Event).Scan(&pokeBack); err != nil {
					return err
				}
			}
			allowed := pokeBack
			if !allowed {
				if err = tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM actions WHERE source_id=$1 AND thread_id=$2 AND qq_poke_target=$3 AND status IN ('authorized','sending','confirmed') AND created_at>now()-interval '30 minutes')`, s.SourceID, t.Thread, t.Message.Actor).Scan(&allowed); err != nil {
					return err
				}
			}
			if allowed {
				meta.PokeTarget = t.Message.Actor
			}
		}
		if t.lookupID != 0 {
			meta.Ticket, meta.Revision, meta.Kind = t.lookupID, t.lookupRevision, "result"
		}
		if t.Proactive {
			meta.Proactive = t.Message.Kind
			delivery := &QQDelivery{Proactive: t.Message.Kind, Owner: t.Message.Actor, EventID: t.Event, ThreadID: t.Thread, Group: t.Message.Group}
			if allowed, err := s.proactiveActive(ctx, tx, delivery, p); err != nil || !allowed {
				if err != nil {
					return err
				}
				skipReason = "policy_revoked"
				return commit()
			}
		}
		if meta.Video == nil && p.SendMedia && status == "completed" && t.Message.Actor != "anonymous" {
			if err = pgx.BeginFunc(ctx, tx, func(choice pgx.Tx) error {
				var pickErr error
				meta.MediaID, meta.MediaVersion, pickErr = s.chooseStickerByQuery(ctx, choice, t, stickerQuery, text == "" && stickerQuery != "", t.UserSentSticker || stickerCount(t.Message.Segments) > 0)
				return pickErr
			}); err != nil {
				meta.MediaID, meta.MediaVersion = 0, 0
			}
		}
		if text == "" && meta.MediaID == 0 {
			if stickerQuery != "" && !t.Proactive && code == "" {
				text = "图没翻到"
			} else {
				return commit()
			}
		}
		if err = s.enqueue(ctx, tx, t.Message, t.Event, t.Thread, t.ID, text, t.Deadline, meta); err != nil {
			return err
		}
		enqueued = true
	}
	return commit()
}

func participationIntent(action, angle, text string) (string, bool, string) {
	text, poke := qq.ExtractPokeIntent(text)
	text, query := sticker.ExtractIntent(text)
	switch action {
	case "sticker_only":
		if query == "" {
			if _, intent, ok := strings.Cut(angle, "表情意图："); ok {
				query = strings.TrimSpace(intent)
			}
		}
		if query != "" {
			return "", false, query
		}
		return text, false, ""
	case "poke_and_reply":
		poke = text != ""
	}
	return text, poke, query
}
