package store

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
	"lunarvow/internal/model"
)

type Extraction struct {
	Job, Event, Worker string
	BindingID          string
	Scope              AccessScope
	Text               string
	Note               memory.Note
	Input              memory.Input
	Decision           memory.Decision
	// Decision.Schedules are proposals. Only these rows survived validation,
	// quota and a successful commit by this lease owner.
	CommittedSchedules []memory.PendingSchedule
	requestedKey       string
	Fence              int64
}

func (s *QQStore) ExtractionActive(ctx context.Context, x *Extraction) bool {
	if x.BindingID != "" {
		return x.gatewayActive(ctx, s.Pool, false) == nil
	}
	var live bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM jobs j JOIN events e ON e.id=j.owner_id JOIN sources s ON s.id=e.source_id
		WHERE j.id=$1 AND j.lease_owner=$2 AND j.fence=$3 AND j.status='running' AND j.lease_until>now() AND s.enabled
		AND `+manageableMemoryEvent+` AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id))`, x.Job, x.Worker, x.Fence).Scan(&live)
	return err == nil && live
}

func extractionLeaseSeconds(lease []time.Duration) float64 {
	if len(lease) > 0 && lease[0] > 0 {
		return max(30.0, lease[0].Seconds())
	}
	return 130.0
}

func (s *QQStore) ClaimExtraction(ctx context.Context, owner string, lease ...time.Duration) (*Extraction, error) {
	secs := extractionLeaseSeconds(lease)
	x, err := s.claimExtraction(ctx, owner, "", secs)
	if x != nil || err != nil {
		return x, err
	}
	return s.claimGatewayExtraction(ctx, owner, secs)
}
func (s *QQStore) ClaimTurnExtraction(ctx context.Context, owner string, t *Turn, lease ...time.Duration) (*Extraction, error) {
	var event string
	err := s.Pool.QueryRow(ctx, `SELECT e.id::text FROM jobs j JOIN events e ON e.id=j.owner_id
		WHERE e.source_id=$1 AND e.thread_id=$2 AND e.actor_id=$3 AND j.kind='a5_extract'
		AND (j.status='queued' OR (j.status='running' AND j.lease_until<=now()))
		AND e.seq BETWEEN (SELECT seq FROM events WHERE id=$4) AND $5 ORDER BY e.seq LIMIT 1`,
		s.SourceID, t.Thread, t.Message.Actor, t.Event, t.Watermark).Scan(&event)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.claimExtraction(ctx, owner, event, extractionLeaseSeconds(lease))
}
func (s *QQStore) TurnExtractionRunning(ctx context.Context, t *Turn) bool {
	var running bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM jobs j JOIN events e ON e.id=j.owner_id
		WHERE e.source_id=$1 AND e.thread_id=$2 AND e.actor_id=$3 AND j.kind='a5_extract' AND j.status='running'
		AND e.seq BETWEEN (SELECT seq FROM events WHERE id=$4) AND $5)`, s.SourceID, t.Thread, t.Message.Actor, t.Event, t.Watermark).Scan(&running)
	return err == nil && running
}
func (s *QQStore) claimExtraction(ctx context.Context, owner, event string, leaseSecs float64) (*Extraction, error) {
	if _, err := s.Pool.Exec(ctx, `UPDATE jobs j SET status=CASE WHEN attempt<max_attempts THEN 'queued' ELSE 'failed' END,lease_owner=NULL,lease_until=NULL
 WHERE j.kind='a5_extract' AND j.status='running' AND j.lease_until<=now()
 AND EXISTS(SELECT 1 FROM events e WHERE e.id=j.owner_id AND e.source_id=$1)`, s.SourceID); err != nil {
		return nil, err
	}
	x := &Extraction{Worker: owner, Scope: AccessScope{Source: s.SourceID}}
	err := s.Pool.QueryRow(ctx, `WITH pick AS (
   SELECT j.id FROM jobs j JOIN events e ON e.id=j.owner_id JOIN threads t ON t.id=e.thread_id JOIN sources s ON s.id=e.source_id
   WHERE j.kind='a5_extract' AND j.status='queued' AND j.run_after<=now() AND e.source_id=$1 AND s.enabled
	     AND `+manageableMemoryEvent+`
     AND ($3::uuid IS NULL OR e.id=$3)
     AND NOT EXISTS(
       SELECT FROM jobs r JOIN events re ON re.id=r.owner_id
       WHERE r.kind='a5_extract' AND r.status='running' AND r.lease_until>now() AND re.thread_id=e.thread_id)
     AND ($3::uuid IS NOT NULL OR (NOT e.chat_pending AND NOT EXISTS(
       SELECT FROM turns tr JOIN events first ON first.id=tr.input_event_id WHERE tr.thread_id=e.thread_id
       AND tr.status='running' AND e.seq BETWEEN first.seq AND tr.input_watermark)))
   ORDER BY j.created_at,j.id LIMIT 1 FOR UPDATE OF j, t SKIP LOCKED
 ), claimed AS (
   UPDATE jobs j SET status='running',lease_owner=$2,lease_until=now()+make_interval(secs=>$4),
   fence=fence+1,attempt=attempt+1 FROM pick p WHERE j.id=p.id RETURNING j.id,j.owner_id,j.fence,j.memory_key
 ) SELECT j.id::text,e.id::text,e.thread_id::text,e.actor_id,t.kind,coalesce(c.text_body,q.text_body),j.fence,coalesce(j.memory_key,'')
  FROM claimed j JOIN events e ON e.id=j.owner_id JOIN threads t ON t.id=e.thread_id
  JOIN qq_messages q ON q.event_id=e.id LEFT JOIN conversation_messages_cold c ON c.event_id=e.id`, s.SourceID, owner, emptyUUID(event), leaseSecs).
		Scan(&x.Job, &x.Event, &x.Scope.Thread, &x.Scope.Actor, &x.Scope.Kind, &x.Text, &x.Fence, &x.requestedKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	x.Input, err = memoryInput(ctx, s.Pool, x.Scope, x.Event, x.Text)
	return x, err
}
func (s *QQStore) CompleteExtraction(ctx context.Context, x *Extraction, accept bool, modelErr error) error {
	x.CommittedSchedules = nil
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT id FROM threads WHERE id=$1 FOR UPDATE`, x.Scope.Thread); err != nil {
		return err
	}
	status := "completed"
	if modelErr != nil {
		status, accept = "failed", false
	}
	key := x.Decision.Key
	if x.Decision.MemoryID != 0 {
		for _, fact := range x.Input.Facts {
			if fact.ID == x.Decision.MemoryID {
				key = fact.Key
				break
			}
		}
	}
	err = tx.QueryRow(ctx, `UPDATE jobs SET status=CASE WHEN $4='failed' AND attempt<max_attempts THEN 'queued' ELSE $4 END,lease_owner=NULL,lease_until=NULL
	,memory_key=coalesce(nullif($5,''),memory_key)
    WHERE id=$1 AND lease_owner=$2 AND fence=$3 AND status='running' AND lease_until>clock_timestamp() RETURNING status`, x.Job, x.Worker, x.Fence, status, key).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if modelErr != nil {
		slog.WarnContext(ctx, "记忆提炼调用失败", "event", x.Event, "code", model.Code(modelErr), "status", status, "retry", status == "queued")
	}
	if modelErr == nil && (x.Decision.Action == "none" || x.Decision.Action == "noop") {
		slog.InfoContext(ctx, "记忆语义决策完成（无需写入）", "event", x.Event)
	}
	if !accept {
		return tx.Commit(ctx)
	}
	if x.BindingID != "" {
		if err = x.gatewayActive(ctx, tx, true); errors.Is(err, pgx.ErrNoRows) {
			return tx.Commit(ctx)
		} else if err != nil {
			return err
		}
		if _, err = currentMemory(ctx, tx, x.Scope, true); err != nil {
			return err
		}
		if x.Decision.Action != "" {
			err = applyAdmittedDecision(ctx, tx, x.Scope, x.Event, x.Decision, x.Input, true)
		} else if x.Note.Key != "" {
			err = saveExtractedNote(ctx, tx, x.Scope, x.Note, x.Event, x.requestedKey)
		}
		if err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if _, err = currentMemory(ctx, tx, x.Scope, true); err != nil {
		return err
	}
	var eligible bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM events e JOIN sources s ON s.id=e.source_id WHERE e.id=$1
		AND e.source_id=$2 AND s.enabled AND `+manageableMemoryEvent+` AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id))`,
		x.Event, s.SourceID).Scan(&eligible); err != nil {
		return err
	}
	var pending []memory.PendingSchedule
	if eligible {
		if err = s.saveFollowup(ctx, tx, x); err != nil {
			return err
		}
		if x.Decision.Action != "" {
			err = applyMemoryDecision(ctx, tx, x.Scope, x.Event, x.Decision, x.Input)
		} else if x.Note.Key != "" {
			canAdd, e := s.memoryEligible(ctx, tx, x.Event)
			if e != nil {
				return e
			}
			if canAdd {
				err = saveExtractedNote(ctx, tx, x.Scope, x.Note, x.Event, x.requestedKey)
			}
		}
		if err != nil {
			return err
		}
		if pending, err = s.saveExtractedSchedules(ctx, tx, x); err != nil {
			return err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	x.CommittedSchedules = pending
	return nil
}
func queueExtraction(ctx context.Context, tx pgx.Tx, event, key string) error {
	_, err := tx.Exec(ctx, `INSERT INTO jobs(kind,owner_kind,owner_id,status,max_attempts,dedup_key,memory_key)
		VALUES('a5_extract','event',$1,'queued',2,$2,nullif($3,'')) ON CONFLICT(dedup_key) DO NOTHING`, event, "memory-extract:"+event, key)
	return err
}

func emptyUUID(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func saveExtractedNote(ctx context.Context, tx pgx.Tx, a AccessScope, n memory.Note, event, requestedKey string) error {
	visibility := "PRIVATE"
	if a.Kind == "group" {
		visibility = "GROUP_ONLY"
	}
	if requestedKey != "" {
		publish := n.Public
		n = memory.Describe(requestedKey, n.Body, event)
		n.Public = publish
		if _, err := tx.Exec(ctx, `DELETE FROM memory_suppressions WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND fact_key=$4 AND restriction='forget'`, a.Source, a.Thread, a.Actor, requestedKey); err != nil {
			return err
		}
		if err := retireMemoryFact(ctx, tx, a, requestedKey); err != nil {
			return err
		}
	} else {
		key := n.Key
		var previous string
		err := tx.QueryRow(ctx, `SELECT coalesce((SELECT full_body FROM memory_fact_contents WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND fact_key=$4 AND visibility=$5 AND active),'')`, a.Source, a.Thread, a.Actor, key, visibility).Scan(&previous)
		if err != nil {
			return err
		}
		if previous != "" && previous != n.Body && !memory.SingleValueKey(key) {
			n.Key = memory.Bound(key+"·"+n.Body, 120)
		}
		var blocked bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM memory_suppressions WHERE source_id=$1 AND thread_id=$2 AND subject=$3
			AND fact_key IN ($4,$5) AND restriction='forget') OR EXISTS(
			SELECT FROM jobs j JOIN events newer ON newer.id=j.owner_id JOIN events original ON original.id=$6
			WHERE newer.thread_id=$2 AND newer.actor_id=$3 AND (CASE WHEN original.kind='gateway_dm' THEN newer.received_at>original.received_at ELSE newer.seq>original.seq END) AND j.kind='a5_extract' AND j.memory_key IN ($4,$5))`,
			a.Source, a.Thread, a.Actor, key, n.Key, event).Scan(&blocked)
		if err != nil || blocked {
			return err
		}
		if previous != "" && previous != n.Body && memory.SingleValueKey(key) {
			if err := retireMemoryFact(ctx, tx, a, key); err != nil {
				return err
			}
		}
	}
	return insertNote(ctx, tx, a, visibility, n, event)
}
