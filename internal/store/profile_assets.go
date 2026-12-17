package store

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"lunarvow/internal/task"
	"lunarvow/internal/worker/profile"
	"lunarvow/internal/worker/surf"
	"time"
)

type AvatarReviewer func(context.Context, string) (profile.Review, error)

func (s *QQStore) CollectSurfAvatars(ctx context.Context, hits []task.Hit, review AvatarReviewer) error {
	return s.collectSurfAvatars(ctx, hits, review, surf.DownloadImage)
}
func (s *QQStore) collectSurfAvatars(ctx context.Context, hits []task.Hit, review AvatarReviewer, download func(context.Context, string) ([]byte, error)) error {
	if review == nil {
		return nil
	}
	cfg, e := s.ProfileConfig(ctx)
	if e != nil {
		return e
	}
	// Use the existing avatar capability switch. No extra consent switch is needed.
	if !cfg.AvatarEnabled {
		return nil
	}
	seen := map[string]bool{}
	attempts, reviews := 0, 0
	for _, h := range hits {
		for _, url := range h.Images {
			if seen[url] {
				continue
			}
			seen[url] = true
			if attempts >= 12 || reviews >= 4 {
				return nil
			}
			attempts++
			data, e := download(ctx, url)
			if e != nil {
				continue
			}
			sum := sha256.Sum256(data)
			sha := hex.EncodeToString(sum[:])
			var duplicate bool
			e = s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM bot_profile_assets WHERE source_id=$1 AND content_sha=$2) OR EXISTS(SELECT FROM bot_profile_asset_rejected WHERE source_id=$1 AND content_sha=$2 AND rejected_at>now()-interval '30 days')`, s.SourceID, sha).Scan(&duplicate)
			if e != nil {
				return e
			}
			if duplicate {
				continue
			}
			reviews++
			scored, e := review(ctx, "base64://"+base64.StdEncoding.EncodeToString(data))
			if e != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				continue
			}
			if e = s.saveSurfAvatar(ctx, data, sha, url, scored, cfg); e != nil {
				return e
			}
		}
	}
	return nil
}
func rejectAvatar(ctx context.Context, tx pgx.Tx, source, sha, reason string) error {
	_, e := tx.Exec(ctx, `INSERT INTO bot_profile_asset_rejected(source_id,content_sha,reason) VALUES($1,$2,$3) ON CONFLICT(source_id,content_sha) DO UPDATE SET reason=excluded.reason,rejected_at=now()`, source, sha, reason)
	return e
}
func (s *QQStore) saveSurfAvatar(ctx context.Context, data []byte, sha, url string, r profile.Review, cfg profile.Config) error {
	return s.savePublicAvatar(ctx, data, sha, url, r, cfg, false)
}
func (s *QQStore) savePublicAvatar(ctx context.Context, data []byte, sha, url string, r profile.Review, cfg profile.Config, comment bool) error {
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,741))`, s.SourceID); e != nil {
		return e
	}
	// Re-read hot settings after remote IO, before admission and eviction.
	var enabled bool
	if e = tx.QueryRow(ctx, `SELECT avatar_enabled,avatar_min_score,avatar_pool_max FROM profile_config FOR SHARE`).Scan(&enabled, &cfg.AvatarMinScore, &cfg.AvatarPoolMax); e != nil {
		return e
	}
	if !enabled {
		return tx.Commit(ctx)
	}
	if comment {
		var allowed bool
		if e = tx.QueryRow(ctx, `SELECT `+commentAvatarAllowed+` AND NOT `+knownCommentImage, s.SourceID, sha).Scan(&allowed); e != nil || !allowed {
			return e
		}
	}
	if r.Score < cfg.AvatarMinScore || r.Score > 10 {
		if e = rejectAvatar(ctx, tx, s.SourceID, sha, "taste_low"); e != nil {
			return e
		}
		return tx.Commit(ctx)
	}
	if _, e = tx.Exec(ctx, `INSERT INTO bot_profile_assets(source_id,data,origin,content_sha,taste_score,description,source_url,last_reviewed_at) VALUES($1,$2,'surf',$3,$4,$5,$6,now()) ON CONFLICT DO NOTHING`, s.SourceID, data, sha, r.Score, r.Description, url); e != nil {
		return e
	}
	if e = s.evictProfileAssets(ctx, tx, cfg.AvatarPoolMax); e != nil {
		return e
	}
	return tx.Commit(ctx)
}
func (s *QQStore) evictProfileAssets(ctx context.Context, tx pgx.Tx, limit int) error {
	// Used, lower scoring and older automatic candidates leave first; admin uploads stay.
	_, e := tx.Exec(ctx, `WITH ranked AS(SELECT id,content_sha,row_number() OVER(ORDER BY (used_at IS NOT NULL) DESC,taste_score ASC,id ASC) AS n,count(*) OVER() AS total FROM bot_profile_assets WHERE source_id=$1 AND origin IN ('surf','chat')), removed AS(DELETE FROM bot_profile_assets p USING ranked r WHERE p.id=r.id AND r.n<=r.total-$2 RETURNING p.content_sha,p.origin) INSERT INTO bot_profile_asset_rejected(source_id,content_sha,reason) SELECT $1,content_sha,CASE WHEN origin='chat' THEN 'chat_pool_eviction' ELSE 'pool_eviction' END FROM removed ON CONFLICT(source_id,content_sha) DO UPDATE SET reason=excluded.reason,rejected_at=now()`, s.SourceID, min(10, max(1, limit)))
	return e
}
func (s *QQStore) CleanupProfileAssets(ctx context.Context, manual bool) (int64, error) {
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return 0, e
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,741))`, s.SourceID); e != nil {
		return 0, e
	}
	var cfg profile.Config
	var raw []byte
	if e = tx.QueryRow(ctx, `SELECT to_jsonb(c) FROM profile_config c FOR UPDATE`).Scan(&raw); e != nil {
		return 0, e
	}
	if e = json.Unmarshal(raw, &cfg); e != nil {
		return 0, e
	}
	if !manual && (!cfg.AvatarCleanupEnabled || cfg.AvatarLastCleanupAt != nil && time.Since(*cfg.AvatarLastCleanupAt) < 24*time.Hour) {
		return 0, tx.Commit(ctx)
	}
	var count int64
	e = tx.QueryRow(ctx, `WITH removed AS(DELETE FROM bot_profile_assets WHERE source_id=$1 AND origin IN ('surf','chat') AND ((used_at IS NOT NULL AND used_at<now()-$2::int*interval '1 day') OR (used_at IS NULL AND created_at<now()-$2::int*interval '1 day' AND taste_score<=$3)) RETURNING content_sha), logged AS(INSERT INTO bot_profile_asset_rejected(source_id,content_sha,reason) SELECT $1,content_sha,'cleanup' FROM removed ON CONFLICT(source_id,content_sha) DO UPDATE SET reason=excluded.reason,rejected_at=now()) SELECT count(*) FROM removed`, s.SourceID, cfg.AvatarCleanupDays, cfg.AvatarMinScore).Scan(&count)
	if e != nil {
		return 0, e
	}
	if e = s.evictProfileAssets(ctx, tx, cfg.AvatarPoolMax); e != nil {
		return 0, e
	}
	if _, e = tx.Exec(ctx, `DELETE FROM bot_profile_asset_rejected WHERE source_id=$1 AND rejected_at<now()-interval '30 days'`, s.SourceID); e != nil {
		return 0, e
	}
	if _, e = tx.Exec(ctx, `UPDATE profile_config SET avatar_last_cleanup_at=now()`); e != nil {
		return 0, e
	}
	return count, tx.Commit(ctx)
}
func (s *QQStore) DeleteProfileAsset(ctx context.Context, id int64) error {
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,741))`, s.SourceID); e != nil {
		return e
	}
	var sha, origin string
	e = tx.QueryRow(ctx, `DELETE FROM bot_profile_assets WHERE source_id=$1 AND id=$2 RETURNING content_sha,origin`, s.SourceID, id).Scan(&sha, &origin)
	if errors.Is(e, pgx.ErrNoRows) {
		return InputError("素材不存在")
	}
	if e != nil {
		return e
	}
	if origin == "surf" || origin == "chat" {
		if e = rejectAvatar(ctx, tx, s.SourceID, sha, "admin_deleted"); e != nil {
			return e
		}
	}
	return tx.Commit(ctx)
}
