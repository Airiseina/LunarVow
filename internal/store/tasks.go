package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"lunarvow/internal/qq"
	"lunarvow/internal/task"
)

type TaskRun struct {
	ID, Revision, Fence  int64
	Owner, Thread, Event string
	Deadline             time.Time
	Destination          qq.Message
	Query                string
	Exhausted            bool
}
type TicketView struct {
	ID, Revision                  int64
	Goal, State, Checkpoint, Kind string
	Deadline                      time.Time
	Pending, Confirmed, Uncertain int
	Results                       []string
}

func (s *QQStore) ClaimTask(ctx context.Context, owner string) (*TaskRun, error) {
	if _, err := s.Pool.Exec(ctx, `UPDATE tickets SET state='expired' WHERE source_id=$1 AND deadline_at<=now()
      AND state IN ('queued','running','waiting_external','waiting_user')`, s.SourceID); err != nil {
		return nil, err
	}
	// Work-state mutations all lock the ticket. A concurrent update invalidates
	// this snapshot rather than combining an old checkpoint with a new revision.
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	r := &TaskRun{Owner: owner}
	err = tx.QueryRow(ctx, `SELECT t.id,t.input_revision,t.thread_id::text,t.origin_event_id::text,t.requester,t.deadline_at,
        h.logical_key,h.kind,COALESCE(h.group_id,''),t.goal,w.fence>=2
      FROM tickets t JOIN worker_states w ON w.ticket_id=t.id JOIN threads h ON h.id=t.thread_id
       JOIN mandates m ON m.ticket_id=t.id AND m.thread_id=t.thread_id AND m.requester=t.requester
       JOIN sources s ON s.id=t.source_id
      WHERE t.source_id=$1 AND t.workflow='chat.lookup.v1' AND s.enabled AND m.capability='chat.lookup'
      AND m.policy_revision=0 AND m.registry_revision=2 AND t.deadline_at>now()
      AND (t.state='queued' OR t.state='running' AND w.lease_until<=now())
      ORDER BY w.next_run_at,t.id LIMIT 1 FOR UPDATE OF t SKIP LOCKED`, s.SourceID).
		Scan(&r.ID, &r.Revision, &r.Thread, &r.Event, &r.Destination.Actor, &r.Deadline,
			&r.Destination.ThreadKey, &r.Destination.Kind, &r.Destination.Group, &r.Query, &r.Exhausted)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err = tx.QueryRow(ctx, `UPDATE worker_states SET lease_owner=$2,lease_until=clock_timestamp()+interval '10 seconds',
        fence=fence+1 WHERE ticket_id=$1 RETURNING fence`, r.ID, owner).Scan(&r.Fence); err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `UPDATE tickets SET state='running' WHERE id=$1`, r.ID); err != nil {
		return nil, err
	}
	return r, tx.Commit(ctx)
}

func (s *QQStore) TaskRunning(ctx context.Context, r *TaskRun) bool {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM tickets t JOIN worker_states w ON w.ticket_id=t.id
		WHERE t.id=$1 AND t.source_id=$2 AND t.state='running' AND t.input_revision=$3 AND w.fence=$4
		AND w.lease_owner=$5 AND least(w.lease_until,t.deadline_at)>clock_timestamp())`,
		r.ID, s.SourceID, r.Revision, r.Fence, r.Owner).Scan(&ok)
	return err == nil && ok
}

func (s *QQStore) RenewTask(ctx context.Context, r *TaskRun) (bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if err = s.lockTaskRun(ctx, tx, r, nil); errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	_, err = tx.Exec(ctx, `UPDATE worker_states SET lease_until=clock_timestamp()+interval '10 seconds' WHERE ticket_id=$1`, r.ID)
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}
func (s *QQStore) lockTaskRun(ctx context.Context, tx pgx.Tx, r *TaskRun, parent *int64) error {
	var id int64
	err := tx.QueryRow(ctx, `SELECT COALESCE(t.parent_ticket_id,0) FROM tickets t JOIN worker_states w ON w.ticket_id=t.id
        WHERE t.id=$1 AND t.source_id=$2 AND t.input_revision=$3 AND t.state='running' AND t.deadline_at>clock_timestamp()
        AND w.fence=$4 AND w.lease_owner=$5 AND w.lease_until>clock_timestamp() FOR UPDATE OF t`,
		r.ID, s.SourceID, r.Revision, r.Fence, r.Owner).Scan(&id)
	if err == nil && parent != nil {
		*parent = id
	}
	return err
}

func (s *QQStore) FinishTask(ctx context.Context, r *TaskRun, evidence task.SearchEvidence, unsuccessful bool, p qq.Policy) (bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	// Match admission's thread-before-ticket lock order when cancellation races completion.
	if _, err = tx.Exec(ctx, `SELECT id FROM threads WHERE id=$1 FOR UPDATE`, r.Thread); err != nil {
		return false, err
	}
	var parent int64
	if err = s.lockTaskRun(ctx, tx, r, &parent); errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	status := "succeeded"
	if unsuccessful {
		status = "failed"
	}
	data, err := json.Marshal(evidence.Links)
	if err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, `UPDATE tickets SET state=$2,result=$3 WHERE id=$1`, r.ID, status, data); err != nil {
		return false, err
	}
	public, err := json.Marshal(evidence)
	if err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, `UPDATE worker_states SET checkpoint='done',external_result=$2,lease_owner=NULL,lease_until=NULL WHERE ticket_id=$1`, r.ID, string(public)); err != nil {
		return false, err
	}
	if parent == 0 && p.CanSend(r.Destination.Kind, r.Destination.Group) {
		if err = assign(ctx, tx, r.Event, r.Destination.Actor, "chat", r.ID); err != nil {
			return false, err
		}
		if _, err = tx.Exec(ctx, `UPDATE events SET chat_pending=true WHERE id=$1`, r.Event); err != nil {
			return false, err
		}
	}
	return true, tx.Commit(ctx)
}

func cancelTicket(ctx context.Context, tx pgx.Tx, id int64, actor string) (bool, error) {
	cmd, err := tx.Exec(ctx, `UPDATE tickets SET state='cancelled',input_revision=input_revision+1
        WHERE id=$1 AND state IN ('queued','running','waiting_external','waiting_user') AND deadline_at>clock_timestamp()`, id)
	if err != nil || cmd.RowsAffected() == 0 {
		return false, err
	}
	if _, err = tx.Exec(ctx, `UPDATE worker_states SET lease_owner=NULL,lease_until=NULL WHERE ticket_id=$1`, id); err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM subscriptions WHERE ticket_id=$1`, id); err != nil {
		return false, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason)
      VALUES($1,'cancel','ticket',$2::bigint::text,'user cancellation')`, actor, id)
	return err == nil, err
}

type Tasks struct{ Pool *pgxpool.Pool }

func (s Tasks) Cancel(ctx context.Context, id int64, admin string) (bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	changed, err := cancelTicket(ctx, tx, id, "admin:"+admin)
	if err != nil {
		return false, err
	}
	return changed, tx.Commit(ctx)
}
func (s Tasks) List(ctx context.Context, id int64) ([]TicketView, error) {
	rows, err := s.Pool.Query(ctx, `SELECT t.id,t.input_revision,t.goal,t.state,w.checkpoint,h.kind,t.deadline_at,
        d.pending,d.confirmed,d.uncertain,t.result
      FROM (SELECT * FROM tickets WHERE ($1::bigint=0 OR id=$1) ORDER BY id DESC LIMIT 40) t
      JOIN worker_states w ON w.ticket_id=t.id JOIN threads h ON h.id=t.thread_id
      CROSS JOIN LATERAL(SELECT count(*) FILTER(WHERE o.status IN ('pending','sending')) AS pending,
         count(*) FILTER(WHERE o.status='confirmed') AS confirmed,
         count(*) FILTER(WHERE o.status IN ('unknown','needs_attention')) AS uncertain
         FROM actions a JOIN outbox o ON o.action_id=a.id WHERE a.ticket_id=t.id AND a.task_reply_kind='result' AND a.input_revision=t.input_revision) d
      ORDER BY t.id DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TicketView
	for rows.Next() {
		var v TicketView
		var data []byte
		if err = rows.Scan(&v.ID, &v.Revision, &v.Goal, &v.State, &v.Checkpoint, &v.Kind, &v.Deadline, &v.Pending, &v.Confirmed, &v.Uncertain, &data); err != nil {
			return nil, err
		}
		if len(data) > 0 {
			if err = json.Unmarshal(data, &v.Results); err != nil {
				return nil, err
			}
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
