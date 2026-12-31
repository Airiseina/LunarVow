package qqruntime

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"lunarvow/internal/qq"
)

var videoCovers = newCoverResolver("https://api.bilibili.com/x/web-interface/view", http.DefaultClient)

type coverEntry struct {
	ready   chan struct{}
	pic     string
	expires time.Time
}

type coverResolver struct {
	endpoint    string
	spiEndpoint string
	spi         *spiEntry
	generation  uint64
	client      *http.Client
	mu          sync.Mutex
	entries     map[string]*coverEntry
}

func newCoverResolver(endpoint string, client *http.Client) *coverResolver {
	return &coverResolver{spiEndpoint: "https://api.bilibili.com/x/frontend/finger/spi", endpoint: endpoint, client: client, entries: make(map[string]*coverEntry)}
}

func (r *coverResolver) resolve(ctx context.Context, video map[string]any) string {
	for _, field := range []string{"jumpUrl", "webUrl"} {
		raw, _ := video[field].(string)
		v, ok := qq.ParseVideoLink(raw)
		if !ok {
			continue
		}
		if v.BVID != "" {
			return r.lookup(ctx, "bvid="+v.BVID)
		}
		if v.AID != "" {
			return r.lookup(ctx, "aid="+v.AID)
		}
	}
	coverWarning(ctx, time.Now(), "resolve", "missing_video_id", 0)
	return qq.DefaultBilibiliIcon
}

// A pending entry is also the single flight for this video across all pages.
// Publish errors to current waiters only so the next send can try again.
func (r *coverResolver) lookup(ctx context.Context, query string) string {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	r.mu.Lock()
	now := time.Now()
	if e := r.entries[query]; e != nil && (e.expires.IsZero() || e.expires.After(now)) {
		r.mu.Unlock()
		select {
		case <-e.ready:
			return e.pic
		case <-ctx.Done():
			coverWarning(ctx, start, "cache", "timeout", 0)
			return qq.DefaultBilibiliIcon
		}
	}
	if len(r.entries) >= 256 {
		oldest := ""
		for key, e := range r.entries {
			if !e.expires.IsZero() && (oldest == "" || e.expires.Before(r.entries[oldest].expires)) {
				oldest = key
			}
		}
		if oldest == "" {
			r.mu.Unlock()
			coverWarning(ctx, start, "cache", "full", 0)
			return qq.DefaultBilibiliIcon
		}
		delete(r.entries, oldest)
	}
	e := &coverEntry{ready: make(chan struct{})}
	r.entries[query] = e
	r.mu.Unlock()

	pic := r.fetch(ctx, query, start)
	r.mu.Lock()
	defer r.mu.Unlock()
	if pic == "" {
		delete(r.entries, query)
		pic = qq.DefaultBilibiliIcon
	}
	e.pic = pic
	e.expires = time.Now().Add(30 * time.Minute)
	close(e.ready)
	return pic
}

type spiEntry struct {
	ready          chan struct{}
	generation     uint64
	expires        time.Time
	cookie, reason string
	status         int
}

func coverWarning(ctx context.Context, start time.Time, stage, reason string, status int) {
	if ctx.Err() != nil {
		reason = ctx.Err().Error()
	}
	slog.WarnContext(ctx, "视频封面回退到默认图标", "stage", stage, "reason", reason, "http_status", status, "duration_ms", time.Since(start).Milliseconds())
}

// A late 412 must not invalidate a newer flight. Waiters read results only after ready closes.
func (r *coverResolver) cookies(ctx context.Context, rejected uint64) *spiEntry {
	r.mu.Lock()
	if e := r.spi; e != nil && e.generation != rejected && (e.expires.IsZero() || time.Now().Before(e.expires)) {
		r.mu.Unlock()
		select {
		case <-e.ready:
			return e
		case <-ctx.Done():
			return &spiEntry{reason: "timeout"}
		}
	}
	r.generation++
	e := &spiEntry{ready: make(chan struct{}), generation: r.generation}
	r.spi = e
	r.mu.Unlock()
	var spi struct {
		Code *int
		Data struct {
			B3 string `json:"b_3"`
			B4 string `json:"b_4"`
		}
	}
	e.status, e.reason = r.get(ctx, r.spiEndpoint, "", &spi)
	if e.reason == "" {
		b3, b4 := strings.TrimSpace(spi.Data.B3), strings.TrimSpace(spi.Data.B4)
		if spi.Code == nil || *spi.Code != 0 || b3 == "" || b4 == "" {
			e.reason = "invalid_spi"
		} else {
			e.cookie = "buvid3=" + b3 + "; buvid4=" + b4
		}
	}
	r.mu.Lock()
	if e.reason != "" {
		r.spi = nil
	} else {
		e.expires = time.Now().Add(6 * time.Hour)
	}
	close(e.ready)
	r.mu.Unlock()
	return e
}

func (r *coverResolver) fetch(ctx context.Context, query string, start time.Time) string {
	var rejected uint64
	for {
		e := r.cookies(ctx, rejected)
		if e.reason != "" {
			coverWarning(ctx, start, "spi", e.reason, e.status)
			return ""
		}
		var view struct {
			Code int
			Data struct{ Pic string }
		}
		status, reason := r.get(ctx, r.endpoint+"?"+query, e.cookie, &view)
		if status == http.StatusPreconditionFailed && rejected == 0 {
			rejected = e.generation
			continue
		}
		if reason == "" {
			if pic := qq.NormalizeVideoPic(view.Data.Pic); view.Code == 0 && pic != "" {
				return pic
			}
			reason = "invalid_view"
		}
		coverWarning(ctx, start, "view", reason, status)
		return ""
	}
}

func (r *coverResolver) get(ctx context.Context, endpoint, cookie string, out any) (int, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, "request"
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Referer", "https://www.bilibili.com")

	resp, err := r.client.Do(req)
	if err != nil {
		return 0, "transport"
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, "http"
	}
	const maxBody = 256 << 10
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(body) > maxBody || json.Unmarshal(body, out) != nil {
		return resp.StatusCode, "invalid_body"
	}
	return resp.StatusCode, ""
}
