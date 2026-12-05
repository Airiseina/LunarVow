package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"lunarvow/internal/jsonobject"
	"lunarvow/internal/store"
)

type LifeFeedSummary func(context.Context, string, []string) (string, error)

func ProcessLifeFeed(ctx context.Context, repo store.ExternalPlugins, summarize LifeFeedSummary) (bool, error) {
	f, ok, err := repo.ClaimLifeFeed(ctx)
	if err != nil || !ok {
		return false, err
	}
	titles, err := repo.RecentSelfTitles(ctx)
	var result store.LifeFeedResult
	if err == nil {
		meta := []rune(string(f.Meta))
		if len(meta) > 2000 {
			meta = meta[:2000]
		}
		input, _ := json.Marshal(map[string]any{"title": f.Title, "url": f.URL, "kind": f.Kind, "text": f.Text, "meta_excerpt": string(meta), "occurred_at": f.OccurredAt, "recent_memory_titles": titles})
		var raw string
		raw, err = summarize(ctx, string(input), f.Images)
		if err == nil {
			raw, err = jsonobject.Extract(raw)
			if err == nil {
				err = json.Unmarshal([]byte(raw), &result)
			}
		}
	}
	if err == nil && (result.InterestScore < 1 || result.InterestScore > 10 || result.Summary == "") {
		err = errors.New("见闻总结格式无效")
	}
	result.Impression = string([]rune(result.Impression)[:min(120, len([]rune(result.Impression)))])
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if e := repo.FinishLifeFeed(save, f, result, err); e != nil {
		return true, e
	}
	return true, err
}
func RunLifeFeed(ctx context.Context, repo store.ExternalPlugins, summarize LifeFeedSummary, log *slog.Logger) {
	for ctx.Err() == nil {
		work, cancel := context.WithTimeout(ctx, 120*time.Second)
		if err := repo.CleanupLifeFeeds(work); err != nil && ctx.Err() == nil {
			log.Warn("见闻清理延后", "code", "life_feed_cleanup_failed")
		}
		_, err := ProcessLifeFeed(work, repo, summarize)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Warn("见闻总结延后", "code", "life_feed_summary_failed")
		}
		timer := time.NewTimer(30 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
