package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"lunarvow/internal/calendar"
	"lunarvow/internal/gateway"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

type GatewayBrowseStore interface {
	SeenVideos(context.Context, string, []string, []string) (map[string]bool, error)
	ListDueGatewayBrowses(context.Context) ([]store.GatewayPlatform, error)
	GetGatewayPlatformByID(context.Context, string) (store.GatewayPlatform, error)
	RecordGatewayBrowseRun(context.Context, string, string, time.Time) error
	EnqueueGatewayLifeFeed(context.Context, string, store.LifeFeed) (int64, bool, error)
}
type GatewayBrowseHub interface {
	Session(string) gateway.PlatformSession
	BrowseFeed(context.Context, string, gateway.BrowseRequest) (gateway.BrowseResult, error)
}
type GatewayBrowseRunner struct {
	Selector interface {
		SelectBilibiliVideos(context.Context, string) ([]string, error)
	}
	Inspector        gateway.VideoInspector
	Summarizer       gateway.VideoSummarizer
	Store            GatewayBrowseStore
	Hub              GatewayBrowseHub
	LifeFeedSourceID string
	WakeLifeFeed     func()
	running          sync.Map
}
type GatewayBrowseSummary struct {
	Reason  string `json:"reason,omitempty"`
	Added   int    `json:"added"`
	Fetched int    `json:"fetched"`
	Status  string `json:"status"`
}

func activeBrowseTime(t time.Time, c store.GatewayPlatformSettings) time.Time {
	t = t.In(calendar.Beijing)
	start, end, h := c.WindowStartHour, c.WindowEndHour, t.Hour()
	if start < end && h >= start && h < end || start >= end && (h >= start || h < end) {
		return t
	}
	next := time.Date(t.Year(), t.Month(), t.Day(), start, 0, 0, 0, calendar.Beijing)
	if next.Before(t) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

func nextGatewayBrowse(now time.Time, c store.GatewayPlatformSettings) time.Time {
	interval := time.Duration(c.BrowseIntervalMinutes) * time.Minute
	if interval == 0 {
		hours := c.WindowEndHour - c.WindowStartHour
		if hours <= 0 {
			hours += 24
		}
		interval = time.Duration(hours) * time.Hour / time.Duration(max(1, c.BrowseRunsPerDay))
	}
	return activeBrowseTime(now.Add(interval), c)
}

func RunGatewayBrowse(ctx context.Context, r *GatewayBrowseRunner, log *slog.Logger) {
	repeatWake(ctx, 30*time.Second, nil, func(bool) {
		db, cancel := context.WithTimeout(ctx, 3*time.Second)
		due, err := r.Store.ListDueGatewayBrowses(db)
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				log.WarnContext(ctx, "平台巡航查询失败")
			}
			return
		}
		var wg sync.WaitGroup
		for _, p := range due {
			wg.Go(func() {
				if _, err := r.run(ctx, p, time.Now(), false); err != nil && ctx.Err() == nil {
					log.WarnContext(ctx, "平台巡航失败", "source", p.SourceID)
				}
			})
		}
		wg.Wait()
	})
}

// BrowseNow uses the platform registry ID, independent of the automatic schedule.
func (r *GatewayBrowseRunner) BrowseNow(ctx context.Context, id string) (GatewayBrowseSummary, error) {
	db, cancel := context.WithTimeout(ctx, 3*time.Second)
	p, err := r.Store.GetGatewayPlatformByID(db, id)
	cancel()
	if err != nil {
		return GatewayBrowseSummary{}, err
	}
	return r.run(ctx, p, time.Now(), true)
}

func browseBlocked(raw json.RawMessage, now time.Time, feed string) bool {
	var h gateway.HealthSnapshot
	if json.Unmarshal(raw, &h) != nil {
		return false
	}
	if h.Auth == "expired" || h.Auth == "invalid" || h.State == "offline" || h.State == "circuit_open" {
		return true
	}
	for _, c := range h.Circuits {
		switch c.Bucket {
		case "auth", "browse", "content.browse", "browse_feed", "global", feed:
			if c.State == "open" && (c.Until == nil || c.Until.After(now)) {
				return true
			}
		}
	}
	return false
}

func (r *GatewayBrowseRunner) run(ctx context.Context, p store.GatewayPlatform, now time.Time, manual bool) (out GatewayBrowseSummary, err error) {
	c := p.Settings
	if !p.Enabled || !manual && !c.BrowseEnabled {
		return GatewayBrowseSummary{Status: "disabled"}, nil
	}
	if _, busy := r.running.LoadOrStore(p.SourceID, true); busy {
		return GatewayBrowseSummary{Status: "busy"}, nil
	}
	defer r.running.Delete(p.SourceID)
	out.Status = "failed"
	defer func() {
		if out.Added > 0 && r.WakeLifeFeed != nil {
			r.WakeLifeFeed()
		}
		db, stop := context.WithTimeout(ctx, 3*time.Second)
		defer stop()
		next := nextGatewayBrowse(now, c)
		if start := activeBrowseTime(now, c); !manual && start.After(now) {
			next = start
		}
		record := out.Status
		if record == "partial" {
			record += ":" + out.Reason
		}
		err = errors.Join(err, r.Store.RecordGatewayBrowseRun(db, p.SourceID, record, next))
	}()
	session := r.Hub.Session(p.SourceID)
	feed := ""
	if session != nil && p.Protocol == "bilicat.v1" {
		feed = "video.popular"
		if session.HasCapability("video.recommend") {
			feed = "video.recommend"
		}
	}
	switch {
	case !manual && activeBrowseTime(now, c).After(now):
		out.Status = "outside_window"
	case session == nil:
		out.Status = "skipped_offline"
	case p.Protocol == "bilicat.v1" && !session.HasCapability("video.recommend") && !session.HasCapability("video.popular"),
		p.Protocol != "bilicat.v1" && !session.HasCapability("content.browse") && !session.HasCapability("browse_feed"):
		out.Status = "skipped_ungranted"
	case browseBlocked(p.HealthJSON, now, feed):
		out.Status = "skipped_circuit"
	default:
		work, stop := context.WithTimeout(ctx, 90*time.Second)
		defer stop()
		result, e := r.Hub.BrowseFeed(work, p.SourceID, gateway.BrowseRequest{Limit: c.BrowseItemsPerRun, Options: c.BrowseOptions})
		if errors.Is(e, gateway.ErrOffline) {
			out.Status = "skipped_offline"
			return out, nil
		}
		if errors.Is(e, gateway.ErrUnsupported) {
			out.Status = "skipped_ungranted"
			return out, nil
		}
		if e != nil {
			return out, e
		}
		out.Fetched = len(result.Items)
		if p.Protocol == "bilicat.v1" {
			result.Items, e = r.selectVideos(work, result.Items)
			if e != nil {
				return out, e
			}
		}
		for i, item := range result.Items {
			if c.BrowseItemsPerRun > 0 && i >= c.BrowseItemsPerRun {
				break
			}
			if item.ExternalID == "" {
				continue
			}
			if item.Kind == "video" && p.Platform == "bilibili" && r.Inspector != nil {
				refs := qq.ExtractBilibiliVideoRefs(qq.Message{Text: item.URL})
				if len(refs) == 0 {
					refs = qq.ExtractBilibiliVideoRefs(qq.Message{Text: "https://www.bilibili.com/video/" + item.ExternalID})
				}
				if len(refs) > 0 {
					refs[0].Title, refs[0].Author = item.Title, item.Author
					item.URL = refs[0].URL
					var issue string
					item.Text, item.Images, issue = gateway.BuildVideoLifeFeed(work, r.Inspector, r.Summarizer, refs[0], &item)
					if out.Reason == "" {
						out.Reason = issue
					}
				}
			}
			feed := gatewayLifeFeed(r.LifeFeedSourceID, p, item)
			_, duplicate, e := r.Store.EnqueueGatewayLifeFeed(work, r.LifeFeedSourceID, feed)
			if e != nil {
				return out, e
			}
			if !duplicate {
				out.Added++
			}
		}
		out.Status = "ok"
		if out.Reason != "" {
			out.Status = "partial"
		}
	}
	return out, nil
}

func gatewayLifeFeed(source string, p store.GatewayPlatform, item gateway.BrowseItem) store.LifeFeed {
	kind := item.Kind
	switch kind {
	case "video", "article":
	case "post":
		kind = "article"
	default:
		kind = "other"
	}
	fields := map[string]any{"platform": p.Platform, "gateway_source_id": p.SourceID, "account_id": p.AccountID, "external_id": item.ExternalID, "author": item.Author, "tags": item.Tags, "metrics": item.Metrics}
	if p.Platform == "bilibili" && kind == "video" {
		if pic := qq.NormalizeVideoPic(item.PicURL); pic != "" {
			fields["pic_url"] = pic
		}
		if len(item.HotComments) > 0 {
			fields["hot_comments"] = item.HotComments
		}
	}
	meta, _ := json.Marshal(fields)
	text := item.Text
	if len(text) > 16384 {
		text = strings.ToValidUTF8(text[:16384], "")
	}
	f := store.LifeFeed{SourceID: source, Origin: "gateway", Kind: kind, Title: item.Title, URL: item.URL, Text: text, Images: item.Images, Meta: meta, IdempotencyKey: fmt.Sprintf("gateway:%s:%s", p.Platform, item.ExternalID)}
	if p.Protocol == "bilicat.v1" && kind == "video" {
		f.VideoBVID, f.VideoAID, f.TriggerEvent = item.ExternalID, item.AID, true
	}
	if !item.PublishedAt.IsZero() {
		f.OccurredAt = &item.PublishedAt
	}
	return f
}

func (r *GatewayBrowseRunner) selectVideos(ctx context.Context, items []gateway.BrowseItem) ([]gateway.BrowseItem, error) {
	var ids, urls []string
	for _, x := range items {
		ids = append(ids, x.ExternalID)
		urls = append(urls, x.URL)
	}
	seen, err := r.Store.SeenVideos(ctx, r.LifeFeedSourceID, ids, urls)
	if err != nil {
		return nil, err
	}
	unseen := map[string]gateway.BrowseItem{}
	var candidates []map[string]any
	first := ""
	for _, x := range items {
		if seen[x.ExternalID] || seen[x.URL] || x.ExternalID == "" {
			continue
		}
		seen[x.ExternalID] = true
		if first == "" {
			first = x.ExternalID
		}
		unseen[x.ExternalID] = x
		candidates = append(candidates, map[string]any{"bvid": x.ExternalID, "title": x.Title, "author": x.Author, "tname": x.Category, "rcmd_reason": x.Reason, "views": x.Metrics["views"], "duration_ms": x.Metrics["duration_ms"]})
	}
	if first == "" {
		return nil, nil
	}
	if r.Selector == nil {
		return []gateway.BrowseItem{unseen[first]}, nil
	}
	raw, _ := json.Marshal(candidates)
	selected, err := r.Selector.SelectBilibiliVideos(ctx, string(raw))
	if err != nil {
		selected = []string{first}
	}
	var out []gateway.BrowseItem
	for _, id := range selected {
		if item, ok := unseen[id]; ok {
			out = append(out, item)
			delete(unseen, id)
		}
		if len(out) == 2 {
			break
		}
	}
	return out, nil
}
