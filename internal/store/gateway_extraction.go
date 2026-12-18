package store

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
)

func (s *QQStore) ensureFriendThread(ctx context.Context, actor string) (string, error) {
	var thread string
	err := s.Pool.QueryRow(ctx, `INSERT INTO threads(logical_key,kind,owner_id)
 SELECT 'qq:'||account_id||':dm:'||$2,'dm',$2 FROM sources WHERE id=$1
 ON CONFLICT(logical_key) DO UPDATE SET logical_key=excluded.logical_key RETURNING id::text`, s.SourceID, actor).Scan(&thread)
	return thread, err
}

func (x *Extraction) gatewayActive(ctx context.Context, q taskQuery, writing bool) error {
	suffix := ` AND j.status='running' AND j.lease_until>now() AND j.lease_owner=$7`
	args := []any{x.Event, x.BindingID, x.Scope.Source, x.Job, x.Fence, x.Scope.Actor}
	if writing {
		suffix = " FOR SHARE OF b,r,m"
	} else {
		args = append(args, x.Worker)
	}
	var ok bool
	return q.QueryRow(ctx, `SELECT true FROM channel_messages m JOIN sources s ON s.id=m.source_id AND s.enabled
 JOIN platform_identity_bindings b ON b.gateway_source_id=m.source_id AND b.external_user_id=m.peer_id
 JOIN qq_relations r ON r.source_id=b.qq_source_id AND r.actor_id=b.qq_actor_id AND r.score>=60
 JOIN jobs j ON j.owner_id=m.event_id
 WHERE m.event_id=$1 AND b.id=$2 AND b.qq_source_id=$3 AND j.id=$4 AND j.fence=$5 AND b.qq_actor_id=$6 AND b.status='approved' AND NOT m.revoked
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=m.event_id)`+suffix, args...).Scan(&ok)
}

// Pin queued work to the binding that admitted it, even after a peer rebinds.
func (s *QQStore) claimGatewayExtraction(ctx context.Context, owner string, secs float64) (*Extraction, error) {
	x := &Extraction{Worker: owner, Scope: AccessScope{Source: s.SourceID, Kind: "dm"}}
	_, err := s.Pool.Exec(ctx, `UPDATE jobs j SET status='failed',lease_owner=NULL,lease_until=NULL
 WHERE kind='a5_extract' AND status='running' AND lease_until<=now() AND attempt>=max_attempts
 AND EXISTS(SELECT FROM channel_messages m JOIN platform_identity_bindings b ON b.gateway_source_id=m.source_id AND b.external_user_id=m.peer_id
 WHERE m.event_id=j.owner_id AND b.qq_source_id=$1)`, s.SourceID)
	if err != nil {
		return nil, err
	}
	err = s.Pool.QueryRow(ctx, `WITH pick AS (
 SELECT j.id,m.event_id,m.text_body,b.id binding,b.qq_actor_id FROM jobs j JOIN channel_messages m ON m.event_id=j.owner_id
 JOIN platform_identity_bindings b ON b.gateway_source_id=m.source_id AND b.external_user_id=m.peer_id AND b.qq_source_id=$1
 AND (j.dedup_key='memory-extract:'||m.event_id::text||':'||b.id::text OR
 (j.dedup_key='memory-extract:'||m.event_id::text AND b.created_at<=j.created_at AND (b.status='approved' OR b.reviewed_at>=j.created_at)))
 WHERE j.kind='a5_extract' AND j.attempt<j.max_attempts AND ((j.status='queued' AND j.run_after<=now()) OR (j.status='running' AND j.lease_until<=now()))
 ORDER BY j.created_at LIMIT 1 FOR UPDATE OF j SKIP LOCKED)
 UPDATE jobs j SET status='running',lease_owner=$2,lease_until=now()+make_interval(secs=>$3),fence=fence+1,attempt=attempt+1
 FROM pick p WHERE j.id=p.id RETURNING j.id::text,p.event_id::text,p.text_body,p.binding::text,p.qq_actor_id,j.fence`, s.SourceID, owner, secs).Scan(&x.Job, &x.Event, &x.Text, &x.BindingID, &x.Scope.Actor, &x.Fence)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err = x.gatewayActive(ctx, s.Pool, false); errors.Is(err, pgx.ErrNoRows) {
		_, err = s.Pool.Exec(ctx, `UPDATE jobs SET status='completed',lease_owner=NULL,lease_until=NULL WHERE id=$1 AND fence=$2 AND status='running'`, x.Job, x.Fence)
		return nil, err
	} else if err != nil {
		return nil, err
	}
	x.Scope.Thread, err = s.ensureFriendThread(ctx, x.Scope.Actor)
	if err != nil {
		return nil, err
	}
	x.Scope.Event = x.Event
	x.Input, err = memoryInput(ctx, s.Pool, x.Scope, x.Event, x.Text)
	return x, err
}
