package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"lunarvow/internal/qq"
)

// ResolveReplyTarget is read-only; protocol fallback belongs outside transactions.
func (s *QQStore) ResolveReplyTarget(ctx context.Context, threadKey, replyID string) (found, isBot bool, err error) {
	err = s.Pool.QueryRow(ctx, `WITH refs AS (
 SELECT false AS bot FROM events e JOIN threads t ON t.id=e.thread_id JOIN qq_messages q ON q.event_id=e.id
 WHERE e.source_id=$1 AND t.logical_key=$2 AND q.platform_message_id=$3
 AND (q.text_body<>'' OR q.segments<>'[]'::jsonb OR EXISTS(SELECT FROM conversation_messages_cold c
  WHERE c.event_id=e.id AND (c.text_body<>'' OR c.segments<>'[]'::jsonb)))
 UNION ALL
 SELECT true FROM actions a JOIN threads t ON t.id=a.thread_id JOIN outbox o ON o.action_id=a.id
 WHERE a.source_id=$1 AND t.logical_key=$2 AND o.status='confirmed'
 AND (o.platform_message_id=$3 OR EXISTS(SELECT FROM message_anchors m WHERE m.source_id=$1 AND m.thread_id=a.thread_id AND m.action_id=a.id AND m.platform_message_id=$3))
 ) SELECT count(*)>0,coalesce(bool_or(bot),false) FROM refs`, s.SourceID, threadKey, replyID).Scan(&found, &isBot)
	return
}

func (s *QQStore) DeliveryReplyTarget(ctx context.Context, d *QQDelivery) (string, error) {
	if d.EventID == "" || d.ScheduleKind != "" || (d.Kind != "dm" && d.Kind != "group") || d.Proactive == "dm" {
		return "", nil
	}
	var id, kind, action string
	var total, other int
	err := s.Pool.QueryRow(ctx, `SELECT q.platform_message_id,e.kind,e.qq_participation_action,
 (SELECT count(*) FROM events n WHERE n.thread_id=$2 AND n.kind='qq_message' AND n.seq>coalesce((SELECT input_watermark FROM turns WHERE id=NULLIF($3,'')::uuid),e.seq)),
 (SELECT count(*) FROM events n WHERE n.thread_id=$2 AND n.kind='qq_message' AND n.seq>coalesce((SELECT input_watermark FROM turns WHERE id=NULLIF($3,'')::uuid),e.seq) AND n.actor_id<>e.actor_id)
 FROM events e JOIN qq_messages q ON q.event_id=e.id WHERE e.id=$1 AND e.thread_id=$2 AND e.source_id=$4`, d.EventID, d.ThreadID, d.TurnID, s.SourceID).Scan(&id, &kind, &action, &total, &other)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if kind == "qq_message" && qq.ID(id).ValidMessage() && quoteParticipation(action, total, other, d.Kind == "group") {
		return id, nil
	}
	return "", nil
}

func quoteParticipation(action string, total, other int, group bool) bool {
	switch action {
	case "chime_in_group", "sticker_only":
		return false
	case "reply_message":
		return true
	}
	return total >= 2 || group && other >= 1
}
