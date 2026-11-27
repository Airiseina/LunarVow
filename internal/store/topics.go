package store

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
	"lunarvow/internal/qq"
)

const topicWarmWindow = 30 * time.Minute

type topicReference struct {
	eventID, actionID, topicID string
}

// The ingress transaction holds the thread lock. Membership is assigned once,
// so pending turns and background lookups keep the same topic across restarts.
func (s *QQStore) assignTopic(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread string) error {
	if (m.Kind != "group" && m.Kind != "dm") || m.Anonymous {
		return nil
	}
	if m.ReplyID != "" {
		ref, err := s.resolveTopicReference(ctx, tx, event, thread, m.ReplyID)
		if err != nil || ref.eventID == "" {
			return err
		}
		if ref.topicID == "" {
			// A verified pre-A6 message can seed a topic on its first reference.
			if err = addTopicMember(ctx, tx, thread, ref.eventID, ref.eventID, "start", topicReference{}); err != nil {
				return err
			}
			ref.topicID = ref.eventID
		}
		return addTopicMember(ctx, tx, thread, event, ref.topicID, "reference", ref)
	}

	text := memory.Normalize(memory.Bound(m.Text, 960))
	supplement := utf8.RuneCountInString(m.Text) <= 128 &&
		(strings.HasPrefix(text, "补充一下") || strings.HasPrefix(text, "更正一下"))
	terms := memory.TopicTerms(text)
	if !supplement && !specificTopicTerms(terms, terms) {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT m.topic_id::text,e.actor_id,left(q.text_body,240),
      e.received_at BETWEEN trigger.received_at-interval '2 seconds' AND trigger.received_at+interval '2 seconds'
          AND e.seq=trigger.seq-1
    FROM events trigger JOIN events e ON e.thread_id=trigger.thread_id AND e.source_id=trigger.source_id
    JOIN qq_topic_members m ON m.event_id=e.id JOIN qq_topics t ON t.id=m.topic_id AND t.thread_id=e.thread_id
    JOIN qq_messages q ON q.event_id=e.id
    WHERE trigger.id=$1 AND e.seq<trigger.seq AND e.received_at>=trigger.received_at-$2::bigint*interval '1 second'
    AND t.last_activity_at>=trigger.received_at-$2::bigint*interval '1 second'
    AND NOT EXISTS(SELECT 1 FROM memory_hidden_events h WHERE h.event_id=e.id)
    ORDER BY e.seq DESC LIMIT 24`, event, int64(topicWarmWindow/time.Second))
	if err != nil {
		return err
	}
	var matched, previous string
	ambiguous := false
	for rows.Next() {
		var topic, actor, body string
		var adjacent bool
		if err = rows.Scan(&topic, &actor, &body, &adjacent); err != nil {
			rows.Close()
			return err
		}
		if adjacent && actor == m.Actor {
			previous = topic
		}
		if specificTopicTerms(terms, memory.TopicTerms(body)) {
			ambiguous = ambiguous || (matched != "" && matched != topic)
			matched = topic
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	if supplement && previous != "" {
		return addTopicMember(ctx, tx, thread, event, previous, "supplement", topicReference{})
	}
	if ambiguous {
		return nil
	}
	if matched != "" {
		return addTopicMember(ctx, tx, thread, event, matched, "term_match", topicReference{})
	}
	if supplement {
		return nil
	}
	return addTopicMember(ctx, tx, thread, event, event, "start", topicReference{})
}

func specificTopicTerms(a, b map[string]bool) bool {
	han := 0
	for term := range a {
		if !b[term] {
			continue
		}
		if term[0] < utf8.RuneSelf {
			return true
		}
		han++
	}
	return han >= 2
}

func (s *QQStore) resolveTopicReference(ctx context.Context, tx pgx.Tx, event, thread, platformID string) (topicReference, error) {
	rows, err := tx.Query(ctx, `WITH candidates AS (
      SELECT q.event_id,NULL::uuid AS action_id FROM qq_messages q WHERE q.platform_message_id=$4
      UNION ALL
      SELECT a.event_id,a.id FROM message_anchors anchor
      JOIN outbox o ON o.platform_message_id=anchor.platform_message_id AND o.status='confirmed'
      JOIN actions a ON a.id=o.action_id AND a.source_id=anchor.source_id AND a.thread_id=anchor.thread_id
      JOIN events origin ON origin.id=a.event_id
      WHERE anchor.source_id=$1 AND anchor.thread_id=$2 AND anchor.platform_message_id=$4
      AND (a.turn_id IS NOT NULL OR (a.task_reply_kind='result' AND EXISTS(
        SELECT 1 FROM tickets k WHERE k.id=a.ticket_id AND k.workflow='chat.lookup.v1')))
      AND (o.memory_epoch IS NULL OR o.memory_epoch=memory_epoch(a.source_id,a.thread_id,origin.actor_id))
      AND NOT EXISTS(SELECT 1 FROM turns tr JOIN events first ON first.id=tr.input_event_id
          JOIN events affected ON affected.thread_id=tr.thread_id AND affected.seq BETWEEN first.seq AND tr.input_watermark
          JOIN memory_hidden_events h ON h.event_id=affected.id WHERE tr.id=a.turn_id)
    )
    SELECT e.id::text,COALESCE(c.action_id::text,''),COALESCE(m.topic_id::text,'')
    FROM candidates c JOIN events e ON e.id=c.event_id JOIN events trigger ON trigger.id=$3
    JOIN qq_messages q ON q.event_id=e.id LEFT JOIN qq_topic_members m ON m.event_id=e.id
    WHERE e.source_id=$1 AND e.thread_id=$2 AND e.seq<trigger.seq AND NOT q.anonymous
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
		if err = rows.Scan(&ref.eventID, &ref.actionID, &ref.topicID); err != nil {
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
