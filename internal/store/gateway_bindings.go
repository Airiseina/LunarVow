package store

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

type BindingInput struct {
	Source string `json:"gateway_source_id"`
	Peer   string `json:"external_user_id"`
	Name   string `json:"external_display_name"`
	Actor  string `json:"qq_actor_id"`
	Target string `json:"video_forward_target"`
}

const qqNickname = `coalesce((SELECT q.sender_name FROM events e JOIN qq_messages q ON q.event_id=e.id
 WHERE e.source_id=r.source_id AND e.actor_id=r.actor_id AND q.sender_is_friend AND NOT q.anonymous AND q.sender_name<>'' ORDER BY e.received_at DESC LIMIT 1),'') AS qq_display_name`

func (c Console) GatewayBindings(ctx context.Context, status, platform, actor string) (map[string]any, error) {
	q, err := c.Ledger(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := consoleRows(ctx, c.Pool, `SELECT b.id::text,b.gateway_source_id::text,b.platform,b.external_user_id,b.external_display_name,
 b.qq_source_id::text,b.qq_actor_id,b.video_forward_target,b.status,b.requested_by,b.request_note,b.reviewed_by,b.reviewed_at,b.created_at,
 coalesce(r.score,0) score,`+qqNickname+` FROM platform_identity_bindings b LEFT JOIN qq_relations r ON r.source_id=b.qq_source_id AND r.actor_id=b.qq_actor_id
 WHERE b.qq_source_id=$1 AND ($2='' OR b.status=$2) AND ($3='' OR b.platform=$3) AND ($4='' OR b.qq_actor_id=$4) ORDER BY b.created_at DESC`, q.SourceID, status, platform, actor)
	if err != nil {
		return nil, err
	}
	friends, err := consoleRows(ctx, c.Pool, `SELECT r.actor_id,r.score,`+qqNickname+` FROM qq_relations r WHERE r.source_id=$1 AND score>=60 ORDER BY score DESC,actor_id`, q.SourceID)
	if err != nil {
		return nil, err
	}
	peers, err := consoleRows(ctx, c.Pool, `SELECT g.source_id::text,p.peer_id,p.sender_name FROM gateway_platforms g CROSS JOIN LATERAL (
 SELECT * FROM (SELECT DISTINCT ON(peer_id) peer_id,sender_name,created_at FROM channel_messages WHERE source_id=g.source_id AND NOT revoked ORDER BY peer_id,created_at DESC) recent ORDER BY created_at DESC LIMIT 50) p`)
	return map[string]any{"bindings": rows, "friends": friends, "peers": peers}, err
}

func (c Console) ChangeGatewayBinding(ctx context.Context, id, op, reviewer string, in BindingInput) error {
	if op == "create" && in.Target == "" {
		in.Target = "inherit"
	}
	if op == "settings" || op == "create" {
		switch in.Target {
		case "inherit", "auto", "client", "qq":
		default:
			return InputError("视频转发渠道无效")
		}
	}
	q, err := c.Ledger(ctx)
	if err != nil {
		return err
	}
	tx, err := c.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if op == "approve" || op == "create" {
		if op == "approve" {
			err = tx.QueryRow(ctx, `SELECT qq_actor_id FROM platform_identity_bindings WHERE id::text=$1 AND qq_source_id=$2 AND status='pending' FOR UPDATE`, id, q.SourceID).Scan(&in.Actor)
			if errors.Is(err, pgx.ErrNoRows) {
				return InputError("申请不存在或已处理")
			}
			if err != nil {
				return err
			}
		}
		var score int
		err = tx.QueryRow(ctx, `SELECT score FROM qq_relations WHERE source_id=$1 AND actor_id=$2 FOR SHARE`, q.SourceID, in.Actor).Scan(&score)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && score < 60 {
			return InputError("仅可绑定好感度达到 60 分的 QQ 好友")
		}
		if err != nil {
			return err
		}
	}
	switch op {
	case "create":
		in.Peer = strings.TrimSpace(in.Peer)
		if in.Peer == "" {
			return InputError("请填写外部 UID")
		}
		tag, e := tx.Exec(ctx, `INSERT INTO platform_identity_bindings(gateway_source_id,platform,external_user_id,external_display_name,qq_source_id,qq_actor_id,status,requested_by,reviewed_by,reviewed_at,video_forward_target)
 SELECT g.source_id,g.platform,$2,coalesce(nullif($3,''),(SELECT sender_name FROM channel_messages WHERE source_id=g.source_id AND peer_id=$2 ORDER BY created_at DESC LIMIT 1),''),$4,$5,'approved','admin',$6,now(),$7
 FROM gateway_platforms g WHERE g.source_id::text=$1 ON CONFLICT DO NOTHING`, in.Source, in.Peer, in.Name, q.SourceID, in.Actor, reviewer, in.Target)
		if e != nil {
			return e
		}
		if tag.RowsAffected() == 0 {
			return InputError("平台不存在或该平台下外部账号、QQ 好友已有绑定或待审申请")
		}
	case "settings":
		tag, e := tx.Exec(ctx, `UPDATE platform_identity_bindings SET video_forward_target=$3,updated_at=now() WHERE id::text=$1 AND qq_source_id=$2 AND status IN ('approved','pending')`, id, q.SourceID, in.Target)
		if e != nil {
			return e
		}
		if tag.RowsAffected() == 0 {
			return InputError("绑定不存在或已失效")
		}
	default:
		before, after := "pending", "approved"
		switch op {
		case "approve":
		case "reject":
			after = "rejected"
		case "revoke":
			before, after = "approved", "revoked"
		default:
			return InputError("操作无效")
		}
		tag, e := tx.Exec(ctx, `UPDATE platform_identity_bindings SET status=$4,reviewed_by=$5,reviewed_at=now(),updated_at=now() WHERE id::text=$1 AND qq_source_id=$2 AND status=$3`, id, q.SourceID, before, after, reviewer)
		if e != nil {
			return e
		}
		if tag.RowsAffected() == 0 {
			return InputError("绑定不存在或已处理")
		}
	}
	return tx.Commit(ctx)
}
