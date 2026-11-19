package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/model"
	"lunarvow/internal/qq"
)

type Turn struct {
	ID, Thread, Event string
	Message           qq.Message
	Watermark         int64
	Fence             int64
	Deadline          *time.Time
	MemoryEpoch       int64
	received          time.Time
	topic             topicReference
}

// Accept already holds the thread lock; command authorization is independent of the model.
func (s *QQStore) acceptChat(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread string) error {
	switch strings.TrimSpace(m.Text) {
	case "回复进度":
		var active bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM turns WHERE thread_id=$1 AND input_actor=$2 AND status='running')
            OR EXISTS(SELECT 1 FROM events WHERE thread_id=$1 AND actor_id=$2 AND chat_pending)`, thread, m.Actor).Scan(&active); err != nil {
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
			count = pending.RowsAffected() + active.RowsAffected()
		}
		text := "没有可取消的聊天请求。"
		if count > 0 {
			text = "已取消你的聊天请求。"
		}
		return s.enqueue(ctx, tx, m, event, thread, "", text, nil)
	case "":
		return nil
	default:
		_, err := tx.Exec(ctx, `UPDATE events SET chat_pending=true WHERE id=$1`, event)
		return err
	}
}
func (s *QQStore) ClaimTurn(ctx context.Context, worker string) (*Turn, error) {
	if _, err := s.Pool.Exec(ctx, `UPDATE turns SET status=CASE WHEN deadline_at<=now() THEN 'expired' ELSE 'failed' END,
        outcome_code=CASE WHEN deadline_at<=now() THEN 'deadline' ELSE 'lease_expired' END,lease_owner=NULL,lease_until=NULL
        WHERE status='running' AND lease_until<=now() AND input_event_id IN (SELECT id FROM events WHERE source_id=$1)`, s.SourceID); err != nil {
		return nil, err
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE events e SET chat_pending=false FROM threads t
        WHERE t.id=e.thread_id AND t.kind='group' AND e.source_id=$1 AND e.chat_pending AND e.received_at+interval '60 seconds'<=now()`, s.SourceID); err != nil {
		return nil, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	t := &Turn{Fence: 1}
	var firstActor string
	err = tx.QueryRow(ctx, `SELECT t.id::text,t.logical_key,t.kind,COALESCE(t.group_id,''),p.id::text,p.actor_id,p.seq,p.received_at,
        COALESCE(p.topic_id::text,''),COALESCE(p.quoted_event_id::text,''),COALESCE(p.quoted_action_id::text,''),
        CASE WHEN t.kind='group' THEN p.received_at+interval '60 seconds' END
        FROM threads t JOIN LATERAL(
          SELECT e.id,e.actor_id,e.seq,e.received_at,m.topic_id,m.quoted_event_id,m.quoted_action_id
          FROM events e LEFT JOIN qq_topic_members m ON m.event_id=e.id
          WHERE e.source_id=$1 AND e.thread_id=t.id AND e.chat_pending ORDER BY e.seq LIMIT 1
        ) p ON true
        WHERE NOT EXISTS(SELECT 1 FROM turns WHERE thread_id=t.id AND status IN ('queued','running'))
        AND EXISTS(SELECT 1 FROM sources WHERE id=$1 AND enabled)
        ORDER BY p.received_at,t.id LIMIT 1 FOR UPDATE OF t SKIP LOCKED`, s.SourceID).
		Scan(&t.Thread, &t.Message.ThreadKey, &t.Message.Kind, &t.Message.Group, &t.Event, &firstActor, &t.Watermark,
			&t.received, &t.topic.topicID, &t.topic.eventID, &t.topic.actionID, &t.Deadline)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, tx.Commit(ctx)
	}
	if err != nil {
		return nil, err
	}
	t.Message.Actor = firstActor
	// Private chat keeps its existing coalescing. A group turn can receive only
	// consecutive, explicit supplements to its own topic from the same sender.
	if err = tx.QueryRow(ctx, `WITH span AS (
          SELECT e.seq,e.actor_id,e.received_at,e.chat_pending,m.topic_id,m.basis
          FROM events e LEFT JOIN qq_topic_members m ON m.event_id=e.id
          WHERE e.source_id=$1 AND e.thread_id=$2 AND e.seq>=$3
          AND (NOT $5 AND e.chat_pending OR $5 AND e.seq<$3+3)
        )
        SELECT COALESCE(MAX(seq),$3) FROM span WHERE chat_pending
        AND seq<COALESCE((SELECT MIN(seq) FROM span WHERE seq>$3 AND
          (actor_id<>$4 OR ($5 AND (NOT chat_pending OR NULLIF($6,'') IS NULL OR topic_id IS DISTINCT FROM NULLIF($6,'')::uuid
            OR basis IS DISTINCT FROM 'supplement'
            OR received_at NOT BETWEEN $7::timestamptz-interval '2 seconds' AND $7::timestamptz+interval '2 seconds')))),
          9223372036854775807)`,
		s.SourceID, t.Thread, t.Watermark, firstActor, t.Message.Kind == "group", t.topic.topicID, t.received).Scan(&t.Watermark); err != nil {
		return nil, err
	}
	if err = tx.QueryRow(ctx, `INSERT INTO turns(thread_id,input_event_id,input_actor,input_watermark,status,lease_owner,lease_until,fence,deadline_at)
        VALUES($1,$2,$3,$4,'running',$5,now()+interval '55 seconds',1,$6) RETURNING id::text`,
		t.Thread, t.Event, firstActor, t.Watermark, worker, t.Deadline).Scan(&t.ID); err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `UPDATE events SET chat_pending=false WHERE source_id=$1 AND thread_id=$2 AND chat_pending AND seq<=$3`, s.SourceID, t.Thread, t.Watermark); err != nil {
		return nil, err
	}
	return t, tx.Commit(ctx)
}

type historyWindow struct {
	messages   []model.Message
	firstSeq   int64
	hasQuote   bool
	hasTrigger bool
}

func (s *QQStore) readChatHistory(ctx context.Context, t *Turn, coldBefore int64) (historyWindow, error) {
	cutoff := t.received.Add(-topicWarmWindow)
	limit := 12
	if coldBefore > 0 {
		limit = 6
	}
	rows, err := s.Pool.Query(ctx, `WITH entries AS (
        SELECT e.seq,0 AS offset_order,'user' AS role,left(q.text_body,1600) AS body,
            e.id AS event_id,NULL::uuid AS action_id,tm.topic_id,e.received_at
        FROM events e JOIN qq_messages q ON q.event_id=e.id
        LEFT JOIN qq_topic_members tm ON tm.event_id=e.id
        WHERE e.source_id=$1 AND e.thread_id=$2 AND e.seq<=$3 AND btrim(q.text_body,E' \t\r\n') NOT IN ('','/status','/cancel','回复进度','停止回复')
        AND (NOT $4 OR e.id=$5 OR tm.topic_id=NULLIF($6,'')::uuid)
        AND NOT EXISTS(SELECT 1 FROM memory_hidden_events mh WHERE mh.event_id=e.id)
        AND (NOT EXISTS(SELECT 1 FROM event_assignments a WHERE a.event_id=e.id AND a.handler<>'chat')
          OR EXISTS(SELECT 1 FROM tickets k JOIN actions a ON a.ticket_id=k.id JOIN outbox o ON o.action_id=a.id
                    WHERE k.origin_event_id=e.id AND k.workflow='chat.lookup.v1' AND o.status='confirmed'))
        UNION ALL
        SELECT tr.input_watermark,1,'assistant',left(o.payload#>>'{message,0,data,text}',1200),
            first.id,a.id,tm.topic_id,first.received_at FROM turns tr
        JOIN events first ON first.id=tr.input_event_id LEFT JOIN qq_topic_members tm ON tm.event_id=first.id
        JOIN actions a ON a.turn_id=tr.id JOIN outbox o ON o.action_id=a.id
        WHERE tr.thread_id=$2 AND a.source_id=$1 AND tr.input_watermark<$3 AND o.status='confirmed'
        AND (NOT $4 OR tm.topic_id=NULLIF($6,'')::uuid)
        AND (o.memory_epoch IS NULL OR o.memory_epoch=(SELECT epoch FROM memory_clock))
        AND NOT EXISTS(SELECT 1 FROM events e JOIN memory_hidden_events mh ON mh.event_id=e.id
           WHERE e.thread_id=tr.thread_id AND e.seq BETWEEN first.seq AND tr.input_watermark)
        UNION ALL
        SELECT e.seq,1,'assistant',left(o.payload#>>'{message,0,data,text}',1200),
            e.id,a.id,tm.topic_id,e.received_at
        FROM tickets k JOIN events e ON e.id=k.origin_event_id JOIN actions a ON a.ticket_id=k.id JOIN outbox o ON o.action_id=a.id
        LEFT JOIN qq_topic_members tm ON tm.event_id=e.id
        WHERE k.thread_id=$2 AND k.source_id=$1 AND k.workflow='chat.lookup.v1' AND e.seq<$3 AND o.status='confirmed'
        AND (NOT $4 OR tm.topic_id=NULLIF($6,'')::uuid)
        AND (o.memory_epoch IS NULL OR o.memory_epoch=(SELECT epoch FROM memory_clock))
        AND NOT EXISTS(SELECT 1 FROM memory_hidden_events mh WHERE mh.event_id=e.id)
        ), marked AS (
          SELECT *,COALESCE(CASE WHEN $9<>'' THEN action_id=NULLIF($9,'')::uuid
              ELSE action_id IS NULL AND event_id=NULLIF($8,'')::uuid END,false) AS quoted
          FROM entries WHERE body IS NOT NULL
        )
        SELECT role,body,seq,quoted,event_id=$5 AND action_id IS NULL FROM (
          SELECT role,CASE WHEN $10::bigint>0 THEN left(body,140) ELSE body END AS body,seq,offset_order,quoted,event_id,action_id
          FROM marked WHERE NOT $4 OR CASE WHEN $10>0
            THEN topic_id=NULLIF($6,'')::uuid AND (seq<$10 OR quoted)
            ELSE event_id=$5 OR received_at>=$7 END
          ORDER BY ($10>0 AND quoted) DESC,seq DESC,offset_order DESC LIMIT $11
        ) chosen ORDER BY seq DESC,offset_order DESC`,
		s.SourceID, t.Thread, t.Watermark, t.Message.Kind == "group", t.Event, t.topic.topicID, cutoff,
		t.topic.eventID, t.topic.actionID, coldBefore, limit)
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
		if err = rows.Scan(&m.Role, &m.Text, &seq, &quoted, &trigger); err != nil {
			return historyWindow{}, err
		}
		if len(m.Text) > remaining {
			break
		}
		remaining -= len(m.Text)
		window.messages = append(window.messages, m)
		window.firstSeq = seq
		window.hasQuote = window.hasQuote || quoted
		window.hasTrigger = window.hasTrigger || trigger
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
		epoch, err := currentMemory(ctx, tx, true)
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
		if err = s.enqueue(ctx, tx, t.Message, t.Event, t.Thread, t.ID, text, t.Deadline, taskReply{MemoryEpoch: t.MemoryEpoch}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
