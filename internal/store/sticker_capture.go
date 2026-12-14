package store

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"go.opentelemetry.io/otel/attribute"
	"lunarvow/internal/qq"
	"lunarvow/internal/telemetry"
	"lunarvow/internal/worker/sticker"
)

const captureAllowed = `m.platform_ref->>'type'='image'
 AND (m.is_manual OR ((SELECT auto_collect FROM sticker_global_config) AND NOT EXISTS(
 SELECT FROM qq_media_rejected r WHERE r.source_id=m.source_id AND r.asset_key=m.asset_key AND r.rejected_at>now()-interval '30 days'))
 OR (` + chatAvatarCaptureAllowed + `))
 AND EXISTS(SELECT FROM qq_media_origins o WHERE o.media_id=m.id AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=o.event_id))`

type stickerTagger func(context.Context, string, func(context.Context) bool) (string, error)

const chatAvatarCaptureAllowed = `(SELECT avatar_enabled FROM profile_config) AND EXISTS(SELECT FROM qq_media_origins o JOIN events e ON e.id=o.event_id JOIN threads t ON t.id=e.thread_id JOIN qq_messages q ON q.event_id=e.id WHERE o.media_id=m.id AND NOT q.anonymous AND (t.kind='dm' OR t.kind='group' AND EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=t.id AND g.score>=60 AND (g.muted_until IS NULL OR g.muted_until<=now()))))`

func (s *QQStore) EvaluateAndCaptureSticker(ctx context.Context, download func(context.Context, qq.Segment) ([]byte, error), tagger stickerTagger, reviewers ...AvatarReviewer) (captured bool, captureErr error) {
	var reviewAvatar AvatarReviewer
	if len(reviewers) > 0 {
		reviewAvatar = reviewers[0]
	}
	timeout := 150 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 {
			timeout = remaining
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	leaseSecs := max(210.0, timeout.Seconds()+60)
	var id, revision int64
	var attempt int
	var manual bool
	var data []byte
	err := s.Pool.QueryRow(ctx, `WITH next AS (
 SELECT m.id FROM qq_media_items m WHERE m.source_id=$1 AND m.capture_after<=now() AND m.capture_attempts<3 AND `+captureAllowed+`
 AND (m.is_manual OR ($2 AND (SELECT auto_collect FROM sticker_global_config) AND `+dailyAutoStickerCount+`<(SELECT daily_auto_limit FROM sticker_global_config) AND NOT EXISTS(SELECT FROM qq_media_rejected r WHERE r.source_id=m.source_id AND r.asset_key=m.asset_key AND r.rejected_at>now()-interval '30 days')) OR ($4 AND `+chatAvatarCaptureAllowed+` AND `+dailyChatAvatarCount+`<16)) ORDER BY m.capture_after,m.id LIMIT 1 FOR UPDATE OF m SKIP LOCKED)
 UPDATE qq_media_items m SET capture_attempts=m.capture_attempts+1,capture_after=now()+make_interval(secs=>$3) FROM next WHERE next.id=m.id
 RETURNING m.id,m.revision,m.capture_attempts,m.platform_ref,m.is_manual`, s.SourceID, tagger != nil, leaseSecs, reviewAvatar != nil).Scan(&id, &revision, &attempt, &data, &manual)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var ref qq.Segment
	ctx, span := telemetry.Root(ctx, "scheduler.sticker_capture", "sticker", attribute.Int64("media_id", id))
	defer func() { telemetry.End(span, captureErr, "sticker_capture_failed") }()
	if err = json.Unmarshal(data, &ref); err != nil {
		return false, err
	}
	raw, err := download(ctx, ref)
	if err != nil {
		return false, err
	}
	var sourceLabel string
	if !manual {
		var auto bool
		if err = s.Pool.QueryRow(ctx, `SELECT auto_collect AND `+dailyAutoStickerCount+`<daily_auto_limit AND $2 AND NOT EXISTS(SELECT FROM qq_media_rejected r JOIN qq_media_items m ON m.source_id=r.source_id AND m.asset_key=r.asset_key WHERE m.id=$3 AND r.rejected_at>now()-interval '30 days') FROM sticker_global_config`, s.SourceID, tagger != nil, id).Scan(&auto); err != nil {
			return false, err
		}
		if err = s.Pool.QueryRow(ctx, `SELECT coalesce((SELECT CASE WHEN t.kind='group' THEN 'qq:group:'||t.group_id ELSE 'qq:dm:'||e.actor_id END FROM qq_media_origins o JOIN events e ON e.id=o.event_id JOIN threads t ON t.id=e.thread_id JOIN qq_messages q ON q.event_id=e.id WHERE o.media_id=$1 AND NOT q.anonymous AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id) AND (t.kind='dm' OR t.kind='group' AND EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=t.id AND g.score>=60 AND (g.muted_until IS NULL OR g.muted_until<=now()))) ORDER BY e.received_at LIMIT 1),'')`, id).Scan(&sourceLabel); err != nil {
			return false, err
		}
		if !auto {
			deleted, e := s.Pool.Exec(ctx, `DELETE FROM qq_media_items WHERE id=$1 AND revision=$2 AND capture_attempts=$3`, id, revision, attempt)
			if e != nil {
				return false, e
			}
			if deleted.RowsAffected() > 0 && sourceLabel != "" {
				_, e = s.EvaluateChatAvatar(ctx, raw, sourceLabel, reviewAvatar)
			}
			return deleted.RowsAffected() > 0, e
		}
	}
	clean, err := stickerPixelsContext(ctx, raw)
	if err != nil {
		return false, err
	}
	sha := stickerSHA(clean)
	duplicate, err := stickerContentExists(ctx, s.Pool, s.SourceID, sha)
	if err != nil {
		return false, err
	}
	if !manual && duplicate {
		_, err = s.Pool.Exec(ctx, `DELETE FROM qq_media_items WHERE id=$1 AND revision=$2 AND capture_attempts=$3`, id, revision, attempt)
		slog.InfoContext(ctx, "表情内容已在公共池，跳过鉴图与存储", "id", id, "content_sha", sha)
		return err == nil, err
	}
	var vision sticker.Vision
	if !manual {
		active := func(call context.Context) bool {
			var ok bool
			err := s.Pool.QueryRow(call, `SELECT EXISTS(SELECT FROM qq_media_items m WHERE m.id=$1 AND m.source_id=$2 AND m.revision=$3 AND m.capture_attempts=$4 AND `+captureAllowed+`)`, id, s.SourceID, revision, attempt).Scan(&ok)
			return err == nil && ok
		}
		image, err := stickerVisionData(ctx, clean)
		if err != nil {
			return false, err
		}
		label, err := tagger(ctx, image, active)
		if err != nil {
			return false, err
		}
		vision, err = sticker.ParseVision(label)
		if err != nil {
			return false, err
		}
	}
	// Recheck the live candidate and current threshold before any object PUT.
	live, rejected, err := s.screenStickerCandidate(ctx, id, revision, attempt, vision)
	if err != nil || !live || rejected {
		if err == nil && live && rejected && !vision.IsMeme && reviewAvatar != nil && sourceLabel != "" {
			_, err = s.EvaluateChatAvatar(ctx, raw, sourceLabel, reviewAvatar)
		}
		return rejected, err
	}
	blob, err := putSticker(ctx, (Library{Pool: s.Pool, Blobs: s.Blobs}).blobStore(), clean)
	if err != nil {
		return false, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = (Library{Pool: s.Pool, Blobs: s.Blobs}).cleanupStickerBlob(ctx, blob.backend, blob.key)
		}
	}()
	defer func() { blob.release() }()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var minimum, capacity, dailyLimit int
	var collect bool
	if err = tx.QueryRow(ctx, `SELECT min_taste_score,max_items,auto_collect,daily_auto_limit FROM sticker_global_config FOR UPDATE`).Scan(&minimum, &capacity, &collect, &dailyLimit); err != nil {
		return false, err
	}
	var tags []string
	var description string
	err = tx.QueryRow(ctx, `SELECT m.is_manual,m.tags,m.description FROM qq_media_items m WHERE m.id=$1 AND m.source_id=$2 AND m.revision=$3 AND m.capture_attempts=$4 AND `+captureAllowed+` FOR UPDATE OF m`, id, s.SourceID, revision, attempt).Scan(&manual, &tags, &description)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	duplicate, err = stickerContentExists(ctx, tx, s.SourceID, blob.sha)
	if err != nil {
		return false, err
	}
	var dailyCount int
	if !manual {
		if err = tx.QueryRow(ctx, `SELECT `+dailyAutoStickerCount, s.SourceID).Scan(&dailyCount); err != nil {
			return false, err
		}
	}
	if !stickerAdmissionAllowed(manual, duplicate, dailyCount, dailyLimit) {
		if manual && duplicate {
			tags = sticker.ParseTags(strings.Join(append(tags, vision.Tags...), " "))
			tag := ""
			if len(tags) > 0 {
				tag = tags[0]
			}
			if _, err = tx.Exec(ctx, `UPDATE qq_media_items SET is_manual=true,tag=CASE WHEN $3='' THEN tag ELSE $3 END,tags=CASE WHEN cardinality($4::text[])=0 THEN tags ELSE $4 END,description=CASE WHEN $5='' THEN description ELSE $5 END,taste_score=10,revision=revision+1 WHERE id=(SELECT id FROM qq_media_items WHERE source_id=$1 AND thread_id IS NULL AND state='ready' AND content_sha=$2 ORDER BY id LIMIT 1)`, s.SourceID, blob.sha, tag, tags, description); err != nil {
				return false, err
			}
		}
		if _, err = tx.Exec(ctx, `DELETE FROM qq_media_items WHERE id=$1`, id); err != nil {
			return false, err
		}
		if err = tx.Commit(ctx); err != nil {
			return false, err
		}
		slog.InfoContext(ctx, "表情候选跳过入池", "id", id, "manual", manual, "duplicate", duplicate, "daily_count", dailyCount, "daily_auto_limit", dailyLimit)
		return true, nil
	}
	// A concurrent configuration edit may have raised the threshold during the PUT.
	if !manual && (!collect || !vision.IsMeme || vision.TasteScore < minimum) {
		return false, nil
	}
	tags = sticker.ParseTags(strings.Join(append(tags, vision.Tags...), " "))
	if description == "" {
		description = vision.Description
	}
	tag := ""
	if len(tags) > 0 {
		tag = tags[0]
	}
	state := "done"
	if manual {
		if tagger != nil {
			state = "queued"
		} else {
			state = ""
		}
	}
	score := vision.TasteScore
	if manual {
		score = 10
	}
	_, err = tx.Exec(ctx, `UPDATE qq_media_items SET blob_sha=NULLIF($2,''),storage_backend=$3,storage_key=$4,platform_ref=NULL,
	 origin_asset_key=CASE WHEN origin_asset_key='' THEN asset_key ELSE origin_asset_key END,content_sha=$11,
 asset_key=CASE WHEN thread_id IS NOT NULL THEN asset_key||':pool:'||id::text ELSE asset_key END,thread_id=NULL,
 state='ready',vision_state=$5,vision_until=NULL,tag=$6,tags=$7,description=$8,taste_score=$9,taste_reason=$10,
 revision=revision+1,last_reviewed_at=now() WHERE id=$1`, id, blob.pgSHA, blob.backend, blob.key, state, tag, tags, description, score, vision.TasteReason, blob.sha)
	if err != nil {
		return false, err
	}
	var evicted []stickerRemoval
	if !manual {
		evicted, err = evictStickers(ctx, tx, capacity)
		if err != nil {
			return false, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	committed = true
	// Release before cleanup: the capacity victim can be the just-uploaded object.
	blob.release()
	blob.release = func() {}
	(Library{Pool: s.Pool, Blobs: s.Blobs}).cleanupEvictedStickers(ctx, evicted)
	slog.InfoContext(ctx, "表情图片鉴图收录完成", "id", id, "bytes", len(clean), "is_manual", manual, "taste_score", score)
	if len(evicted) > 0 {
		slog.InfoContext(ctx, "表情库达到容量上限，已淘汰低频旧图", "count", len(evicted), "max_items", capacity)
	}
	return true, nil
}

func (s *QQStore) screenStickerCandidate(ctx context.Context, id, revision int64, attempt int, vision sticker.Vision) (bool, bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback(ctx)
	var minimum int
	if err = tx.QueryRow(ctx, `SELECT min_taste_score FROM sticker_global_config FOR UPDATE`).Scan(&minimum); err != nil {
		return false, false, err
	}
	var manual bool
	err = tx.QueryRow(ctx, `SELECT m.is_manual FROM qq_media_items m WHERE m.id=$1 AND m.source_id=$2 AND m.revision=$3 AND m.capture_attempts=$4 AND `+captureAllowed+` FOR UPDATE OF m`, id, s.SourceID, revision, attempt).Scan(&manual)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	rejected := !manual && (!vision.IsMeme || vision.TasteScore < minimum)
	if rejected {
		items, err := deleteStickers(ctx, tx, []int64{id}, true)
		if err != nil {
			return false, false, err
		}
		if err = rememberStickerRemovals(ctx, tx, items, vision.TasteReason); err != nil {
			return false, false, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return false, false, err
	}
	if rejected {
		slog.InfoContext(ctx, "表情候选内存鉴图未通过，已直接丢弃（未落盘）", "id", id, "is_meme", vision.IsMeme, "taste_score", vision.TasteScore, "min_taste_score", minimum, "reason", vision.TasteReason)
	}
	return true, rejected, nil
}
