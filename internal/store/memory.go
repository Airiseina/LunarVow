package store

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
	"lunarvow/internal/qq"
	"lunarvow/internal/trace"
)

type AccessScope struct {
	Source, Thread, Actor, Kind, Group, Event string
	current                                   string
	opener                                    bool
}

// All long-term memory entry points require both the original admission decision
// and current eligibility. Later increases never promote old conversations.
const eligibleMemoryEvent = `EXISTS(SELECT 1 FROM qq_messages admitted
    JOIN qq_relations r ON r.source_id=e.source_id AND r.actor_id=e.actor_id AND r.score>=60
    WHERE admitted.event_id=e.id AND admitted.memory_eligible
    AND NOT EXISTS(SELECT 1 FROM qq_group_activity g WHERE g.thread_id=e.thread_id AND g.score<0))`

// A newly eligible turn cannot authorize historical personal facts with no admission evidence.
const admittedMemoryFact = `(m.admin_curated OR m.visibility='BOT_PUBLIC' OR m.visibility IN ('PRIVATE','GROUP_ONLY') AND EXISTS(
    SELECT FROM events origin JOIN qq_messages q ON q.event_id=origin.id
    WHERE origin.id=m.source_event_id AND origin.source_id=m.source_id AND origin.actor_id=m.subject
      AND q.memory_eligible AND q.sender_is_friend AND NOT q.anonymous)
 OR m.visibility='PRIVATE' AND EXISTS(SELECT FROM channel_messages cm JOIN memory_evidence me ON me.event_id=cm.event_id
 WHERE cm.event_id=m.source_event_id AND me.memory_id=m.id))`

func (s *QQStore) memoryEligible(ctx context.Context, q taskQuery, event string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT `+eligibleMemoryEvent+` FROM events e WHERE e.id=$1 AND e.source_id=$2`, event, s.SourceID).Scan(&ok)
	return ok, err
}

func (s *QQStore) scope(thread string, m qq.Message) AccessScope {
	return AccessScope{Source: s.SourceID, Thread: thread, Actor: m.Actor, Kind: m.Kind, Group: m.Group}
}
func currentMemory(ctx context.Context, q taskQuery, a AccessScope, lock bool) (int64, error) {
	var epoch int64
	args := []any{a.Source, a.Thread, a.Actor}
	if lock {
		var acquired any
		if err := q.QueryRow(ctx, "SELECT lock_memory_scope($1,NULLIF($2,'')::uuid,$3)", args...).Scan(&acquired); err != nil {
			return 0, err
		}
	}
	// A fresh statement observes edits that committed while the scope lock waited.
	err := q.QueryRow(ctx, "SELECT memory_epoch($1,NULLIF($2,'')::uuid,$3)", args...).Scan(&epoch)
	return epoch, err
}
func retireMemoryFact(ctx context.Context, tx pgx.Tx, a AccessScope, key string) error {
	if _, err := tx.Exec(ctx, `UPDATE jobs j SET status='cancelled',lease_owner=NULL,lease_until=NULL FROM events e
		WHERE j.owner_id=e.id AND e.source_id=$1 AND e.thread_id=$2 AND e.actor_id=$3 AND j.kind='a5_extract'
		AND j.memory_key=$4 AND j.status IN ('queued','running')`, a.Source, a.Thread, a.Actor, key); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO memory_hidden_events
		SELECT DISTINCT me.event_id FROM memory_evidence me JOIN user_memories m ON m.id=me.memory_id
		WHERE m.source_id=$1 AND m.thread_id=$2 AND m.subject=$3 AND m.fact_key=$4 AND m.active ON CONFLICT DO NOTHING`, a.Source, a.Thread, a.Actor, key); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE user_memories SET active=false,body='',card='{}',valid_to=now()
		WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND fact_key=$4 AND active`, a.Source, a.Thread, a.Actor, key)
	return err
}

func insertNote(ctx context.Context, tx pgx.Tx, a AccessScope, visibility string, n memory.Note, event string) error {
	// Reserve a hot slot even when the embedding service or the night job is offline.
	// Deferred originals remain authorized, searchable and eligible for later clustering.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,605))`, a.Thread+":"+a.Actor); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `WITH overflow AS (
		SELECT id FROM user_memories WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND active
		AND visibility IN ('PRIVATE','GROUP_ONLY') AND coalesce(trajectory_state,'candidate')='candidate'
		AND NOT EXISTS(SELECT FROM user_memories WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND visibility=$4 AND fact_key=$5 AND active)
		ORDER BY valid_from DESC,id DESC OFFSET 79)
		UPDATE user_memories m SET trajectory_state='deferred' FROM overflow o WHERE m.id=o.id`, a.Source, a.Thread, a.Actor, visibility, n.Key); err != nil {
		return err
	}
	card, err := json.Marshal(n.Card)
	if err != nil {
		return err
	}
	shareable := n.Public || visibility == "GROUP_ONLY"
	_, err = tx.Exec(ctx, `WITH f AS (
  INSERT INTO user_memories(source_id,thread_id,subject,fact_key,body,visibility,external_allowed,revision,source_event_id,bot_shareable,visibility_level,note_format,memory_type,card,trajectory_state)
  VALUES($1,$2,$3,$4,$5,$6,true,nextval('memory_version_seq'),$7,$8,CASE WHEN $8 AND NOT EXISTS(SELECT FROM memory_suppressions
       WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND fact_key=$4 AND restriction='private')
       THEN 'chat_shareable' ELSE 'private_only' END,$9,$10,$11,CASE WHEN $12 THEN 'candidate' END)
  ON CONFLICT DO NOTHING RETURNING id
 ), evidence AS (
   SELECT id FROM f UNION ALL SELECT id FROM memory_fact_contents WHERE source_id=$1 AND thread_id=$2 AND subject=$3
   AND fact_key=$4 AND full_body=$5 AND visibility=$6 AND active
 ) INSERT INTO memory_evidence(memory_id,event_id) SELECT id,$7 FROM evidence ON CONFLICT DO NOTHING`, a.Source, a.Thread, a.Actor, n.Key, n.Body, visibility, event, shareable, n.Format, n.Kind, card, n.FromTrajectory)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO memory_relations(source_id,thread_id,subject) VALUES($1,$2,$3)
   ON CONFLICT(source_id,thread_id,subject) DO UPDATE SET updated_at=now()`, a.Source, a.Thread, a.Actor)
	if err == nil {
		level := "private_only"
		_ = tx.QueryRow(ctx, `SELECT visibility_level FROM user_memories WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND fact_key=$4 AND active`, a.Source, a.Thread, a.Actor, n.Key).Scan(&level)
		slog.InfoContext(ctx, "记忆提炼已保存", append(trace.MemoryFields(n.Key, n.Body, n.Format, n.Kind, level), "event", event)...)
	}
	return err
}
