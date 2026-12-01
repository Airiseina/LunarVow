package store

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

func (l Library) StickerInterests(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rows, err := l.Pool.Query(ctx, `SELECT i.label FROM qq_interests i JOIN sources s ON s.id=i.source_id WHERE s.account_id=$1 AND s.kind='qq_onebot11' AND i.active ORDER BY i.revision DESC,i.label LIMIT 24`, l.Account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s *QQStore) MarkStickerAttached(ctx context.Context, d *QQDelivery, attached bool) error {
	_, err := s.Pool.Exec(ctx, `UPDATE actions a SET qq_media_attached=$4 FROM outbox o WHERE a.id=$1 AND a.source_id=$2 AND o.action_id=a.id AND o.status='sending' AND o.fence=$3`, d.ActionID, s.SourceID, d.Fence, attached)
	return err
}

type stickerRemoval struct {
	ID           int64
	Backend, Key string
}

// Caller holds sticker_global_config's row lock, serializing admissions and capacity edits.
func evictStickers(ctx context.Context, tx pgx.Tx, capacity int) ([]stickerRemoval, error) {
	rows, err := tx.Query(ctx, `WITH victims AS (
 SELECT id,storage_backend,CASE WHEN storage_backend='pg' THEN coalesce(blob_sha,'') ELSE storage_key END AS object_key
 FROM qq_media_items WHERE state='ready' AND NOT is_manual
 ORDER BY use_count ASC,last_used_at ASC NULLS FIRST,taste_score ASC,id ASC
 LIMIT (SELECT greatest(count(*)-$1,0) FROM qq_media_items WHERE state='ready' AND NOT is_manual)
 FOR UPDATE
 ) UPDATE qq_media_items m SET state='revoked',blob_sha=NULL,platform_ref=NULL,revision=revision+1,
 vision_state=CASE WHEN vision_state='running' THEN '' ELSE vision_state END,vision_until=NULL
 FROM victims v WHERE m.id=v.id AND NOT m.is_manual
 RETURNING m.id,v.storage_backend,v.object_key`, capacity)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return pgx.CollectRows(rows, pgx.RowToStructByPos[stickerRemoval])
}

func (l Library) cleanupEvictedStickers(ctx context.Context, items []stickerRemoval) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	for i, item := range items {
		if cleanup.Err() != nil {
			slog.WarnContext(ctx, "表情对象清理延后", "remaining", len(items)-i)
			break
		}
		_ = l.cleanupStickerBlobWithContext(cleanup, item.Backend, item.Key)
	}
}
