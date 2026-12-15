package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"lunarvow/internal/jsonobject"
	"lunarvow/internal/model"
	"lunarvow/internal/store"
	"lunarvow/internal/telemetry"
	"lunarvow/internal/worker/digest"
)

type LifeFeedSummary func(context.Context, string, []string) (string, error)

type lifeFeedFailure struct {
	ID  int64
	Err error
}

func (e lifeFeedFailure) Error() string { return failureReason(e.Err) }
func (e lifeFeedFailure) Unwrap() error { return e.Err }
func failureReason(err error) string {
	if reason := jsonobject.Reason(err); reason != "" {
		return reason
	}
	return model.Code(err)
}

// ValidateLifeFeed uses the same schema before closing the model call ledger row.
func ValidateLifeFeed(raw string) error {
	_, err := parseLifeFeedResult(raw)
	return err
}
func parseLifeFeedResult(raw string) (r store.LifeFeedResult, err error) {
	object, err := jsonobject.Extract(raw)
	if err != nil {
		return r, err
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(object), &fields) != nil {
		return r, jsonobject.ParseError("invalid_json")
	}
	score, e := jsonobject.Number(fields["interest_score"])
	if e != nil || math.Round(score) < 1 || math.Round(score) > 10 {
		return r, jsonobject.ParseError("invalid_score")
	}
	r.InterestScore = int(math.Round(score))
	for key, dest := range map[string]*string{"summary": &r.Summary, "impression": &r.Impression, "memory_key": &r.MemoryKey, "memory_body": &r.MemoryBody} {
		if len(fields[key]) > 0 && json.Unmarshal(fields[key], dest) != nil {
			return r, jsonobject.ParseError("invalid_text_field")
		}
		*dest = strings.TrimSpace(*dest)
	}
	if len(fields["tags"]) > 0 {
		r.Tags, err = jsonobject.StringList(fields["tags"])
		if err != nil {
			return r, jsonobject.ParseError("invalid_tags")
		}
	}
	if len(fields["memory_worthy"]) > 0 && string(fields["memory_worthy"]) != "null" {
		r.MemoryWorthy, err = jsonobject.Boolean(fields["memory_worthy"])
		if err != nil {
			return r, jsonobject.ParseError("invalid_memory_worthy")
		}
	}
	_ = json.Unmarshal(fields["memory_type"], &r.MemoryType)
	r.MemoryType = strings.TrimSpace(r.MemoryType)
	if r.MemoryType != "episodic" && r.MemoryType != "procedural" {
		r.MemoryType = "semantic"
	}
	if r.Summary == "" {
		r.Summary = r.Impression
	}
	if r.Impression == "" {
		r.Impression = r.Summary
	}
	if r.Summary == "" {
		return r, jsonobject.ParseError("missing_summary")
	}
	r.Impression = string([]rune(r.Impression)[:min(120, len([]rune(r.Impression)))])
	return r, nil
}

type LifeFeedRepository interface {
	ClaimLifeFeed(context.Context) (store.LifeFeed, bool, error)
	RecentSelfTitles(context.Context) ([]string, error)
	FinishLifeFeed(context.Context, store.LifeFeed, store.LifeFeedResult, error) error
	CleanupLifeFeeds(context.Context) error
}

func ProcessLifeFeed(ctx context.Context, repo LifeFeedRepository, summarize LifeFeedSummary) (processed bool, runErr error) {
	f, ok, err := repo.ClaimLifeFeed(ctx)
	if err != nil || !ok {
		return false, err
	}
	ctx, span := telemetry.Root(ctx, "scheduler.life_feed", "life_feed", attribute.Int64("feed_id", f.ID))
	defer func() { telemetry.End(span, runErr, failureReason(runErr)) }()
	titles, err := repo.RecentSelfTitles(ctx)
	var result store.LifeFeedResult
	if err == nil {
		meta := []rune(string(f.Meta))
		if len(meta) > 2000 {
			meta = meta[:2000]
		}
		input, _ := json.Marshal(map[string]any{"title": f.Title, "url": f.URL, "kind": f.Kind, "text": f.Text, "meta_excerpt": string(meta), "occurred_at": f.OccurredAt, "published_at": f.OccurredAt, "current_date": time.Now().In(time.FixedZone("Asia/Shanghai", 8*3600)).Format("2006-01-02"), "recent_memory_titles": titles})
		var raw string
		raw, err = summarize(ctx, string(input), f.Images)
		if err == nil {
			result, err = parseLifeFeedResult(raw)
		}
	}
	result.Impression = string([]rune(result.Impression)[:min(120, len([]rune(result.Impression)))])
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if e := repo.FinishLifeFeed(save, f, result, err); e != nil {
		return true, lifeFeedFailure{f.ID, e}
	}
	if err != nil {
		return true, lifeFeedFailure{f.ID, err}
	}
	return true, nil
}

// RunLifeFeed retains the original call contract and defaults to five consumers.
func RunLifeFeed(ctx context.Context, repo LifeFeedRepository, summarize LifeFeedSummary, log *slog.Logger, wake ...<-chan struct{}) {
	RunLifeFeedConcurrent(ctx, repo, summarize, log, digest.DefaultConcurrency, wake...)
}

func RunLifeFeedConcurrent(ctx context.Context, repo LifeFeedRepository, summarize LifeFeedSummary, log *slog.Logger, concurrency int, wake ...<-chan struct{}) {
	n, err := digest.Concurrency(concurrency)
	if err != nil {
		log.Error("见闻并发配置无效", "code", "invalid_role_concurrency")
		return
	}
	repeatWake(ctx, 30*time.Second, firstWake(wake), func(bool) {
		cleanup, cancel := context.WithTimeout(ctx, 5*time.Second)
		if err := repo.CleanupLifeFeeds(cleanup); err != nil && ctx.Err() == nil {
			log.Warn("见闻清理延后", "code", "life_feed_cleanup_failed")
		}
		cancel()
		var workers sync.WaitGroup
		for range n {
			workers.Go(func() {
				for ctx.Err() == nil {
					// Each claim commits before any LLM/Blob IO; bound work below the lease.
					work, cancel := context.WithTimeout(ctx, 120*time.Second)
					processed, err := ProcessLifeFeed(work, repo, summarize)
					cancel()
					if err != nil {
						if ctx.Err() == nil {
							var failed lifeFeedFailure
							_ = errors.As(err, &failed)
							log.Warn("见闻总结延后", "code", "life_feed_summary_failed", "feed_id", failed.ID, "reason", failureReason(err))
						}
						// Retry on the next wake instead of spinning on unavailable APIs.
						return
					}
					if !processed {
						return
					}
				}
			})
		}
		workers.Wait()
	})
}
