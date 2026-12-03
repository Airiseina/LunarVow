package store

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"lunarvow/internal/worker/sticker"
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
	_, err := s.Pool.Exec(ctx, `UPDATE actions a SET qq_media_attached=$4 FROM outbox o WHERE a.id=$1 AND a.source_id=$2 AND o.action_id=a.id AND o.status IN ('sending','unknown','not_sent') AND o.fence=$3`, d.ActionID, s.SourceID, d.Fence, attached)
	return err
}

type stickerRemoval struct {
	ID                             int64
	Source, AssetKey, Backend, Key string
	Manual                         bool
}

const removedStickerColumns = `m.id,m.source_id::text,m.asset_key,m.storage_backend,CASE WHEN m.storage_backend='pg' THEN coalesce(m.blob_sha,'') ELSE m.storage_key END,m.is_manual`

func deleteStickers(ctx context.Context, tx pgx.Tx, ids []int64, automaticOnly bool) ([]stickerRemoval, error) {
	rows, err := tx.Query(ctx, `DELETE FROM qq_media_items m WHERE m.id=ANY($1::bigint[]) AND (NOT $2 OR NOT m.is_manual) RETURNING `+removedStickerColumns, ids, automaticOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return pgx.CollectRows(rows, pgx.RowToStructByPos[stickerRemoval])
}
func rememberStickerRemovals(ctx context.Context, tx pgx.Tx, items []stickerRemoval, reason string) error {
	for _, item := range items {
		if item.Key != "" {
			if _, err := tx.Exec(ctx, `INSERT INTO qq_media_blob_cleanup(backend,object_key) VALUES($1,$2) ON CONFLICT DO NOTHING`, item.Backend, item.Key); err != nil {
				return err
			}
		}
		if strings.HasPrefix(item.AssetKey, "sha:") {
			continue
		}
		key := strings.TrimSuffix(item.AssetKey, fmt.Sprintf(":pool:%d", item.ID))
		if _, err := tx.Exec(ctx, `INSERT INTO qq_media_rejected(source_id,asset_key,reason) VALUES($1,$2,$3) ON CONFLICT(source_id,asset_key) DO UPDATE SET rejected_at=now(),reason=excluded.reason`, item.Source, key, sticker.Bound(reason, 120)); err != nil {
			return err
		}
	}
	return nil
}

// Caller holds sticker_global_config's row lock, serializing admissions and capacity edits.
func evictStickers(ctx context.Context, tx pgx.Tx, capacity int) ([]stickerRemoval, error) {
	rows, err := tx.Query(ctx, `WITH victims AS (
 SELECT id FROM qq_media_items WHERE state='ready' AND NOT is_manual
 ORDER BY use_count ASC,last_used_at ASC NULLS FIRST,taste_score ASC,id ASC
 LIMIT (SELECT greatest(count(*)-$1,0) FROM qq_media_items WHERE state='ready' AND NOT is_manual) FOR UPDATE
 ) DELETE FROM qq_media_items m USING victims v WHERE m.id=v.id AND NOT m.is_manual RETURNING `+removedStickerColumns, capacity)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[stickerRemoval])
	if err != nil {
		return nil, err
	}
	return items, rememberStickerRemovals(ctx, tx, items, "容量淘汰")
}

// Durable keys let maintenance retry Filer outages and clean historical soft-delete objects.
func (l Library) CleanupStickerGarbage(ctx context.Context) error {
	rows, err := l.Pool.Query(ctx, `SELECT backend,object_key FROM qq_media_blob_cleanup ORDER BY backend,object_key LIMIT 20`)
	if err != nil {
		return err
	}
	refs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (stickerRemoval, error) {
		var r stickerRemoval
		err := row.Scan(&r.Backend, &r.Key)
		return r, err
	})
	if err != nil {
		return err
	}
	for _, r := range refs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_ = l.cleanupStickerBlobWithContext(ctx, r.Backend, r.Key)
	}
	return nil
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
