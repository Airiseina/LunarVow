package store

import (
	"context"
	"time"

	"lunarvow/internal/memory"
)

// MaintainMemory processes bounded batches. Per-event claims survive restarts and
// don't skip a late-committing event behind the reported high-water mark.
func (s *QQStore) MaintainMemory(ctx context.Context) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO memory_maintenance(source_id) VALUES($1) ON CONFLICT DO NOTHING`, s.SourceID); err != nil {
		return err
	}
	var next time.Time
	if err = tx.QueryRow(ctx, `SELECT next_run_at FROM memory_maintenance WHERE source_id=$1 FOR UPDATE`, s.SourceID).Scan(&next); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT e.id::text,e.thread_id::text,e.actor_id,t.kind,q.text_body,e.memory_order
     FROM events e JOIN qq_messages q ON q.event_id=e.id JOIN threads t ON t.id=e.thread_id
     WHERE e.source_id=$1 AND t.kind IN ('dm','group') AND NOT q.anonymous
       AND `+eligibleMemoryEvent+`
       AND NOT EXISTS(SELECT 1 FROM memory_processed p WHERE p.event_id=e.id)
       AND NOT EXISTS(SELECT 1 FROM memory_hidden_events h WHERE h.event_id=e.id)
       AND (EXISTS(SELECT 1 FROM turns x WHERE x.thread_id=e.thread_id AND x.status='completed'
                  AND e.seq BETWEEN (SELECT seq FROM events WHERE id=x.input_event_id) AND x.input_watermark)
         OR (e.qq_observed AND q.text_body<>''))
     ORDER BY e.memory_order LIMIT 20`, s.SourceID)
	if err != nil {
		return err
	}
	type candidate struct {
		a           AccessScope
		event, body string
		order       int64
	}
	var all []candidate
	for rows.Next() {
		c := candidate{a: AccessScope{Source: s.SourceID}}
		if err = rows.Scan(&c.event, &c.a.Thread, &c.a.Actor, &c.a.Kind, &c.body, &c.order); err != nil {
			rows.Close()
			return err
		}
		all = append(all, c)
	}
	rows.Close()
	if rows.Err() != nil {
		return rows.Err()
	}
	var latest int64
	for _, c := range all {
		latest = c.order
		if _, command := memory.Parse(c.body); !command && memory.CanClassify(c.body) {
			if s.Memory.ClassifyConversations {
				if err = queueExtraction(ctx, tx, c.event, ""); err != nil {
					return err
				}
			} else if note, ok := memory.NaturalNote(c.body, c.event); ok {
				if err = saveExtractedNote(ctx, tx, c.a, note, c.event, ""); err != nil {
					return err
				}
			}
		}
		if _, err = tx.Exec(ctx, `INSERT INTO memory_processed(event_id) VALUES($1) ON CONFLICT DO NOTHING`, c.event); err != nil {
			return err
		}
	}
	if latest != 0 {
		if _, err = tx.Exec(ctx, `UPDATE memory_maintenance SET event_cursor=GREATEST(event_cursor,$2) WHERE source_id=$1`, s.SourceID, latest); err != nil {
			return err
		}
	}
	// Unpublished library entries are controlled by the administrator.
	if _, err = tx.Exec(ctx, `UPDATE user_memories SET trajectory_state='cold' WHERE id IN
		(SELECT id FROM user_memories WHERE source_id=$1 AND visibility='BOT_PUBLIC' AND active AND NOT external_allowed
		 AND trajectory_state IS DISTINCT FROM 'cold' ORDER BY id LIMIT 40)`, s.SourceID); err != nil {
		return err
	}
	if !time.Now().Before(next) {
		// Drop duplicate unbacked candidates that were already queued when another
		// conversation rejected the same asset. Manual bookmarks always survive.
		if _, err = tx.Exec(ctx, `DELETE FROM qq_media_items m USING qq_media_rejected r
 WHERE m.source_id=$1 AND r.source_id=m.source_id AND r.asset_key=m.asset_key
 AND r.rejected_at>now()-interval '30 days'
 AND NOT m.is_manual AND m.state='pending' AND m.blob_sha IS NULL AND m.storage_key=''
 AND m.platform_ref->>'type'='image'`, s.SourceID); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `DELETE FROM qq_media_rejected WHERE source_id=$1 AND rejected_at<now()-interval '30 days'`, s.SourceID); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE qq_messages SET text_body='',segments='[]'::jsonb WHERE event_id IN (
          SELECT e.id FROM events e JOIN qq_messages q ON q.event_id=e.id WHERE e.source_id=$1 AND e.qq_observed AND NOT q.memory_eligible
          AND e.received_at<now()-interval '14 days' AND (q.text_body<>'' OR q.segments<>'[]'::jsonb) ORDER BY e.received_at LIMIT 200)`, s.SourceID); err != nil {
			return err
		}
		// Expired artifacts are filtered on every read; this pass bounds disk use.
		files, err := tx.Exec(ctx, `DELETE FROM memory_artifacts WHERE id IN (
     SELECT d.id FROM memory_artifacts d JOIN memory_collections c ON c.id=d.collection_id
     WHERE c.source_id=$1 AND d.expires_at<=now() ORDER BY d.id LIMIT 20)`, s.SourceID)
		if err != nil {
			return err
		}
		turns, err := tx.Exec(ctx, `UPDATE turns SET context_archived_at=now() WHERE id IN (
     SELECT tr.id FROM turns tr JOIN events e ON e.id=tr.input_event_id
     WHERE e.source_id=$1 AND tr.status NOT IN ('running','queued') AND tr.context_archived_at IS NULL
       AND tr.created_at<now()-interval '3 days' ORDER BY tr.created_at LIMIT 20)`, s.SourceID)
		if err != nil {
			return err
		}
		summaries, err := tx.Exec(ctx, `DELETE FROM memory_summaries WHERE thread_id IN (
		  SELECT ms.thread_id FROM memory_summaries ms JOIN threads t ON t.id=ms.thread_id
		  WHERE ms.epoch<>memory_epoch($1,t.id,t.owner_id) AND EXISTS
		  (SELECT 1 FROM events e WHERE e.thread_id=ms.thread_id AND e.source_id=$1) LIMIT 20)`, s.SourceID)
		if err != nil {
			return err
		}
		if files.RowsAffected() < 20 && turns.RowsAffected() < 20 && summaries.RowsAffected() < 20 {
			_, err = tx.Exec(ctx, `UPDATE memory_maintenance SET next_run_at=(date_trunc('day',now() AT TIME ZONE 'Asia/Shanghai')
      +interval '1 day 3 hours') AT TIME ZONE 'Asia/Shanghai' WHERE source_id=$1`, s.SourceID)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
