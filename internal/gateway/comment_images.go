package gateway

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"lunarvow/internal/worker/sticker"
	"lunarvow/internal/worker/surf"
)

type commentPicture struct{ url, source string }

type CommentImageCollector struct {
	queue    chan commentPicture
	mu       sync.Mutex
	recent   map[string]time.Time
	fetch    func(context.Context, string, string, int64) ([]byte, error)
	evaluate func(context.Context, []byte, string) error
}

func NewCommentImageCollector(evaluate func(context.Context, []byte, string) error) *CommentImageCollector {
	return &CommentImageCollector{queue: make(chan commentPicture, 32), recent: make(map[string]time.Time), fetch: surf.DownloadMediaWithLimit, evaluate: evaluate}
}

func (c *CommentImageCollector) Submit(bvid string, comments []Comment) {
	var ranked []Comment
	for _, v := range comments {
		if len(v.Pictures) > 0 {
			ranked = append(ranked, v)
		}
	}
	if len(ranked) == 0 {
		return
	}
	slices.SortStableFunc(ranked, func(a, b Comment) int { return cmp.Compare(b.Likes, a.Likes) })
	source := "https://www.bilibili.com/video/" + bvid
	seen := map[string]bool{}
	for _, v := range ranked {
		for _, raw := range v.Pictures {
			u := strings.TrimSpace(raw)
			if u == "" || seen[u] {
				continue
			}
			seen[u] = true
			c.enqueue(commentPicture{u, source})
			if len(seen) == 3 {
				return
			}
		}
	}
}

func (c *CommentImageCollector) enqueue(p commentPicture) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if now.Before(c.recent[p.url]) {
		return
	}
	select {
	case c.queue <- p:
		if len(c.recent) >= 512 {
			var oldest string
			for url, until := range c.recent {
				if oldest == "" || until.Before(c.recent[oldest]) {
					oldest = url
				}
			}
			delete(c.recent, oldest)
		}
		c.recent[p.url] = now.Add(30 * time.Minute)
	default:
	}
}

func (c *CommentImageCollector) Run(ctx context.Context) {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case p := <-c.queue:
			download, cancel := context.WithTimeout(ctx, 10*time.Second)
			raw, err := c.fetch(download, p.url, p.source, sticker.MaxBytes)
			cancel()
			if err != nil {
				continue
			}
			work, stop := context.WithTimeout(ctx, 2*time.Minute)
			err = c.evaluate(work, raw, p.source)
			stop()
			if err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "gateway comment image evaluation failed")
			}
		}
	}
}
