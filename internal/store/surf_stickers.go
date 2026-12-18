package store

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
	"lunarvow/internal/worker/sticker"
	"lunarvow/internal/worker/surf"
)

type SurfImageItemReport struct {
	URL        string `json:"url"`
	Outcome    string `json:"outcome"` // sticker_saved | avatar_saved | duplicate | rejected | download_failed | vision_failed | skipped
	Reason     string `json:"reason"`
	Label      string `json:"label,omitempty"`
	TasteScore int    `json:"taste_score,omitempty"`
	MediaID    int64  `json:"media_id,omitempty"`
	Bytes      int    `json:"bytes,omitempty"`
}

type SurfImageHarvestReport struct {
	Source           string                `json:"source"`
	Found            int                   `json:"found"`
	Downloaded       int                   `json:"downloaded"`
	Duplicates       int                   `json:"duplicates"`
	SavedStickers    int                   `json:"saved_stickers"`
	RejectedStickers int                   `json:"rejected_stickers"`
	SavedAvatars     int                   `json:"saved_avatars"`
	FailedDownloads  int                   `json:"failed_downloads"`
	Items            []SurfImageItemReport `json:"items"`
}

type SurfURLTestReport struct {
	URL         string                 `json:"url"`
	TextPreview string                 `json:"text_preview"`
	PublishedAt *time.Time             `json:"published_at,omitempty"`
	Images      []string               `json:"images"`
	Harvest     SurfImageHarvestReport `json:"harvest"`
}

// RecentLifeFeedImageSources collects image URLs and source page referers from recently imported feeds.
func (s *QQStore) RecentLifeFeedImageSources(ctx context.Context, since time.Time, limit int) []struct{ URL, Referer string } {
	if limit <= 0 {
		limit = 12
	}
	rows, err := s.Pool.Query(ctx, `SELECT url,images FROM bot_life_feeds WHERE source_id=$1 AND created_at>=$2 AND jsonb_array_length(coalesce(images,'[]'::jsonb))>0 ORDER BY id DESC LIMIT 10`, s.SourceID, since)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []struct{ URL, Referer string }
	seen := map[string]bool{}
	for rows.Next() {
		var pageURL string
		var images []string
		if rows.Scan(&pageURL, &images) != nil {
			continue
		}
		for _, img := range images {
			img = strings.TrimSpace(img)
			if img == "" || seen[img] {
				continue
			}
			seen[img] = true
			out = append(out, struct{ URL, Referer string }{URL: img, Referer: pageURL})
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}

// HarvestSurfImages downloads web/feed images, screens them via sticker vision into qq_media_items
// (preserving original GIF/WebP/PNG/JPEG bytes), and optionally routes suitable non-memes to the avatar pool.
func (s *QQStore) HarvestSurfImages(ctx context.Context, source string, candidates []struct{ URL, Referer string }, tagger stickerTagger, reviewAvatar AvatarReviewer, maxImages int, bypassRejectCache bool) (SurfImageHarvestReport, error) {
	report := SurfImageHarvestReport{Source: source, Items: []SurfImageItemReport{}}
	if maxImages <= 0 {
		maxImages = 6
	}
	seen := map[string]bool{}
	var list []struct{ URL, Referer string }
	for _, c := range candidates {
		u := strings.TrimSpace(c.URL)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		list = append(list, struct{ URL, Referer string }{URL: u, Referer: strings.TrimSpace(c.Referer)})
		if len(list) >= maxImages {
			break
		}
	}
	report.Found = len(list)
	if len(list) == 0 {
		return report, nil
	}

	var minScore, capacity int
	if err := s.Pool.QueryRow(ctx, `SELECT min_taste_score,max_items FROM sticker_global_config`).Scan(&minScore, &capacity); err != nil {
		minScore, capacity = 6, 200
	}
	profileCfg, _ := s.ProfileConfig(ctx)

	for _, c := range list {
		if ctx.Err() != nil {
			report.Items = append(report.Items, SurfImageItemReport{URL: c.URL, Outcome: "skipped", Reason: "外层超时中止"})
			break
		}
		raw, err := surf.DownloadMediaWithLimit(ctx, c.URL, c.Referer, MaxStickerBytes)
		if err != nil {
			report.FailedDownloads++
			report.Items = append(report.Items, SurfImageItemReport{URL: c.URL, Outcome: "download_failed", Reason: err.Error()})
			continue
		}
		report.Downloaded++
		clean, err := stickerPixelsContext(ctx, raw)
		if err != nil {
			report.RejectedStickers++
			report.Items = append(report.Items, SurfImageItemReport{URL: c.URL, Outcome: "rejected", Reason: "图片解码校验失败：" + err.Error(), Bytes: len(raw)})
			continue
		}
		sha := stickerSHA(clean)
		assetKey := "surf:" + sha
		dup, err := stickerContentExists(ctx, s.Pool, s.SourceID, sha)
		if err == nil && dup {
			report.Duplicates++
			report.Items = append(report.Items, SurfImageItemReport{URL: c.URL, Outcome: "duplicate", Reason: "已在表情库中", Bytes: len(clean)})
			continue
		}
		if !bypassRejectCache {
			var recentlyRejected bool
			_ = s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_media_rejected WHERE source_id=$1 AND asset_key=$2 AND rejected_at>now()-interval '30 days')`, s.SourceID, assetKey).Scan(&recentlyRejected)
			if recentlyRejected {
				report.Duplicates++
				report.Items = append(report.Items, SurfImageItemReport{URL: c.URL, Outcome: "duplicate", Reason: "30天内已审过并拒收", Bytes: len(clean)})
				continue
			}
		}
		if tagger == nil {
			report.Items = append(report.Items, SurfImageItemReport{URL: c.URL, Outcome: "skipped", Reason: "未配置视觉模型（vision）", Bytes: len(clean)})
			continue
		}
		imageData, err := stickerVisionData(ctx, clean)
		if err != nil {
			report.Items = append(report.Items, SurfImageItemReport{URL: c.URL, Outcome: "vision_failed", Reason: err.Error(), Bytes: len(clean)})
			continue
		}
		rawTag, err := tagger(ctx, imageData, nil)
		if err != nil {
			report.Items = append(report.Items, SurfImageItemReport{URL: c.URL, Outcome: "vision_failed", Reason: "视觉鉴图失败：" + err.Error(), Bytes: len(clean)})
			continue
		}
		vision, err := sticker.ParseVision(rawTag)
		if err != nil {
			report.Items = append(report.Items, SurfImageItemReport{URL: c.URL, Outcome: "vision_failed", Reason: "视觉返回格式无法解析", Bytes: len(clean)})
			continue
		}
		if vision.IsMeme && vision.TasteScore >= minScore {
			mediaID, saveErr := s.saveSurfSticker(ctx, clean, assetKey, vision, capacity)
			if saveErr != nil {
				report.Items = append(report.Items, SurfImageItemReport{URL: c.URL, Outcome: "vision_failed", Reason: "写入表情库失败：" + saveErr.Error(), Bytes: len(clean)})
				continue
			}
			report.SavedStickers++
			label := vision.Description
			if len(vision.Tags) > 0 {
				label = strings.Join(vision.Tags, " / ")
			}
			report.Items = append(report.Items, SurfImageItemReport{
				URL:        c.URL,
				Outcome:    "sticker_saved",
				Reason:     fmt.Sprintf("已收录入表情库（评分 %d/10）", vision.TasteScore),
				Label:      label,
				TasteScore: vision.TasteScore,
				MediaID:    mediaID,
				Bytes:      len(clean),
			})
			continue
		}

		// Not accepted as a sticker: record reject cache, and optionally evaluate for avatar pool using the same bytes.
		rejectReason := vision.TasteReason
		if !vision.IsMeme {
			if rejectReason == "" {
				rejectReason = "视觉判定非表情包/梗图"
			}
		} else {
			rejectReason = fmt.Sprintf("表情评分 %d 低于门槛 %d（%s）", vision.TasteScore, minScore, vision.TasteReason)
		}
		_, _ = s.Pool.Exec(ctx, `INSERT INTO qq_media_rejected(source_id,asset_key,reason,rejected_at) VALUES($1,$2,$3,now()) ON CONFLICT(source_id,asset_key) DO UPDATE SET reason=EXCLUDED.reason,rejected_at=now()`, s.SourceID, assetKey, rejectReason)
		avatarSaved := false
		if reviewAvatar != nil && profileCfg.AvatarEnabled && surf.ValidateAvatarImage(raw) == nil {
			sum := sha256.Sum256(raw)
			rawSHA := hex.EncodeToString(sum[:])
			var avatarDup bool
			_ = s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM bot_profile_assets WHERE source_id=$1 AND content_sha=$2) OR EXISTS(SELECT FROM bot_profile_asset_rejected WHERE source_id=$1 AND content_sha=$2 AND rejected_at>now()-interval '30 days')`, s.SourceID, rawSHA).Scan(&avatarDup)
			if !avatarDup {
				if scored, rErr := reviewAvatar(ctx, "base64://"+base64.StdEncoding.EncodeToString(raw)); rErr == nil {
					if sErr := s.saveSurfAvatar(ctx, raw, rawSHA, c.URL, scored, profileCfg); sErr == nil && scored.Score >= profileCfg.AvatarMinScore {
						avatarSaved = true
						report.SavedAvatars++
						report.Items = append(report.Items, SurfImageItemReport{
							URL:        c.URL,
							Outcome:    "avatar_saved",
							Reason:     fmt.Sprintf("非表情但适合做头像，已入头像池（评分 %d/10）", scored.Score),
							Label:      scored.Description,
							TasteScore: scored.Score,
							Bytes:      len(raw),
						})
					}
				}
			}
		}
		if !avatarSaved {
			report.RejectedStickers++
			report.Items = append(report.Items, SurfImageItemReport{
				URL:        c.URL,
				Outcome:    "rejected",
				Reason:     rejectReason,
				TasteScore: vision.TasteScore,
				Bytes:      len(clean),
			})
		}
	}
	slog.InfoContext(ctx, "上网见闻抓图完成", "source", source, "found", report.Found, "downloaded", report.Downloaded,
		"saved_stickers", report.SavedStickers, "saved_avatars", report.SavedAvatars,
		"rejected", report.RejectedStickers, "failed_downloads", report.FailedDownloads)
	return report, nil
}

func (s *QQStore) saveSurfSticker(ctx context.Context, clean []byte, assetKey string, vision sticker.Vision, capacity int) (int64, error) {
	return s.savePublicSticker(ctx, clean, assetKey, vision, capacity, false)
}

func (s *QQStore) savePublicSticker(ctx context.Context, clean []byte, assetKey string, vision sticker.Vision, capacity int, comment bool) (int64, error) {
	blob, err := putSticker(ctx, (Library{Pool: s.Pool, Blobs: s.Blobs}).blobStore(), clean)
	if err != nil {
		return 0, err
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
		return 0, err
	}
	defer tx.Rollback(ctx)
	if comment {
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,741))`, s.SourceID); err != nil {
			return 0, err
		}
		if err = tx.QueryRow(ctx, `SELECT max_items,min_taste_score FROM sticker_global_config FOR UPDATE`).Scan(&capacity, &vision.TasteScore); err != nil {
			return 0, err
		}
		var allowed bool
		if err = tx.QueryRow(ctx, `SELECT `+commentStickerAllowed+` AND NOT `+knownCommentImage+` FROM sticker_global_config`, s.SourceID, blob.sha).Scan(&allowed); err != nil || !allowed {
			return 0, err
		}
	}
	tags := sticker.ParseTags(strings.Join(vision.Tags, " "))
	tag := ""
	if len(tags) > 0 {
		tag = tags[0]
	}
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO qq_media_items(
  source_id,thread_id,asset_key,origin_asset_key,content_sha,blob_sha,storage_backend,storage_key,
  state,vision_state,tag,tags,description,taste_score,taste_reason,is_manual,last_reviewed_at
) VALUES($1,NULL,$2,$2,$3,NULLIF($4,''),$5,$6,'ready','done',$7,$8,$9,$10,$11,false,now())
RETURNING id`, s.SourceID, assetKey, blob.sha, blob.pgSHA, blob.backend, blob.key, tag, tags, vision.Description, vision.TasteScore, vision.TasteReason).Scan(&id)
	if err != nil {
		return 0, err
	}
	evicted, err := evictStickers(ctx, tx, capacity)
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, err
	}
	committed = true
	blob.release()
	blob.release = func() {}
	(Library{Pool: s.Pool, Blobs: s.Blobs}).cleanupEvictedStickers(ctx, evicted)
	return id, nil
}

type InspectCommentImages func(context.Context, string) ([]string, error)

// HarvestLifeFeedImages uses stored candidates first and backfills legacy video comments on demand.
func (s *QQStore) HarvestLifeFeedImages(ctx context.Context, feedID int64, tagger stickerTagger, reviewAvatar AvatarReviewer, inspect InspectCommentImages) (SurfImageHarvestReport, error) {
	var pageURL, kind, bvid string
	var images []string
	err := s.Pool.QueryRow(ctx, `SELECT url,images,kind,video_bvid FROM bot_life_feeds WHERE source_id=$1 AND id=$2`, s.SourceID, feedID).Scan(&pageURL, &images, &kind, &bvid)
	if errors.Is(err, pgx.ErrNoRows) {
		return SurfImageHarvestReport{}, InputError("见闻不存在")
	}
	if err != nil {
		return SurfImageHarvestReport{}, err
	}
	if len(images) == 0 && kind == "video" {
		// Video HTML contains covers, never use it as a source for sticker candidates.
		if bvid == "" {
			for _, ref := range qq.ExtractBilibiliVideoRefs(qq.Message{Text: pageURL}) {
				if ref.BVID != "" {
					bvid = ref.BVID
					break
				}
			}
		}
		if bvid != "" && inspect != nil {
			images, err = inspect(ctx, bvid)
			if err != nil {
				return SurfImageHarvestReport{}, err
			}
			if len(images) > 0 {
				_, err = s.Pool.Exec(ctx, "UPDATE bot_life_feeds SET images=$3 WHERE source_id=$1 AND id=$2", s.SourceID, feedID, surfImages(images))
				if err != nil {
					return SurfImageHarvestReport{}, err
				}
			}
		}
	} else if len(images) == 0 && strings.TrimSpace(pageURL) != "" {
		if page, pErr := surf.FetchPage(ctx, pageURL); pErr == nil && len(page.Images) > 0 {
			images = page.Images
			_, _ = s.Pool.Exec(ctx, `UPDATE bot_life_feeds SET images=$3 WHERE source_id=$1 AND id=$2`, s.SourceID, feedID, surfImages(images))
		} else if pErr != nil {
			return SurfImageHarvestReport{
				Source: fmt.Sprintf("feed:%d", feedID),
				Items:  []SurfImageItemReport{{URL: pageURL, Outcome: "download_failed", Reason: "网页抓取失败：" + pErr.Error()}},
			}, nil
		}
	}
	var cands []struct{ URL, Referer string }
	for _, img := range images {
		cands = append(cands, struct{ URL, Referer string }{URL: img, Referer: pageURL})
	}
	return s.HarvestSurfImages(ctx, fmt.Sprintf("feed:%d", feedID), cands, tagger, reviewAvatar, 6, true)
}

// TestSurfURL fetches any public web URL, extracts text & images, and tests harvesting into the sticker pool.
func (s *QQStore) TestSurfURL(ctx context.Context, rawURL string, tagger stickerTagger, reviewAvatar AvatarReviewer) (SurfURLTestReport, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return SurfURLTestReport{}, InputError("请输入要测试的公开网页 URL")
	}
	page, err := surf.FetchPage(ctx, rawURL)
	if err != nil {
		return SurfURLTestReport{}, InputError("网页抓取失败：" + err.Error())
	}
	var cands []struct{ URL, Referer string }
	for _, img := range page.Images {
		cands = append(cands, struct{ URL, Referer string }{URL: img, Referer: rawURL})
	}
	harvest, err := s.HarvestSurfImages(ctx, "url_test", cands, tagger, reviewAvatar, 6, true)
	if err != nil {
		return SurfURLTestReport{}, err
	}
	return SurfURLTestReport{
		URL:         rawURL,
		TextPreview: page.Text,
		PublishedAt: page.PublishedAt,
		Images:      page.Images,
		Harvest:     harvest,
	}, nil
}
