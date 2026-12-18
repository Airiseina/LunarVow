package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type GatewayTurn struct {
	ID, EventID, Status, RouteKind, VideoContext, SearchContext, ThreadID, Platform, AccountID string
	Fence                                                                                      int64
	Deadline                                                                                   time.Time
	Message                                                                                    ChannelInboxEvent
}

func enqueueGatewayTurn(ctx context.Context, tx pgx.Tx, event string) error {
	_, err := tx.Exec(ctx, `INSERT INTO gateway_turns(source_id,thread_id,event_id,peer_id,status,deadline_at)
 SELECT e.source_id,e.thread_id,e.id,m.peer_id,'queued',now()+interval '10 minutes'
 FROM events e JOIN channel_messages m ON m.event_id=e.id WHERE e.id=$1 ON CONFLICT(event_id) DO NOTHING`, event)
	return err
}

// Acquire the source row first. A separate statement then sees the latest committed
// active count even when several processes compete for the last slot.
func (s *Store) ClaimGatewayTurn(ctx context.Context, source string) (*GatewayTurn, error) {
	var t GatewayTurn
	m := &t.Message
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var limit int
		if err := tx.QueryRow(ctx, `SELECT max_concurrent_turns FROM gateway_platform_settings WHERE source_id=$1 AND dm_enabled FOR UPDATE SKIP LOCKED`, source).Scan(&limit); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `WITH candidate AS (
 SELECT q.id FROM gateway_turns q JOIN events e ON e.id=q.event_id
 JOIN channel_messages m ON m.event_id=e.id
 WHERE q.source_id=$1 AND q.status='queued' AND q.deadline_at>now() AND NOT m.revoked
 AND (SELECT count(*) FROM gateway_turns a WHERE a.source_id=$1 AND a.status IN ('routing','waiting_video','running'))<$2
 AND NOT EXISTS(SELECT FROM gateway_turns a WHERE a.thread_id=q.thread_id AND a.status IN ('routing','waiting_video','running'))
 ORDER BY q.created_at,e.seq LIMIT 1 FOR UPDATE OF q SKIP LOCKED)
 UPDATE gateway_turns q SET status='routing',attempt=attempt+1,fence=fence+1,
 lease_owner='gateway',lease_until=now()+interval '120 seconds',updated_at=now()
 FROM candidate c,events e,channel_messages m,gateway_platforms p
 WHERE q.id=c.id AND e.id=q.event_id AND m.event_id=e.id AND p.source_id=q.source_id AND p.enabled
 RETURNING q.id::text,q.event_id::text,q.thread_id::text,q.fence,q.deadline_at,q.status,p.platform,p.account_id,
 m.source_id::text,m.peer_id,e.dedup_key,m.platform_message_id,m.seq,m.sender_name,m.msg_type,m.text_body,m.attachments,m.platform_at`, source, limit).Scan(&t.ID, &t.EventID, &t.ThreadID, &t.Fence, &t.Deadline, &t.Status, &t.Platform, &t.AccountID, &m.SourceID, &m.PeerID, &m.WireEventID, &m.PlatformMessageID, &m.Seq, &m.SenderName, &m.MsgType, &m.Text, &m.Attachments, &m.PlatformAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Store) TransitionGatewayTurn(ctx context.Context, t GatewayTurn, status, code string) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE gateway_turns SET status=CASE WHEN $4='failed' AND attempt<max_attempts THEN 'queued' ELSE $4 END,
 route_kind=$5,video_context=$6,search_context=$7,error_code=$8,updated_at=now(),
 lease_until=CASE WHEN $4 IN ('running','waiting_video') THEN lease_until END,
 lease_owner=CASE WHEN $4 IN ('running','waiting_video') THEN lease_owner END
 WHERE id=$1 AND fence=$2 AND status=$3 AND lease_until>now() AND deadline_at>now()`, t.ID, t.Fence, t.Status, status, t.RouteKind, t.VideoContext, t.SearchContext, code)
	if err == nil && tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return err
}

func (s *Store) SweepGatewayTurns(ctx context.Context) ([]string, error) {
	_, err := s.Pool.Exec(ctx, `UPDATE gateway_turns t SET status=CASE WHEN m.revoked THEN 'cancelled' WHEN deadline_at<=now() THEN 'expired'
 WHEN attempt>=max_attempts THEN 'failed' ELSE 'queued' END,lease_owner=NULL,lease_until=NULL,updated_at=now()
 FROM channel_messages m WHERE m.event_id=t.event_id AND t.status IN ('queued','routing','waiting_video','running')
 AND (m.revoked OR deadline_at<=now() OR lease_until<=now())`)
	if err != nil {
		return nil, err
	}
	rows, err := s.Pool.Query(ctx, `SELECT source_id::text FROM gateway_turns WHERE status='queued' GROUP BY source_id ORDER BY min(created_at)`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

type PlatformBinding struct {
	ID, GatewaySourceID, Platform, ExternalUserID, ExternalDisplayName, QQSourceID, QQActorID, VideoForwardTarget string
	Score                                                                                                         int
}

const eligibleBinding = ` FROM platform_identity_bindings b JOIN qq_relations r ON r.source_id=b.qq_source_id AND r.actor_id=b.qq_actor_id
 WHERE b.gateway_source_id=$1 AND b.external_user_id=$2 AND b.status='approved' AND r.score>=60`

func (s *Store) ApprovedGatewayBinding(ctx context.Context, source, peer string) (*PlatformBinding, error) {
	var b PlatformBinding
	err := s.Pool.QueryRow(ctx, `SELECT b.id::text,b.gateway_source_id::text,b.platform,b.external_user_id,b.external_display_name,b.qq_source_id::text,b.qq_actor_id,b.video_forward_target,r.score`+eligibleBinding, source, peer).Scan(&b.ID, &b.GatewaySourceID, &b.Platform, &b.ExternalUserID, &b.ExternalDisplayName, &b.QQSourceID, &b.QQActorID, &b.VideoForwardTarget, &b.Score)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (s *Store) RequestGatewayBinding(ctx context.Context, b PlatformBinding) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `INSERT INTO platform_identity_bindings(gateway_source_id,platform,external_user_id,external_display_name,qq_source_id,qq_actor_id,status,requested_by)
 VALUES($1,$2,$3,$4,$5,$6,'pending','external_dm') ON CONFLICT DO NOTHING`, b.GatewaySourceID, b.Platform, b.ExternalUserID, b.ExternalDisplayName, b.QQSourceID, b.QQActorID)
	return tag.RowsAffected() > 0, err
}

func (s *Store) EnqueueGatewayExtraction(ctx context.Context, b PlatformBinding, event string) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO jobs(kind,owner_kind,owner_id,status,max_attempts,dedup_key)
 SELECT 'a5_extract','event',$3::uuid,'queued',2,'memory-extract:'||$3::uuid::text||':'||b.id::text`+eligibleBinding+`
 AND b.id=$4 AND EXISTS(SELECT FROM channel_messages WHERE event_id=$3 AND source_id=$1 AND peer_id=$2 AND NOT revoked)
 ON CONFLICT(dedup_key) DO NOTHING`, b.GatewaySourceID, b.ExternalUserID, event, b.ID)
	return err
}
