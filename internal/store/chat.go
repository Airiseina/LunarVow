package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"lunarvow/internal/task"
)

type Turn struct {
	ID, Thread, Event        string
	Message                  qq.Message
	Watermark                int64
	Fence                    int64
	Deadline                 *time.Time
	MemoryEpoch              int64
	Lookup                   task.SearchEvidence
	lookupID, lookupRevision int64
	Proactive                bool
	received                 time.Time
	topic                    topicReference
}

// Accept already holds the thread lock; command authorization is independent of the model.
func (s *QQStore) acceptChat(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread string) error {
	switch strings.TrimSpace(m.Text) {
	case "回复进度":
		var active bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM turns WHERE thread_id=$1 AND input_actor=$2 AND status='running')
            OR EXISTS(SELECT 1 FROM events WHERE thread_id=$1 AND actor_id=$2 AND chat_pending)
            OR EXISTS(SELECT FROM events prior WHERE prior.thread_id=$1 AND prior.actor_id=$2 AND `+unresolvedLookup+`)`, thread, m.Actor).Scan(&active); err != nil {
			return err
		}
		text := "当前没有你的聊天请求。"
		if active && !m.Anonymous {
			text = "你的聊天请求正在排队或生成。"
		}
		return s.enqueue(ctx, tx, m, event, thread, "", text, nil)
	case "停止回复":
		var count int64
		if !m.Anonymous {
			pending, err := tx.Exec(ctx, `UPDATE events SET chat_pending=false WHERE thread_id=$1 AND actor_id=$2 AND chat_pending`, thread, m.Actor)
			if err != nil {
				return err
			}
			active, err := tx.Exec(ctx, `UPDATE turns SET status='cancelled',outcome_code='user_cancelled',lease_owner=NULL,lease_until=NULL
               WHERE thread_id=$1 AND input_actor=$2 AND status='running'`, thread, m.Actor)
			if err != nil {
				return err
			}
			routes, err := tx.Exec(ctx, `UPDATE jobs j SET status='cancelled',lease_owner=NULL,lease_until=NULL FROM events e
				WHERE j.owner_id=e.id AND j.kind='chat_lookup_route' AND j.status IN ('queued','running') AND e.thread_id=$1 AND e.actor_id=$2`, thread, m.Actor)
			if err != nil {
				return err
			}
			lookups, err := tx.Exec(ctx, `UPDATE tickets SET state='cancelled',input_revision=input_revision+1
				WHERE thread_id=$1 AND requester=$2 AND workflow='chat.lookup.v1' AND state IN ('queued','running')`, thread, m.Actor)
			if err != nil {
				return err
			}
			count = pending.RowsAffected() + active.RowsAffected() + routes.RowsAffected() + lookups.RowsAffected()
		}
		text := "没有可取消的聊天请求。"
		if count > 0 {
			text = "已取消你的聊天请求。"
		}
		return s.enqueue(ctx, tx, m, event, thread, "", text, nil)
	default:
		_, err := tx.Exec(ctx, `UPDATE events SET chat_pending=true WHERE id=$1`, event)
		return err
	}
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
        (p.qq_observed OR p.kind='qq_dm_open'), coalesce(k.id,0),coalesce(k.input_revision,0),w.external_result::jsonb,
        CASE WHEN p.kind='qq_dm_open' THEN p.proactive_until WHEN k.id IS NOT NULL THEN k.deadline_at WHEN t.kind='group' THEN COALESCE(p.qq_selected_at,p.received_at)+
          CASE WHEN p.qq_observed THEN interval '120 seconds' ELSE interval '180 seconds' END END
        FROM threads t JOIN LATERAL(
          SELECT e.id,e.actor_id,e.seq,e.received_at,m.topic_id,m.quoted_event_id,m.quoted_action_id,e.qq_observed,e.qq_selected_at,e.kind,e.proactive_until
          FROM events e LEFT JOIN qq_topic_members m ON m.event_id=e.id
          WHERE e.source_id=$1 AND e.thread_id=t.id AND e.chat_pending AND ($2 OR (NOT e.qq_observed AND e.kind<>'qq_dm_open'))
          ORDER BY (e.qq_observed OR e.kind='qq_dm_open'),e.seq LIMIT 1
        ) p ON true
        LEFT JOIN event_assignments assignment ON assignment.event_id=p.id AND assignment.intent_part=0 AND assignment.handler='chat'
        LEFT JOIN tickets k ON k.id=assignment.ticket_id AND k.workflow='chat.lookup.v1'
        LEFT JOIN worker_states w ON w.ticket_id=k.id
        WHERE NOT EXISTS(SELECT 1 FROM turns WHERE thread_id=t.id AND status IN ('queued','running'))
        AND NOT EXISTS(SELECT 1 FROM events prior WHERE prior.thread_id=t.id AND (prior.seq<p.seq OR p.qq_observed)
          AND `+unresolvedLookup+`)
        AND EXISTS(SELECT 1 FROM sources WHERE id=$1 AND enabled)
        ORDER BY (p.qq_observed OR p.kind='qq_dm_open'),p.received_at,t.id LIMIT 1 FOR UPDATE OF t SKIP LOCKED`, s.SourceID, background).
		Scan(&t.Thread, &t.Message.ThreadKey, &t.Message.Kind, &t.Message.Group, &t.Event, &firstActor, &t.Watermark,
			&t.received, &t.topic.topicID, &t.topic.eventID, &t.topic.actionID, &t.Proactive, &t.lookupID, &t.lookupRevision, &evidence, &t.Deadline)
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
	if err = tx.QueryRow(ctx, `INSERT INTO turns(thread_id,input_event_id,input_actor,input_watermark,status,lease_owner,lease_until,fence,deadline_at)
        VALUES($1,$2,$3,$4,'running',$5,now()+interval '55 seconds',1,$6) RETURNING id::text`,
		t.Thread, t.Event, firstActor, t.Watermark, worker, t.Deadline).Scan(&t.ID); err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `UPDATE events SET chat_pending=false WHERE source_id=$1 AND thread_id=$2 AND chat_pending
        AND seq BETWEEN (SELECT seq FROM events WHERE id=$4) AND $3 AND (qq_observed OR kind='qq_dm_open')=$5`, s.SourceID, t.Thread, t.Watermark, t.Event, t.Proactive); err != nil {
		return nil, err
	}
	return t, tx.Commit(ctx)
}

type historyWindow struct {
	messages                    []model.Message
	firstSeq                    int64
	hasQuote                    bool
	hasTrigger                  bool
	triggerText, triggerSpeaker string
}

func (s *QQStore) readChatHistory(ctx context.Context, t *Turn, coldBefore int64) (historyWindow, error) {
	cutoff := t.received.Add(-topicWarmWindow)
	limit := 12
	opener := t.Proactive && t.Message.Kind == "dm"
	if opener {
		cutoff = t.received.AddDate(0, -1, 0)
	}
	if coldBefore > 0 || opener {
		limit = 6
	}
	rows, err := s.Pool.Query(ctx, `WITH entries AS (
        SELECT e.seq,0 AS offset_order,'user' AS role,
            CASE WHEN btrim(q.text_body)='' AND q.segments @> '[{"type":"image"}]' THEN '[图片]' ELSE left(q.text_body,1600) END AS body,
            e.id AS event_id,NULL::uuid AS action_id,tm.topic_id,e.received_at
        FROM events e JOIN LATERAL (
          SELECT hot.text_body,hot.segments FROM qq_messages hot WHERE hot.event_id=e.id AND (($10::bigint=0 AND NOT $12) OR hot.text_body<>'' OR hot.segments<>'[]')
          UNION ALL SELECT cold.text_body,cold.segments FROM conversation_messages_cold cold WHERE ($10::bigint>0 OR $12) AND cold.event_id=e.id
        ) q ON true
        LEFT JOIN qq_topic_members tm ON tm.event_id=e.id
        WHERE e.source_id=$1 AND e.thread_id=$2 AND (e.seq<=$3 OR ($13 AND e.qq_observed AND e.seq<=(SELECT checked_through FROM qq_group_activity WHERE thread_id=$2))) AND (NOT e.qq_observed OR e.id=$5 OR ($4 AND tm.topic_id=NULLIF($6,'')::uuid))
        AND (btrim(q.text_body,E' \t\r\n')<>'' OR q.segments @> '[{"type":"image"}]')
        AND btrim(q.text_body,E' \t\r\n') NOT IN ('/status','/cancel','回复进度','停止回复')
        AND ($12 OR e.id=$5 OR (NOT $4 AND $6='' AND tm.topic_id IS NULL) OR tm.topic_id=NULLIF($6,'')::uuid)
        AND NOT EXISTS(SELECT 1 FROM memory_hidden_events mh WHERE mh.event_id=e.id)
        AND (NOT EXISTS(SELECT 1 FROM event_assignments a WHERE a.event_id=e.id AND a.handler<>'chat')
          OR EXISTS(SELECT 1 FROM tickets k JOIN actions a ON a.ticket_id=k.id JOIN outbox o ON o.action_id=a.id
                    WHERE k.origin_event_id=e.id AND k.workflow='chat.lookup.v1' AND o.status='confirmed'))
        UNION ALL
        SELECT tr.input_watermark,1,'assistant',left(coalesce(c.segments#>>'{0,data,text}',o.payload#>>'{message,0,data,text}'),1200),
            first.id,a.id,tm.topic_id,first.received_at FROM turns tr
        JOIN events first ON first.id=tr.input_event_id LEFT JOIN qq_topic_members tm ON tm.event_id=first.id
        JOIN actions a ON a.turn_id=tr.id JOIN outbox o ON o.action_id=a.id
        LEFT JOIN conversation_replies_cold c ON ($10>0 OR $12) AND c.action_id=a.id
        WHERE tr.thread_id=$2 AND a.source_id=$1 AND tr.input_watermark<$3 AND o.status='confirmed'
        AND ($12 OR (NOT $4 AND $6='' AND tm.topic_id IS NULL) OR tm.topic_id=NULLIF($6,'')::uuid
			OR (NOT $4 AND first.kind='qq_dm_open' AND NOT EXISTS(SELECT FROM events newer WHERE newer.thread_id=first.thread_id AND newer.kind='qq_message' AND newer.seq>first.seq AND newer.seq<(SELECT seq FROM events WHERE id=$5))))
        AND (o.memory_epoch IS NULL OR o.memory_epoch=memory_epoch(first.source_id,first.thread_id,first.actor_id))
        AND NOT EXISTS(SELECT 1 FROM events e JOIN memory_hidden_events mh ON mh.event_id=e.id
           WHERE e.thread_id=tr.thread_id AND e.seq BETWEEN first.seq AND tr.input_watermark)
        UNION ALL
        SELECT e.seq,1,'assistant',left(coalesce(c.segments#>>'{0,data,text}',o.payload#>>'{message,0,data,text}'),1200),
            e.id,a.id,tm.topic_id,e.received_at
        FROM tickets k JOIN events e ON e.id=k.origin_event_id JOIN actions a ON a.ticket_id=k.id JOIN outbox o ON o.action_id=a.id
        LEFT JOIN qq_topic_members tm ON tm.event_id=e.id LEFT JOIN conversation_replies_cold c ON $10>0 AND c.action_id=a.id
        WHERE k.thread_id=$2 AND k.source_id=$1 AND k.workflow='chat.lookup.v1' AND a.turn_id IS NULL AND e.seq<$3 AND o.status='confirmed'
        AND ((NOT $4 AND $6='' AND tm.topic_id IS NULL) OR tm.topic_id=NULLIF($6,'')::uuid)
        AND (o.memory_epoch IS NULL OR o.memory_epoch=memory_epoch(e.source_id,e.thread_id,e.actor_id))
        AND NOT EXISTS(SELECT 1 FROM memory_hidden_events mh WHERE mh.event_id=e.id)
        UNION ALL
        SELECT e.seq,1,'assistant',left(o.payload#>>'{message,0,data,text}',1200),e.id,a.id,NULL::uuid,e.received_at
        FROM events e JOIN actions a ON a.event_id=e.id JOIN outbox o ON o.action_id=a.id
        WHERE NOT $4 AND e.source_id=$1 AND e.thread_id=$2 AND e.seq<$3 AND e.kind='qq_dm_open'
          AND a.qq_proactive='dm' AND a.turn_id IS NULL AND o.status='confirmed'
          AND NOT EXISTS(SELECT 1 FROM events newer WHERE newer.thread_id=e.thread_id AND newer.kind='qq_message'
            AND newer.seq>e.seq AND newer.seq<(SELECT seq FROM events WHERE id=$5))
        ), marked AS (
          SELECT *,COALESCE(CASE WHEN $9<>'' THEN action_id=NULLIF($9,'')::uuid
              ELSE action_id IS NULL AND event_id=NULLIF($8,'')::uuid END,false) AS quoted
          FROM entries WHERE body IS NOT NULL
        )
        SELECT role,body,seq,quoted,event_id=$5 AND action_id IS NULL,
          CASE WHEN $4 AND role='user' THEN (SELECT CASE WHEN q.anonymous THEN '匿名群友' WHEN q.sender_name='' THEN '群友·'||right(e.actor_id,4)
            ELSE q.sender_name||CASE WHEN EXISTS(SELECT FROM qq_messages dup JOIN events other ON other.id=dup.event_id
              WHERE other.thread_id=e.thread_id AND other.actor_id<>e.actor_id AND dup.sender_name=q.sender_name)
              THEN '·'||right(e.actor_id,4) ELSE '' END END FROM qq_messages q JOIN events e ON e.id=q.event_id WHERE e.id=chosen.event_id)
            ELSE '' END,event_id::text FROM (
          SELECT role,CASE WHEN $10::bigint>0 THEN left(body,140) ELSE body END AS body,seq,offset_order,quoted,event_id,action_id
          FROM marked WHERE CASE WHEN $12 THEN received_at>=$7 AND EXISTS(SELECT FROM events e WHERE e.id=marked.event_id AND `+eligibleMemoryEvent+`)
			WHEN $10>0
            THEN topic_id=NULLIF($6,'')::uuid AND (seq<$10 OR quoted)
              AND EXISTS(SELECT 1 FROM events e WHERE e.id=marked.event_id AND `+eligibleMemoryEvent+`)
            ELSE event_id=$5 OR received_at>=$7 END
          ORDER BY ($13 AND event_id=$5 AND action_id IS NULL) DESC,($10>0 AND quoted) DESC,seq DESC,offset_order DESC LIMIT $11
        ) chosen ORDER BY seq DESC,offset_order DESC`,
		s.SourceID, t.Thread, t.Watermark, t.Message.Kind == "group", t.Event, t.topic.topicID, cutoff,
		t.topic.eventID, t.topic.actionID, coldBefore, limit, opener, t.Proactive && t.Message.Kind == "group")
	if err != nil {
		return historyWindow{}, err
	}
	defer rows.Close()
	var window historyWindow
	remaining := 9000
	for rows.Next() {
		var m model.Message
		var seq int64
		var quoted, trigger bool
		if err = rows.Scan(&m.Role, &m.Text, &seq, &quoted, &trigger, &m.Speaker, &m.EventID); err != nil {
			return historyWindow{}, err
		}
		if m.Speaker != "" {
			m.Text = "[" + m.Speaker + "]: " + m.Text
		}
		if len(m.Text) > remaining {
			break
		}
		remaining -= len(m.Text)
		window.messages = append(window.messages, m)
		window.firstSeq = seq
		window.hasQuote = window.hasQuote || quoted
		if trigger {
			window.hasTrigger = true
			window.triggerText = m.Text
			window.triggerSpeaker = m.Speaker
		}
	}
	for i, j := 0, len(window.messages)-1; i < j; i, j = i+1, j-1 {
		window.messages[i], window.messages[j] = window.messages[j], window.messages[i]
	}
	return window, rows.Err()
}

func (s *QQStore) TurnRunning(ctx context.Context, t *Turn) bool {
	var running bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM turns WHERE id=$1 AND fence=$2 AND status='running'
      AND lease_until>now() AND (deadline_at IS NULL OR deadline_at>now()))`, t.ID, t.Fence).Scan(&running)
	return err == nil && running
}
func (s *QQStore) FinishTurn(ctx context.Context, t *Turn, text, code string, p qq.Policy) error {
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
		if epoch != t.MemoryEpoch {
			text = ""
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
	if status != "expired" && text != "" && p.CanSend(t.Message.Kind, t.Message.Group) {
		if allowed, err := s.replyAllowed(ctx, tx, t.Message.Kind, t.Message.Actor, t.Message.Group, p.AdminID, p.CheckText(text)); err != nil || !allowed {
			if err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
		meta := taskReply{MemoryEpoch: t.MemoryEpoch}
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
				return tx.Commit(ctx)
			}
		}
		if p.SendMedia && status == "completed" && t.Message.Actor != "anonymous" {
			if err = pgx.BeginFunc(ctx, tx, func(choice pgx.Tx) error {
				var pickErr error
				meta.MediaID, meta.MediaVersion, pickErr = s.chooseSticker(ctx, choice, t, text)
				return pickErr
			}); err != nil {
				meta.MediaID, meta.MediaVersion = 0, 0
			}
		}
		if err = s.enqueue(ctx, tx, t.Message, t.Event, t.Thread, t.ID, text, t.Deadline, meta); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
