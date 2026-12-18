package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
)

// VideoBinding resolves the reverse direction for QQ turns and admin tests.
func (s *Store) VideoBinding(ctx context.Context, source, qqSource, actor string) (*PlatformBinding, error) {
	var b PlatformBinding
	err := s.Pool.QueryRow(ctx, `SELECT b.id::text,b.gateway_source_id::text,b.external_user_id,b.video_forward_target,r.score
 FROM platform_identity_bindings b JOIN qq_relations r ON r.source_id=b.qq_source_id AND r.actor_id=b.qq_actor_id
 WHERE b.qq_source_id=$1 AND b.qq_actor_id=$2 AND b.status='approved' AND r.score>=60
 AND b.platform='bilibili' AND ($3='' OR b.gateway_source_id::text=$3)
 ORDER BY b.created_at DESC LIMIT 1`, qqSource, actor, source).Scan(&b.ID, &b.GatewaySourceID, &b.ExternalUserID, &b.VideoForwardTarget, &b.Score)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	b.QQActorID, b.QQSourceID = actor, qqSource
	return &b, err
}

func (s *Store) VideoAnchor(ctx context.Context, b PlatformBinding) (ChannelInboxEvent, string, string, error) {
	var e ChannelInboxEvent
	var event, thread string
	err := s.Pool.QueryRow(ctx, `SELECT m.event_id::text,e.thread_id::text,m.platform_message_id,m.seq,m.platform_at
 FROM channel_messages m JOIN events e ON e.id=m.event_id WHERE m.source_id=$1 AND m.peer_id=$2 AND NOT m.revoked AND m.platform_at IS NOT NULL AND EXISTS (SELECT 1 FROM platform_identity_bindings b JOIN qq_relations r ON r.source_id=b.qq_source_id AND r.actor_id=b.qq_actor_id WHERE b.id=$3 AND b.status='approved' AND r.score>=60 AND b.gateway_source_id=m.source_id AND b.external_user_id=m.peer_id)
 ORDER BY m.created_at DESC LIMIT 1`, b.GatewaySourceID, b.ExternalUserID, b.ID).Scan(&event, &thread, &e.PlatformMessageID, &e.Seq, &e.PlatformAt)
	return e, event, thread, err
}

func (s *Store) RecentPublicVideo(ctx context.Context) (string, string, error) {
	var title, url string
	err := s.Pool.QueryRow(ctx, `SELECT f.title,f.url FROM bot_life_feeds f JOIN user_memories m ON m.id=f.promoted_memory_id
 WHERE f.kind='video' AND f.video_bvid<>'' AND m.active AND m.external_allowed AND m.subject='bot_self' AND m.visibility='BOT_PUBLIC' AND m.visibility_level='chat_shareable'
 ORDER BY f.id DESC LIMIT 1`).Scan(&title, &url)
	return title, url, err
}

func (s *Store) RecentQQVideo(ctx context.Context, source string, t *Turn) ([]qq.VideoCard, error) {
	rows, err := s.Pool.Query(ctx, `SELECT m.text_body,m.segments FROM qq_messages m JOIN events e ON e.id=m.event_id
 WHERE e.thread_id=$1 AND e.source_id=$2 AND e.actor_id=$3 AND e.seq<=$4
 ORDER BY e.seq DESC LIMIT 12`, t.Thread, source, t.Message.Actor, t.Watermark)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var m qq.Message
		var raw json.RawMessage
		if err := rows.Scan(&m.Text, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &m.Segments); err != nil {
			return nil, err
		}
		if refs := qq.ExtractBilibiliVideoRefs(m); len(refs) > 0 {
			return refs, nil
		}
	}
	return nil, rows.Err()
}

// EnqueueBoundVideo creates a native QQ delivery without inventing an inbound
// chat message or a turn. Retried gateway events share a delivery key.
func (s *QQStore) EnqueueBoundVideo(ctx context.Context, b PlatformBinding, video qq.VideoShare, key string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var thread, event string
	logical := "qq:" + s.Account + ":dm:" + b.QQActorID
	err = tx.QueryRow(ctx, `INSERT INTO threads(logical_key,kind,owner_id)
 SELECT $1,'dm',$2 FROM platform_identity_bindings b JOIN qq_relations r ON r.source_id=b.qq_source_id AND r.actor_id=b.qq_actor_id
 WHERE b.id=$3 AND b.qq_source_id=$4 AND b.qq_actor_id=$2 AND b.status='approved' AND r.score>=60
 ON CONFLICT(logical_key) DO UPDATE SET logical_key=excluded.logical_key RETURNING id::text`, logical, b.QQActorID, b.ID, s.SourceID).Scan(&thread)
	if err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `WITH pos AS (UPDATE threads SET next_seq=next_seq+1 WHERE id=$2 RETURNING next_seq-1 seq)
 INSERT INTO events(source_id,thread_id,seq,actor_id,dedup_key,kind,occurred_at)
 SELECT $1,$2,seq,$3,$4,'qq_video_forward',now() FROM pos ON CONFLICT(source_id,dedup_key) DO NOTHING RETURNING id::text`, s.SourceID, thread, b.QQActorID, "video:"+b.ID+":"+key).Scan(&event)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = s.enqueue(ctx, tx, qq.Message{Kind: "dm", Actor: b.QQActorID, ThreadKey: logical}, event, thread, "", video.Text(), nil, taskReply{Video: &video}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) SeenVideos(ctx context.Context, source string, ids, urls []string) (map[string]bool, error) {
	rows, err := s.Pool.Query(ctx, `SELECT video_bvid,canonical_url FROM bot_life_feeds WHERE source_id=$1 AND (video_bvid=ANY($2) OR canonical_url=ANY($3))`, source, ids, urls)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var id, url string
		if err := rows.Scan(&id, &url); err != nil {
			return nil, err
		}
		seen[id], seen[url] = true, true
	}
	return seen, rows.Err()
}

func (s *Store) CanShareQQVideo(ctx context.Context, source, actor string) bool {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_relations WHERE source_id=$1 AND actor_id=$2 AND score>=60)`, source, actor).Scan(&ok)
	return err == nil && ok
}
