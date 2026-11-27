package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
	"lunarvow/internal/redline"
	"lunarvow/internal/task"
)

type RouteRun struct {
	ID, Event, Thread, Owner string
	Fence, Seq               int64
	Exhausted                bool
	Received                 time.Time
	Message                  qq.Message
}

// An earlier unresolved route may become either a lookup or a normal chat.
// Workers must observe that decision before advancing the same conversation.
const unresolvedLookup = `(EXISTS(SELECT 1 FROM jobs j WHERE j.owner_id=prior.id AND j.kind='chat_lookup_route'
    AND j.status IN ('queued','running')) OR EXISTS(SELECT 1 FROM tickets k WHERE k.origin_event_id=prior.id
    AND k.workflow='chat.lookup.v1' AND k.state IN ('queued','running') AND k.deadline_at>now()) OR (prior.chat_pending AND EXISTS(SELECT FROM event_assignments a WHERE a.event_id=prior.id AND a.ticket_id IS NOT NULL)))`

func (s *QQStore) ClaimRoute(ctx context.Context, owner string) (*RouteRun, error) {
	r := &RouteRun{Owner: owner}
	err := s.Pool.QueryRow(ctx, `WITH candidate AS (
      SELECT j.id FROM jobs j JOIN events e ON e.id=j.owner_id JOIN sources s ON s.id=e.source_id
      JOIN threads t ON t.id=e.thread_id
      WHERE j.kind='chat_lookup_route' AND e.source_id=$1 AND s.enabled AND
       (j.status='queued' OR j.status='running' AND j.lease_until<=now())
      AND NOT EXISTS(SELECT 1 FROM turns tr WHERE tr.thread_id=t.id AND tr.status IN ('queued','running'))
      AND NOT EXISTS(SELECT 1 FROM events prior WHERE prior.thread_id=t.id AND prior.seq<e.seq
        AND ((prior.chat_pending AND NOT prior.qq_observed) OR `+unresolvedLookup+`))
      ORDER BY j.created_at,j.id LIMIT 1 FOR UPDATE OF j,t SKIP LOCKED
    ), claimed AS (
      UPDATE jobs j SET status='running',lease_owner=$2,lease_until=now()+interval '25 seconds',
        fence=fence+1,attempt=LEAST(attempt+1,max_attempts)
      FROM candidate c WHERE j.id=c.id RETURNING j.id,j.owner_id,j.fence,j.attempt
    ) SELECT j.id::text,e.id::text,e.thread_id::text,j.fence,e.seq,e.received_at,
      t.logical_key,t.kind,COALESCE(t.group_id,''),e.actor_id,q.text_body,q.anonymous,j.fence>j.attempt
      FROM claimed j JOIN events e ON e.id=j.owner_id JOIN threads t ON t.id=e.thread_id
      JOIN qq_messages q ON q.event_id=e.id`, s.SourceID, owner).
		Scan(&r.ID, &r.Event, &r.Thread, &r.Fence, &r.Seq, &r.Received, &r.Message.ThreadKey, &r.Message.Kind, &r.Message.Group,
			&r.Message.Actor, &r.Message.Text, &r.Message.Anonymous, &r.Exhausted)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return r, err
}
func (s *QQStore) FinishRoute(ctx context.Context, r *RouteRun, d task.Decision, p qq.Policy, lookupEnabled bool) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE jobs SET status='completed',lease_owner=NULL,lease_until=NULL
      WHERE id=$1 AND status='running' AND fence=$2 AND lease_owner=$3 AND lease_until>clock_timestamp()`, r.ID, r.Fence, r.Owner)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if _, err = tx.Exec(ctx, `SELECT id FROM threads WHERE id=$1 FOR UPDATE`, r.Thread); err != nil {
		return err
	}
	var enabled bool
	if err = tx.QueryRow(ctx, `SELECT enabled FROM sources WHERE id=$1 FOR SHARE`, s.SourceID).Scan(&enabled); err != nil {
		return err
	}
	allowed, err := s.replyAllowed(ctx, tx, r.Message.Kind, r.Message.Actor, r.Message.Group, p.AdminID, redline.Clear)
	if err != nil {
		return err
	}
	if !enabled || !allowed || !p.CanSend(r.Message.Kind, r.Message.Group) || (r.Message.Kind == "group" && time.Since(r.Received) >= 60*time.Second) {
		if err = assign(ctx, tx, r.Event, r.Message.Actor, "clarification", 0); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if lookupEnabled && d.Kind == "lookup" && !r.Message.Anonymous && time.Since(r.Received) < 45*time.Second {
		var active int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM tickets WHERE thread_id=$1 AND workflow='chat.lookup.v1' AND state IN ('queued','running') AND deadline_at>now()`, r.Thread).Scan(&active); err != nil {
			return err
		}
		if active < 2 {
			var id int64
			if err = tx.QueryRow(ctx, `INSERT INTO tickets(source_id,thread_id,origin_event_id,requester,workflow,goal,state,deadline_at)
                VALUES($1,$2,$3,$4,'chat.lookup.v1',$5,'queued',$6) RETURNING id`, s.SourceID, r.Thread, r.Event, r.Message.Actor, d.Query, r.Received.Add(180*time.Second)).Scan(&id); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO mandates(ticket_id,requester,thread_id,capability,registry_revision) VALUES($1,$2,$3,'chat.lookup',2)`,
				id, r.Message.Actor, r.Thread); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO worker_states(ticket_id) VALUES($1)`, id); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO ticket_inputs(ticket_id,event_id,intent_part,actor_id,kind,body,input_revision)
              VALUES($1,$2,0,$3,'goal',$4,1)`, id, r.Event, r.Message.Actor, d.Query); err != nil {
				return err
			}
			if err = assign(ctx, tx, r.Event, r.Message.Actor, "task", id); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
	}
	if err = assign(ctx, tx, r.Event, r.Message.Actor, "chat", 0); err != nil {
		return err
	}
	if err = s.acceptChat(ctx, tx, r.Message, r.Event, r.Thread); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
