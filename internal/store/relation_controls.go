package store

import (
	"context"
	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
)

func setFriendControls(ctx context.Context, tx pgx.Tx, source, id string, media, proactive *bool) error {
	if !qq.ID(id).Positive() {
		return ErrRelationInput
	}
	_, err := tx.Exec(ctx, `INSERT INTO qq_relations(source_id,actor_id,media_optout,proactive_optout) VALUES($1,$2,coalesce($3,false),coalesce($4,false)) ON CONFLICT(source_id,actor_id) DO UPDATE SET media_optout=coalesce($3,qq_relations.media_optout),proactive_optout=coalesce($4,qq_relations.proactive_optout)`, source, id, media, proactive)
	return err
}
func (r Relations) SetControls(ctx context.Context, id string, media, proactive *bool, muted *bool, actor string) error {
	if !qq.ID(id).Positive() {
		return ErrRelationInput
	}
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if muted != nil {
		_, err = tx.Exec(ctx, `UPDATE qq_group_activity g SET muted_until=CASE WHEN $2 THEN 'infinity'::timestamptz ELSE NULL END,active_until=NULL,next_check_at=now() FROM threads t WHERE t.id=g.thread_id AND t.logical_key=$1`, "qq:"+r.Account+":group:"+id, *muted)
	} else {
		var source string
		err = tx.QueryRow(ctx, `SELECT id::text FROM sources WHERE kind='qq_onebot11' AND account_id=$1 AND enabled`, r.Account).Scan(&source)
		if err == nil {
			err = setFriendControls(ctx, tx, source, id, media, proactive)
		}
	}
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason) VALUES($1,'update_controls','qq_relation',$2,'admin selection')`, actor, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func stopThread(ctx context.Context, tx pgx.Tx, thread string) error {
	for _, query := range []string{
		`UPDATE events SET chat_pending=false WHERE thread_id=$1 AND chat_pending`,
		`UPDATE turns SET status='cancelled',outcome_code='admin_cancelled',lease_owner=NULL,lease_until=NULL WHERE thread_id=$1 AND status IN ('running','queued')`,
		`UPDATE jobs j SET status='cancelled',lease_owner=NULL,lease_until=NULL FROM events e WHERE j.owner_id=e.id AND e.thread_id=$1 AND j.kind='chat_lookup_route' AND j.status IN ('queued','running')`,
		`UPDATE tickets SET state='cancelled',input_revision=input_revision+1 WHERE thread_id=$1 AND state IN ('queued','running') AND workflow='chat.lookup.v1'`,
	} {
		if _, err := tx.Exec(ctx, query, thread); err != nil {
			return err
		}
	}
	return nil
}
