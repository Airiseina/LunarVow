package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
)

func validTrigger(kind string) bool {
	return kind == "memory" || kind == "group" || kind == "dm" || kind == "rsi" || kind == "sticker_patrol" || kind == "group_open"
}

func adminTriggerName(kind string) string {
	switch kind {
	case "memory":
		return "记忆整理"
	case "group":
		return "群聊巡检"
	case "group_open":
		return "群主动开场"
	case "dm":
		return "主动私聊"
	case "rsi":
		return "回复评判"
	case "sticker_patrol":
		return "表情巡视"
	default:
		return kind
	}
}
func queueAdminTrigger(ctx context.Context, tx pgx.Tx, source, kind, actor, event string, target ...string) (int64, error) {
	if !validTrigger(kind) {
		return 0, errors.New("unknown trigger")
	}
	selected := ""
	if len(target) > 0 {
		selected = target[0]
	}
	if selected != "" && ((kind != "dm" && kind != "group_open") || !qq.ID(selected).Positive()) {
		return 0, InputError("请选择有效的好友 QQ 或群号")
	}
	var id int64
	err := tx.QueryRow(ctx, `INSERT INTO admin_triggers(source_id,kind,actor,event_id,target_actor) VALUES($1,$2,$3,NULLIF($4,'')::uuid,$5)
		ON CONFLICT(event_id) DO UPDATE SET event_id=excluded.event_id RETURNING id`, source, kind, actor, event, selected).Scan(&id)
	return id, err
}
func (s *QQStore) QueueAdminTrigger(ctx context.Context, kind, actor string, target ...string) (int64, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	id, err := queueAdminTrigger(ctx, tx, s.SourceID, kind, actor, "", target...)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit(ctx)
}

type AdminTrigger struct {
	ID, Fence           int64
	Kind, Event, Target string
}

func (s *QQStore) ClaimAdminTrigger(ctx context.Context, kinds ...string) (*AdminTrigger, error) {
	kind := ""
	if len(kinds) > 0 {
		kind = kinds[0]
	}
	t := &AdminTrigger{}
	err := s.Pool.QueryRow(ctx, `WITH pick AS (SELECT id FROM admin_triggers WHERE source_id=$1 AND
		(state='queued' OR state='running' AND lease_until<now()) AND ($2='' OR kind=$2) ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED)
		UPDATE admin_triggers t SET state='running',lease_until=now()+interval '7 minutes',fence=fence+1 FROM pick p
		WHERE t.id=p.id RETURNING t.id,t.fence,t.kind,coalesce(t.event_id::text,''),t.target_actor`, s.SourceID, kind).Scan(&t.ID, &t.Fence, &t.Kind, &t.Event, &t.Target)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return t, err
}
func (s *QQStore) FinishAdminTrigger(ctx context.Context, t *AdminTrigger, result string, failed bool) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	state := "completed"
	if failed {
		state = "failed"
	}
	tag, err := tx.Exec(ctx, `UPDATE admin_triggers SET state=$4,result=$5,finished_at=now(),lease_until=NULL
		WHERE id=$1 AND source_id=$2 AND fence=$3 AND state='running'`, t.ID, s.SourceID, t.Fence, state, result)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if t.Event != "" {
		var m qq.Message
		var thread string
		if err = tx.QueryRow(ctx, `SELECT e.thread_id::text,e.actor_id,t.logical_key FROM events e JOIN threads t ON t.id=e.thread_id WHERE e.id=$1`, t.Event).Scan(&thread, &m.Actor, &m.ThreadKey); err != nil {
			return err
		}
		m.Kind = "dm"
		// A second controlled result uses its own idempotency key.
		if err = s.enqueue(ctx, tx, m, t.Event, thread, "", fmt.Sprintf("%s：%s", adminTriggerName(t.Kind), result), nil, taskReply{Kind: "command", Part: 1}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
