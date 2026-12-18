package store

import (
	"context"
	"net/http"

	"lunarvow/internal/model"
	"lunarvow/internal/worker/profile"
	"lunarvow/internal/worker/sticker"
)

type CommentImageClassifier func(context.Context, string, bool, bool) (model.CommentImageDecision, error)

const knownCommentImage = `(EXISTS(SELECT FROM qq_media_items WHERE source_id=$1 AND thread_id IS NULL AND content_sha=$2)
 OR EXISTS(SELECT FROM bot_profile_assets WHERE source_id=$1 AND content_sha=$2)
 OR EXISTS(SELECT FROM bot_profile_asset_rejected WHERE source_id=$1 AND content_sha=$2 AND rejected_at>now()-interval '30 days'))`

const commentStickerAllowed = `auto_collect AND ` + dailyAutoStickerCount + ` < daily_auto_limit`

// Public discoveries share a 16/day review budget, including rejected and evicted candidates.
const commentAvatarAllowed = `((SELECT count(*) FROM bot_profile_assets WHERE source_id=$1 AND origin='surf'
 AND created_at>=date_trunc('day',now() AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai')
 + (SELECT count(*) FROM bot_profile_asset_rejected WHERE source_id=$1 AND reason IN ('taste_low','pool_eviction','cleanup')
 AND rejected_at>=date_trunc('day',now() AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai')) < 16`

// EvaluateCommentImage receives validated public media from the background collector.
// Use the original SHA even if we shrink an oversized static avatar for storage.
func (s *QQStore) EvaluateCommentImage(ctx context.Context, raw []byte, sourceLabel string, classify CommentImageClassifier) error {
	if classify == nil || len(raw) == 0 || len(raw) > MaxStickerBytes {
		return nil
	}
	sha := stickerSHA(raw)
	var known, stickers, avatars bool
	err := s.Pool.QueryRow(ctx, `SELECT `+knownCommentImage+`,`+commentStickerAllowed+`,
 (SELECT avatar_enabled FROM profile_config) AND `+commentAvatarAllowed+` FROM sticker_global_config`, s.SourceID, sha).Scan(&known, &stickers, &avatars)
	if err != nil || known || !stickers && !avatars {
		return err
	}
	var candidate []byte
	if avatars {
		candidate, err = prepareAvatarCandidate(ctx, raw)
		avatars = err == nil && len(candidate) > 0
	}
	if !avatars && !stickers {
		return ctx.Err()
	}
	if http.DetectContentType(raw) == "image/gif" && !gifWithinBudget(raw) {
		return ErrSticker
	}
	preview, err := PrepareChatVisionImageSized(ctx, raw, 1024, 1<<20)
	if err != nil {
		return err
	}
	d, err := classify(ctx, preview, stickers, avatars)
	if err != nil {
		return err
	}
	switch {
	case stickers && d.Decision == "sticker" && validStickerTag(d.StickerTag):
		_, err = s.savePublicSticker(ctx, raw, "comment:"+sha, sticker.Vision{Tags: []string{d.StickerTag}, Description: d.StickerDescription, IsMeme: true}, 0, true)
	case avatars && d.Decision == "avatar":
		err = s.savePublicAvatar(ctx, candidate, sha, sourceLabel, profile.Review{Score: d.AvatarScore, Description: d.AvatarDescription}, profile.Config{}, true)
	}
	return err
}
