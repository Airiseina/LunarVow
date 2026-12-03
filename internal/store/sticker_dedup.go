package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"lunarvow/internal/qq"
	"lunarvow/internal/worker/sticker"
)

const dailyAutoStickerCount = `(SELECT count(*) FROM qq_media_items WHERE source_id=$1 AND NOT is_manual AND state='ready' AND thread_id IS NULL AND last_reviewed_at >= (date_trunc('day',now() AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai'))`

func stickerSHA(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }

func stickerAdmissionAllowed(manual, duplicate bool, count, limit int) bool {
	return !duplicate && (manual || count < limit)
}

func stickerContentExists(ctx context.Context, q taskQuery, source, sha string) (bool, error) {
	var exists bool
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_media_items WHERE source_id=$1 AND thread_id IS NULL AND state='ready' AND content_sha=$2 AND content_sha<>'')`, source, sha).Scan(&exists)
	return exists, err
}

func stickerOriginKnown(ctx context.Context, q taskQuery, source, key string) (bool, error) {
	var known bool
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_media_rejected WHERE source_id=$1 AND asset_key=$2 AND rejected_at>now()-interval '30 days') OR EXISTS(SELECT FROM qq_media_items WHERE source_id=$1 AND thread_id IS NULL AND state='ready' AND origin_asset_key=$2 AND origin_asset_key<>'')`, source, key).Scan(&known)
	return known, err
}

type stickerCandidate struct {
	key string
	ref qq.Segment
}

func stickerCandidates(segments []qq.Segment, limit int) []stickerCandidate {
	var result []stickerCandidate
	seen := map[string]bool{}
	for _, segment := range segments {
		key, ref := sticker.Reference(segment)
		if key == "" || seen[key] {
			continue
		}
		if len(result) >= limit {
			break
		}
		seen[key] = true
		result = append(result, stickerCandidate{key, ref})
	}
	return result
}
