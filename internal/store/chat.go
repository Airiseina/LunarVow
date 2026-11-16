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
}

// Accept already holds the thread lock; command authorization is independent of the model.
func (s *QQStore) acceptChat(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread string) error {
	switch strings.TrimSpace(m.Text) {
	case "/status":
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
	case "/cancel":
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
	err = tx.QueryRow(ctx, `SELECT t.id::text,t.logical_key,t.kind,COALESCE(t.group_id,''),p.id::text,p.actor_id,p.seq,
        CASE WHEN t.kind='group' THEN p.received_at+interval '60 seconds' END
        FROM threads t JOIN LATERAL(SELECT id,actor_id,seq,received_at FROM events
         WHERE source_id=$1 AND thread_id=t.id AND chat_pending ORDER BY seq LIMIT 1) p ON true
        WHERE NOT EXISTS(SELECT 1 FROM turns WHERE thread_id=t.id AND status IN ('queued','running'))
        AND EXISTS(SELECT 1 FROM sources WHERE id=$1 AND enabled)
        ORDER BY p.received_at,t.id LIMIT 1 FOR UPDATE OF t SKIP LOCKED`, s.SourceID).Scan(&t.Thread, &t.Message.ThreadKey, &t.Message.Kind, &t.Message.Group, &t.Event, &firstActor, &t.Watermark, &t.Deadline)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, tx.Commit(ctx)
	}
	if err != nil {
		return nil, err
	}
	t.Message.Actor = firstActor
	// Only coalesce consecutive inputs from the same sender. A group contributor cannot
	// modify another sender's active request or acquire cancellation authority.
	if err = tx.QueryRow(ctx, `SELECT COALESCE(MAX(seq),$3) FROM events e WHERE source_id=$1 AND thread_id=$2 AND chat_pending
        AND seq < COALESCE((SELECT MIN(seq) FROM events WHERE source_id=$1 AND thread_id=$2 AND chat_pending AND actor_id<>$4),9223372036854775807)`,
		s.SourceID, t.Thread, t.Watermark, firstActor).Scan(&t.Watermark); err != nil {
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
func (s *QQStore) ChatHistory(ctx context.Context, t *Turn) ([]model.Message, error) {
	rows, err := s.Pool.Query(ctx, `SELECT role,body FROM (
        SELECT seq,0 AS offset_order,'user' AS role,left(q.text_body,1600) AS body,e.actor_id
        FROM events e JOIN qq_messages q ON q.event_id=e.id
        WHERE e.source_id=$1 AND e.thread_id=$2 AND e.seq<=$3 AND btrim(q.text_body,E' \t\r\n') NOT IN ('','/status','/cancel')
        UNION ALL
        SELECT tr.input_watermark,1,'assistant',left(o.payload#>>'{message,0,data,text}',1200),'' FROM turns tr
        JOIN actions a ON a.turn_id=tr.id JOIN outbox o ON o.action_id=a.id
        WHERE tr.thread_id=$2 AND a.source_id=$1 AND tr.input_watermark<$3 AND o.status='confirmed'
        ) h(body_seq,offset_order,role,body,actor) WHERE body IS NOT NULL ORDER BY body_seq DESC,offset_order DESC LIMIT 12`,
		s.SourceID, t.Thread, t.Watermark)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []model.Message
	remaining := 9000
	for rows.Next() {
		var m model.Message
		if err = rows.Scan(&m.Role, &m.Text); err != nil {
			return nil, err
		}
		if len(m.Text) > remaining {
			break
		}
		remaining -= len(m.Text)
		items = append(items, m)
	}
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	return items, rows.Err()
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
		if err = s.enqueue(ctx, tx, t.Message, t.Event, t.Thread, t.ID, text, t.Deadline); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
