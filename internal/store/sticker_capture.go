package store

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
)

// Explicit bookmarks remain collectable independently of the global automatic switch.
const captureAllowed = `m.state<>'revoked' AND m.platform_ref->>'type'='image'
 AND (m.tag<>'' OR (SELECT auto_collect FROM sticker_global_config))
 AND EXISTS(SELECT FROM qq_media_origins o WHERE o.media_id=m.id AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=o.event_id))`

func (s *QQStore) CaptureSticker(ctx context.Context, download func(context.Context, qq.Segment) ([]byte, error)) (bool, error) {
	var id, revision int64
	var attempt int
	var data []byte
	err := s.Pool.QueryRow(ctx, `WITH next AS (
		SELECT m.id FROM qq_media_items m WHERE m.source_id=$1 AND m.capture_after<=now() AND m.capture_attempts<3 AND `+captureAllowed+`
		ORDER BY m.capture_after,m.id LIMIT 1 FOR UPDATE OF m SKIP LOCKED)
		UPDATE qq_media_items m SET capture_attempts=m.capture_attempts+1,capture_after=now()+interval '1 minute' FROM next WHERE next.id=m.id
		RETURNING m.id,m.revision,m.capture_attempts,m.platform_ref`, s.SourceID).Scan(&id, &revision, &attempt, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var ref qq.Segment
	if err = json.Unmarshal(data, &ref); err != nil {
		return false, err
	}
	raw, err := download(ctx, ref)
	if err != nil {
		return false, err
	}
	clean, err := stickerPixels(raw)
	if err != nil {
		return false, err
	}
	blob, err := putSticker(ctx, (Library{Pool: s.Pool, Blobs: s.Blobs}).blobStore(), clean)
	if err != nil {
		return false, err
	}
	defer (Library{Pool: s.Pool, Account: s.Account, Blobs: s.Blobs}).cleanupStickerBlob(ctx, blob.backend, blob.key)
	defer blob.release()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	// The upload has completed; only metadata is changed in this transaction.
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(64021)`); err != nil {
		return false, err
	}
	var live bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_media_items m WHERE id=$1 AND source_id=$2 AND revision=$3 AND capture_attempts=$4 AND `+captureAllowed+` FOR UPDATE OF m)`, id, s.SourceID, revision, attempt).Scan(&live); err != nil || !live {
		return false, err
	}
	if _, err = tx.Exec(ctx, `UPDATE qq_media_items SET blob_sha=NULLIF($2,''),storage_backend=$3,storage_key=$4,platform_ref=NULL,revision=revision+1,vision_state='queued',state='pending' WHERE id=$1`, id, blob.pgSHA, blob.backend, blob.key); err != nil {
		return false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	slog.InfoContext(ctx, "表情图片采集完成", "id", id, "bytes", len(clean))
	return true, nil
}
