package store

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"go.opentelemetry.io/otel/attribute"
	"lunarvow/internal/memory"
	"lunarvow/internal/model"
	"lunarvow/internal/telemetry"
	"lunarvow/internal/worker/sticker"
)

var stickerPatrolLocks sync.Map

// Manual and automatic schedulers share a mutex scoped to their QQ source.
// The mutex prevents overlapping paid calls without holding a SQL transaction.
func (s *QQStore) RunStickerPatrol(ctx context.Context, now time.Time, manual bool) (report string, patrolErr error) {
	lock, _ := stickerPatrolLocks.LoadOrStore(s.SourceID, &sync.Mutex{})
	mu := lock.(*sync.Mutex)
	if !mu.TryLock() {
		return "已有表情巡视正在执行", nil
	}
	defer mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	library := Library{Pool: s.Pool, Account: s.Account, Blobs: s.Blobs}
	cfg, err := library.StickerConfig(ctx)
	if err != nil {
		return "", err
	}
	if !manual {
		_, window := memory.NightWindow(now)
		if !cfg.PatrolEnabled || !window || cfg.LastPatrolAt != nil && now.Before(cfg.LastPatrolAt.Add(time.Duration(cfg.PatrolIntervalDays)*24*time.Hour)) {
			return "", nil
		}
	}
	rows, err := s.Pool.Query(ctx, `SELECT id,revision,tags,left(description,200),taste_score,use_count,
 greatest(0,floor(extract(epoch FROM ($2::timestamptz-created_at))/86400))::int,
 coalesce(last_used_at>=$2::timestamptz-interval '30 days',false)
 FROM qq_media_items WHERE source_id=$1 AND state='ready' AND NOT is_manual
 ORDER BY coalesce(last_reviewed_at,created_at),use_count,id LIMIT $3`, s.SourceID, now, cfg.PatrolBatchSize)
	if err != nil {
		return "", err
	}
	candidates, err := pgx.CollectRows(rows, pgx.RowToStructByPos[sticker.PatrolCandidate])
	if err != nil {
		return "", err
	}
	if len(candidates) == 0 {
		_, err = s.Pool.Exec(ctx, `UPDATE sticker_global_config SET last_patrol_at=$1`, now)
		return "暂无可巡视的自动收录表情", err
	}
	ctx, span := telemetry.Root(ctx, "scheduler.sticker_patrol", "sticker", attribute.Int("items", len(candidates)), attribute.Bool("manual", manual))
	defer func() { telemetry.End(span, patrolErr, "sticker_patrol_failed") }()
	if s.StickerPatrol == nil {
		return "", fmt.Errorf("未配置表情巡视 summary 模型")
	}
	interests, err := library.StickerInterests(ctx)
	if err != nil {
		return "", err
	}
	reviews, err := s.StickerPatrol(ctx, model.Personality, interests, candidates)
	if err == nil {
		err = sticker.ValidatePatrol(reviews, candidates)
	}
	if err != nil {
		slog.WarnContext(ctx, "表情巡视重评未完成，保留全部素材", "reason", err.Error())
		return "", err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var minimum int
	var enabled bool
	if err = tx.QueryRow(ctx, `SELECT min_taste_score,patrol_enabled FROM sticker_global_config FOR UPDATE`).Scan(&minimum, &enabled); err != nil {
		return "", err
	}
	if !manual && !enabled {
		return "", nil
	}
	// Recheck revision/manual status after the remote call, so admin edits win.
	live := map[int64]bool{}
	for _, c := range candidates {
		var revision int64
		err = tx.QueryRow(ctx, `SELECT revision FROM qq_media_items WHERE id=$1 AND source_id=$2 AND state='ready' AND NOT is_manual FOR UPDATE`, c.ID, s.SourceID).Scan(&revision)
		if err == nil {
			live[c.ID] = revision == c.Revision
		} else if err != pgx.ErrNoRows {
			return "", err
		}
	}
	scores := map[int64]int{}
	byID := map[int64]sticker.PatrolReview{}
	for _, r := range reviews {
		scores[r.ID] = r.TasteScore
		byID[r.ID] = r
	}
	deleted := map[int64]bool{}
	requiredKeep := map[int64]bool{}
	for _, c := range candidates {
		if live[c.ID] && scores[c.ID] < minimum {
			deleted[c.ID] = true
		}
	}
	for _, c := range candidates {
		r := byID[c.ID]
		if !live[c.ID] || deleted[c.ID] || requiredKeep[c.ID] || r.DuplicateOf == 0 {
			continue
		}
		// A duplicate is removed only when its referenced representative will survive.
		if live[r.DuplicateOf] && !deleted[r.DuplicateOf] && scores[r.DuplicateOf] >= minimum {
			deleted[c.ID] = true
			requiredKeep[r.DuplicateOf] = true
		}
	}
	ids := []int64{}
	kept := 0
	for _, c := range candidates {
		if !live[c.ID] {
			continue
		}
		if deleted[c.ID] {
			ids = append(ids, c.ID)
			continue
		}
		r := byID[c.ID]
		if _, err = tx.Exec(ctx, `UPDATE qq_media_items SET taste_score=$2,taste_reason=$3,last_reviewed_at=$4 WHERE id=$1 AND NOT is_manual`, c.ID, r.TasteScore, sticker.Bound(r.Reason, 50), now); err != nil {
			return "", err
		}
		kept++
	}
	removed, err := deleteStickers(ctx, tx, ids, true)
	if err != nil {
		return "", err
	}
	if err = rememberStickerRemovals(ctx, tx, removed, "定期巡视淘汰"); err != nil {
		return "", err
	}
	if _, err = tx.Exec(ctx, `UPDATE sticker_global_config SET last_patrol_at=$1`, now); err != nil {
		return "", err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", err
	}
	library.cleanupEvictedStickers(ctx, removed)
	slog.InfoContext(ctx, "表情库定期巡视完成", "reviewed", kept+len(removed), "kept", kept, "deleted", len(removed), "interval_days", cfg.PatrolIntervalDays, "deleted_ids", ids)
	return fmt.Sprintf("已巡视 %d 张，保留 %d 张，删除 %d 张。", kept+len(removed), kept, len(removed)), nil
}
