package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
)

type Extraction struct {
	Job, Event, Worker, Key, Value string
	Scope                          AccessScope
	Epoch, Fence                   int64
}

func (s *QQStore) ClaimExtraction(ctx context.Context, owner string) (*Extraction, error) {
	// An uncertain model attempt is not automatically resent.
	if _, err := s.Pool.Exec(ctx, `UPDATE jobs j SET status='failed',lease_owner=NULL,lease_until=NULL
 WHERE j.kind='a5_extract' AND j.status='running' AND j.lease_until<=now()
 AND EXISTS(SELECT 1 FROM events e WHERE e.id=j.owner_id AND e.source_id=$1)`, s.SourceID); err != nil {
		return nil, err
	}
	x := &Extraction{Worker: owner, Scope: AccessScope{Source: s.SourceID}}
	var body string
	err := s.Pool.QueryRow(ctx, `WITH pick AS (
   SELECT j.id FROM jobs j JOIN events e ON e.id=j.owner_id JOIN sources s ON s.id=e.source_id
   WHERE j.kind='a5_extract' AND j.status='queued' AND j.run_after<=now() AND e.source_id=$1 AND s.enabled
   ORDER BY j.created_at,j.id LIMIT 1 FOR UPDATE OF j SKIP LOCKED
 ), claimed AS (
   UPDATE jobs j SET status='running',lease_owner=$2,lease_until=now()+interval '16 seconds',
   fence=fence+1,attempt=attempt+1 FROM pick p WHERE j.id=p.id RETURNING j.id,j.owner_id,j.fence
 ) SELECT j.id::text,e.id::text,e.thread_id::text,e.actor_id,t.kind,q.text_body,j.fence,clock.epoch
  FROM claimed j JOIN events e ON e.id=j.owner_id JOIN threads t ON t.id=e.thread_id
  JOIN qq_messages q ON q.event_id=e.id CROSS JOIN memory_clock clock`, s.SourceID, owner).
		Scan(&x.Job, &x.Event, &x.Scope.Thread, &x.Scope.Actor, &x.Scope.Kind, &body, &x.Fence, &x.Epoch)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if i, ok := memory.Parse(body); ok && i.Kind == "extract" {
		x.Key, x.Value, _ = memory.Extract(i.Value)
	}
	return x, nil
}
func (s *QQStore) CompleteExtraction(ctx context.Context, x *Extraction, accept bool) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT id FROM threads WHERE id=$1 FOR UPDATE`, x.Scope.Thread); err != nil {
		return err
	}
	epoch, err := currentMemory(ctx, tx, true)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE jobs SET status='completed',lease_owner=NULL,lease_until=NULL
    WHERE id=$1 AND lease_owner=$2 AND fence=$3 AND status='running' AND lease_until>clock_timestamp()`, x.Job, x.Worker, x.Fence)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if accept && epoch == x.Epoch && x.Key != "" && x.Value != "" {
		var blocked bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM memory_suppressions WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND fact_key=$4)
    OR (SELECT count(*) FROM memories WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND active)>=80`,
			x.Scope.Source, x.Scope.Thread, x.Scope.Actor, x.Key).Scan(&blocked); err != nil {
			return err
		}
		visibility := "PRIVATE"
		if x.Scope.Kind == "group" {
			visibility = "GROUP_ONLY"
		}
		if !blocked {
			if err = insertMemory(ctx, tx, x.Scope, visibility, x.Key, x.Value, x.Event, epoch, false); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}
