package qqruntime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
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
	endpoint string
	client   *http.Client
	mu       sync.Mutex
	entries  map[string]*coverEntry
}

func newCoverResolver(endpoint string, client *http.Client) *coverResolver {
	return &coverResolver{endpoint: endpoint, client: client, entries: make(map[string]*coverEntry)}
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
	return qq.DefaultBilibiliIcon
}

// A pending entry is also the single flight for this video across all pages.
// Publish errors to current waiters only so the next send can try again.
func (r *coverResolver) lookup(ctx context.Context, query string) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	r.mu.Lock()
	now := time.Now()
	if e := r.entries[query]; e != nil && (e.expires.IsZero() || e.expires.After(now)) {
		r.mu.Unlock()
		select {
		case <-e.ready:
			return e.pic
		case <-ctx.Done():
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
			return qq.DefaultBilibiliIcon
		}
		delete(r.entries, oldest)
	}
	e := &coverEntry{ready: make(chan struct{})}
	r.entries[query] = e
	r.mu.Unlock()

	pic := r.fetch(ctx, query)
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

func (r *coverResolver) fetch(ctx context.Context, query string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.endpoint+"?"+query, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Referer", "https://www.bilibili.com")
	resp, err := r.client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	const maxBody = 256 << 10
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	var view struct {
		Code int
		Data struct{ Pic string }
	}
	if err != nil || len(body) > maxBody || json.Unmarshal(body, &view) != nil || view.Code != 0 {
		return ""
	}
	return qq.NormalizeVideoPic(view.Data.Pic)
}
