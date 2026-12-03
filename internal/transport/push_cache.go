package transport

import (
	"context"
	"sync"
	"time"

	"lunarvow/internal/qq"
)

type forwardEntry struct {
	done    chan struct{}
	result  qq.ForwardResult
	expires time.Time
}

type forwardCache struct {
	sync.Mutex
	entries map[string]*forwardEntry
}

func (c *forwardCache) send(ctx context.Context, r qq.ForwardRequest, send func(context.Context, qq.ForwardRequest) qq.ForwardResult) qq.ForwardResult {
	if r.IdempotencyKey == "" {
		return send(ctx, r)
	}
	c.Lock()
	if c.entries == nil {
		c.entries = make(map[string]*forwardEntry)
	}
	for key, entry := range c.entries {
		if !entry.expires.IsZero() && time.Now().After(entry.expires) {
			delete(c.entries, key)
		}
	}
	entry := c.entries[r.IdempotencyKey]
	if entry == nil {
		entry = &forwardEntry{done: make(chan struct{})}
		c.entries[r.IdempotencyKey] = entry
		// A caller disconnecting does not cancel a send already submitted to QQ.
		go func() {
			work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
			defer cancel()
			result := send(work, r)
			c.Lock()
			entry.result = result
			entry.expires = time.Now().Add(10 * time.Minute)
			if result.State == "not_sent" && result.Code == "not_submitted" {
				delete(c.entries, r.IdempotencyKey)
			}
			close(entry.done)
			c.Unlock()
		}()
	}
	c.Unlock()
	select {
	case <-entry.done:
		return entry.result
	case <-ctx.Done():
		return qq.ForwardResult{State: "unknown", Code: "receipt_not_observed"}
	}
}
