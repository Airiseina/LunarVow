package store

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
	"lunarvow/internal/qq"
)

const topicWarmWindow = 30 * time.Minute

type topicReference struct {
	eventID, actionID, topicID string
	hasMessage                 bool
}

// The ingress transaction holds the thread lock. Membership is assigned once,
// so pending turns and background lookups keep the same topic across restarts.
func (s *QQStore) assignTopic(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread string) error {
	if m.Kind != "dm" && m.Kind != "group" {
		return nil
	}
	if m.ReplyID != "" {
		ref, err := s.resolveTopicReference(ctx, tx, event, thread, m.ReplyID)
		if err != nil {
			return err
		}
		if ref.eventID != "" {
			if !ref.hasMessage {
				// Synthetic events can identify a topic but cannot be qq_messages foreign keys.
				if ref.topicID == "" {
					ref.topicID = ref.eventID
				}
				ref.eventID = ""
			} else if ref.topicID == "" {
				if err = addTopicMember(ctx, tx, thread, ref.eventID, ref.eventID, "start", topicReference{}); err != nil {
					return err
				}
				ref.topicID = ref.eventID
			}
			return addTopicMember(ctx, tx, thread, event, ref.topicID, "reference", ref)
		}
	}
	if m.Kind == "group" {
		for _, segment := range m.Segments {
			if segment.Type == "at" && segment.Data["qq"] != s.Account {
				var topic string
				err := tx.QueryRow(ctx, `SELECT tm.topic_id::text FROM events e JOIN qq_topic_members tm ON tm.event_id=e.id JOIN events trigger ON trigger.id=$1
   WHERE e.thread_id=$2 AND e.actor_id=$3 AND e.seq<trigger.seq AND e.received_at>=trigger.received_at-interval '3 minutes'
   AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id) ORDER BY e.seq DESC LIMIT 1`, event, thread, segment.Data["qq"]).Scan(&topic)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				if topic != "" {
					return addTopicMember(ctx, tx, thread, event, topic, "mention", topicReference{})
				}
			}
		}
	}
	rows, err := tx.Query(ctx, `SELECT tm.topic_id::text,max(e.received_at),max(e.received_at) FILTER(WHERE e.actor_id=$3),
 string_agg(left(coalesce(c.text_body,q.text_body),240),' '),max(trigger.received_at)
 FROM events trigger JOIN events e ON e.thread_id=trigger.thread_id AND e.seq<trigger.seq
 JOIN qq_topic_members tm ON tm.event_id=e.id JOIN qq_messages q ON q.event_id=e.id LEFT JOIN conversation_messages_cold c ON c.event_id=e.id
 WHERE trigger.id=$1 AND e.thread_id=$2 AND e.received_at>=trigger.received_at-interval '5 minutes'
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
 GROUP BY tm.topic_id ORDER BY max(e.received_at) DESC LIMIT 5`, event, thread, m.Actor)
	if err != nil {
		return err
	}
	best, score, basis := "", 0.0, "start"
	for rows.Next() {
		var topic, body string
		var last, now time.Time
		var own *time.Time
		if err = rows.Scan(&topic, &last, &own, &body, &now); err != nil {
			rows.Close()
			return err
		}
		overlap := topicOverlap(m.Text, body)
		v := .45*overlap + .10*math.Exp(-max(0, now.Sub(last).Seconds())/180)
		if own != nil {
			v += .45 * math.Exp(-max(0, now.Sub(*own).Seconds())/120)
		}
		if v >= .40 && v > score {
			best, score = topic, v
			basis = "continuity"
			if overlap > 0 {
				basis = "term_match"
			}
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	if best == "" {
		best = event
	}
	return addTopicMember(ctx, tx, thread, event, best, basis, topicReference{})
}
func topicOverlap(a, b string) float64 {
	x, y := memory.TopicTerms(a), memory.TopicTerms(b)
	if len(x) == 0 {
		return 0
	}
	shared := 0
	for term := range x {
		if y[term] {
			shared++
		}
	}
	return float64(shared) / float64(len(x))
}

func (s *QQStore) resolveTopicReference(ctx context.Context, tx pgx.Tx, event, thread, platformID string) (topicReference, error) {
	rows, err := tx.Query(ctx, `WITH candidates AS (
      SELECT q.event_id,NULL::uuid AS action_id FROM qq_messages q WHERE q.platform_message_id=$4
      UNION ALL
      SELECT a.event_id,a.id FROM message_anchors anchor
      JOIN actions a ON a.id=COALESCE(anchor.action_id,(SELECT legacy.action_id FROM outbox legacy
        WHERE legacy.platform_message_id=anchor.platform_message_id AND legacy.action_id IN
        (SELECT id FROM actions WHERE source_id=anchor.source_id AND thread_id=anchor.thread_id) LIMIT 1))
        AND a.source_id=anchor.source_id AND a.thread_id=anchor.thread_id
      JOIN outbox o ON o.action_id=a.id AND o.status='confirmed'
      JOIN events origin ON origin.id=a.event_id
      WHERE anchor.source_id=$1 AND anchor.thread_id=$2 AND anchor.platform_message_id=$4
      AND (a.turn_id IS NOT NULL OR origin.kind='qq_video_forward' OR (a.task_reply_kind='result' AND EXISTS(
        SELECT 1 FROM tickets k WHERE k.id=a.ticket_id AND k.workflow='chat.lookup.v1')))
      AND NOT EXISTS(SELECT 1 FROM turns tr JOIN events first ON first.id=tr.input_event_id
          JOIN events affected ON affected.thread_id=tr.thread_id AND affected.seq BETWEEN first.seq AND tr.input_watermark
          JOIN memory_hidden_events h ON h.event_id=affected.id WHERE tr.id=a.turn_id)
    )
    SELECT e.id::text,COALESCE(c.action_id::text,''),COALESCE(m.topic_id::text,''),q.event_id IS NOT NULL
    FROM candidates c JOIN events e ON e.id=c.event_id JOIN events trigger ON trigger.id=$3
    LEFT JOIN qq_messages q ON q.event_id=e.id LEFT JOIN qq_topic_members m ON m.event_id=e.id
    WHERE e.source_id=$1 AND e.thread_id=$2 AND e.seq<trigger.seq AND NOT COALESCE(q.anonymous,false)
    AND NOT EXISTS(SELECT 1 FROM memory_hidden_events h WHERE h.event_id=e.id)
    AND NOT EXISTS(SELECT 1 FROM event_assignments x WHERE x.event_id=e.id
        AND x.handler<>'chat' AND NOT (x.handler='task' AND (m.topic_id IS NOT NULL OR c.action_id IS NOT NULL)))
    LIMIT 2`, s.SourceID, thread, event, platformID)
	if err != nil {
		return topicReference{}, err
	}
	defer rows.Close()
	var ref topicReference
	if rows.Next() {
		if err = rows.Scan(&ref.eventID, &ref.actionID, &ref.topicID, &ref.hasMessage); err != nil {
			return topicReference{}, err
		}
		if rows.Next() {
			return topicReference{}, nil
		}
	}
	return ref, rows.Err()
}

func addTopicMember(ctx context.Context, tx pgx.Tx, thread, event, topic, basis string, ref topicReference) error {
	tag, err := tx.Exec(ctx, `WITH topic AS (
      INSERT INTO qq_topics(id,thread_id,last_activity_at)
      SELECT $1,$2,received_at FROM events WHERE id=$3 AND thread_id=$2
      ON CONFLICT(id) DO UPDATE SET last_activity_at=GREATEST(qq_topics.last_activity_at,EXCLUDED.last_activity_at)
      WHERE qq_topics.thread_id=EXCLUDED.thread_id RETURNING id
    )
    INSERT INTO qq_topic_members(event_id,topic_id,basis,quoted_event_id,quoted_action_id)
    SELECT $3,id,$4,NULLIF($5,'')::uuid,NULLIF($6,'')::uuid FROM topic`,
		topic, thread, event, basis, ref.eventID, ref.actionID)
	if err == nil && tag.RowsAffected() != 1 {
		return pgx.ErrNoRows
	}
	return err
}
