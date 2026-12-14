package store

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	"net/http"
	"strings"

	"lunarvow/internal/worker/profile"
	"lunarvow/internal/worker/sticker"
	"lunarvow/internal/worker/surf"
)

const dailyChatAvatarCount = `((SELECT count(*) FROM bot_profile_assets WHERE source_id=$1 AND origin='chat' AND created_at>=date_trunc('day',now() AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai') + (SELECT count(*) FROM bot_profile_asset_rejected WHERE source_id=$1 AND reason LIKE 'chat_%' AND rejected_at>=date_trunc('day',now() AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai'))`

func animatedWebP(raw []byte) bool {
	for pos := 12; pos+8 <= len(raw); {
		if string(raw[pos:pos+4]) == "ANMF" {
			return true
		}
		n := int(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
		if n > len(raw)-pos-8 {
			return false
		}
		pos += 8 + n + (n & 1)
	}
	return false
}

// prepareAvatarCandidate keeps small original animations intact. Oversized
// animations are skipped; static reduction shares the process-wide decode slot.
func prepareAvatarCandidate(ctx context.Context, raw []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(raw) <= 2<<20 {
		if err := surf.ValidateAvatarImage(raw); err != nil {
			return nil, err
		}
		return raw, nil
	}
	if len(raw) > sticker.MaxChatImageBytes {
		return nil, errors.New("avatar image too large")
	}
	mime := http.DetectContentType(raw)
	if mime == "image/gif" || mime == "image/webp" && animatedWebP(raw) {
		return nil, nil
	}
	if mime != "image/jpeg" && mime != "image/png" && mime != "image/webp" {
		return nil, errors.New("unsupported avatar image")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if min(cfg.Width, cfg.Height) < 128 || float64(max(cfg.Width, cfg.Height))/float64(min(cfg.Width, cfg.Height)) > 2.2 {
		return nil, errors.New("unsuitable avatar dimensions")
	}
	encoded, err := compactVisionImage(ctx, raw, 1024, 2<<20)
	if err != nil {
		return nil, err
	}
	_, data, ok := strings.Cut(encoded, ";base64,")
	if !ok {
		return nil, errors.New("invalid avatar encoding")
	}
	return base64.StdEncoding.DecodeString(data)
}

func (s *QQStore) EvaluateChatAvatar(ctx context.Context, raw []byte, sourceLabel string, review AvatarReviewer) (bool, error) {
	if review == nil {
		return false, nil
	}
	cfg, err := s.ProfileConfig(ctx)
	if err != nil || !cfg.AvatarEnabled {
		return false, err
	}
	var count int
	if err = s.Pool.QueryRow(ctx, `SELECT `+dailyChatAvatarCount, s.SourceID).Scan(&count); err != nil || count >= 16 {
		return false, err
	}
	candidate, err := prepareAvatarCandidate(ctx, raw)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, nil // A normal chat image need not be suitable as an avatar.
	}
	if len(candidate) == 0 {
		return false, nil
	}
	sha := stickerSHA(candidate)
	var duplicate bool
	if err = s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM bot_profile_assets WHERE source_id=$1 AND content_sha=$2) OR EXISTS(SELECT FROM bot_profile_asset_rejected WHERE source_id=$1 AND content_sha=$2 AND rejected_at>now()-interval '30 days')`, s.SourceID, sha).Scan(&duplicate); err != nil || duplicate {
		return false, err
	}
	scored, err := review(ctx, "base64://"+base64.StdEncoding.EncodeToString(candidate))
	if err != nil {
		return false, err
	}
	return s.saveChatAvatar(ctx, candidate, sha, sourceLabel, scored, cfg)
}

func (s *QQStore) saveChatAvatar(ctx context.Context, data []byte, sha, label string, scored profile.Review, cfg profile.Config) (bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,741))`, s.SourceID); err != nil {
		return false, err
	}
	if err = tx.QueryRow(ctx, `SELECT avatar_enabled,avatar_min_score,avatar_pool_max FROM profile_config FOR SHARE`).Scan(&cfg.AvatarEnabled, &cfg.AvatarMinScore, &cfg.AvatarPoolMax); err != nil {
		return false, err
	}
	var allowed bool
	if err = tx.QueryRow(ctx, `SELECT `+dailyChatAvatarCount+`<16 AND NOT EXISTS(SELECT FROM bot_profile_assets WHERE source_id=$1 AND content_sha=$2) AND NOT EXISTS(SELECT FROM bot_profile_asset_rejected WHERE source_id=$1 AND content_sha=$2 AND rejected_at>now()-interval '30 days')`, s.SourceID, sha).Scan(&allowed); err != nil {
		return false, err
	}
	if !cfg.AvatarEnabled || !allowed {
		return false, tx.Commit(ctx)
	}
	if scored.Score < cfg.AvatarMinScore || scored.Score > 10 {
		if err = rejectAvatar(ctx, tx, s.SourceID, sha, "chat_taste_low"); err != nil {
			return false, err
		}
		return false, tx.Commit(ctx)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO bot_profile_assets(source_id,data,origin,content_sha,taste_score,description,source_url,last_reviewed_at) VALUES($1,$2,'chat',$3,$4,$5,$6,now()) ON CONFLICT DO NOTHING`, s.SourceID, data, sha, scored.Score, scored.Description, label); err != nil {
		return false, err
	}
	if err = s.evictProfileAssets(ctx, tx, cfg.AvatarPoolMax); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}
