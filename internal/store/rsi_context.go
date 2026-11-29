package store

import (
	"context"

	"lunarvow/internal/rsi"
)

// Replay the actual conversation before delivery, including interleaved group
// answers and confirmed bot replies. Internal prompts and persona blocks are
// never conversation records.
func (s *RSI) context(ctx context.Context, id int64) ([]rsi.Message, error) {
	var out []rsi.Message
	err := s.Pool.QueryRow(ctx, `WITH target AS (
 SELECT d.*,tr.thread_id,tr.input_event_id FROM rsi_deliveries d JOIN actions a ON a.id=d.action_id JOIN turns tr ON tr.id=a.turn_id WHERE d.id=$1
 ), timeline AS (
 SELECT e.received_at AS at,e.seq,0 AS side,'user' AS role,coalesce(nullif(q.sender_name,''),e.actor_id) AS speaker,
 left(coalesce(c.text_body,q.text_body),600) AS text
 FROM target d JOIN events e ON e.source_id=d.source_id AND e.thread_id=d.thread_id
 JOIN qq_messages q ON q.event_id=e.id LEFT JOIN conversation_messages_cold c ON c.event_id=e.id
 WHERE e.received_at<d.confirmed_at AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
 UNION ALL
 SELECT coalesce(rd.confirmed_at,ma.created_at,o.created_at),e.seq,1,'assistant','LunarVow',
 left(coalesce(c.segments,o.payload->'message')->0->'data'->>'text',600)
 FROM target d JOIN actions a ON a.source_id=d.source_id AND a.id<>d.action_id JOIN outbox o ON o.action_id=a.id AND o.status='confirmed'
 LEFT JOIN turns tr ON tr.id=a.turn_id LEFT JOIN tickets k ON k.id=a.ticket_id
 JOIN events e ON e.id=coalesce(tr.input_event_id,k.origin_event_id,a.event_id) AND e.thread_id=d.thread_id
 LEFT JOIN rsi_deliveries rd ON rd.action_id=a.id LEFT JOIN conversation_replies_cold c ON c.action_id=a.id
 LEFT JOIN message_anchors ma ON ma.source_id=a.source_id AND ma.thread_id=e.thread_id AND ma.platform_message_id=o.platform_message_id
 WHERE coalesce(rd.confirmed_at,ma.created_at,o.created_at)<d.confirmed_at
 AND NOT EXISTS(SELECT FROM memory_hidden_events h JOIN events hidden ON hidden.id=h.event_id
   WHERE hidden.thread_id=e.thread_id AND hidden.seq BETWEEN e.seq AND coalesce(tr.input_watermark,e.seq))
 ), recent AS (SELECT * FROM timeline WHERE text IS NOT NULL AND text<>'' ORDER BY at DESC,seq DESC,side DESC LIMIT 8)
 SELECT coalesce(jsonb_agg(jsonb_build_object('role',role,'speaker',speaker,'text',text) ORDER BY at,seq,side),'[]') FROM recent`, id).Scan(&out)
	return out, err
}
