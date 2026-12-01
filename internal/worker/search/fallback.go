package search

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"lunarvow/internal/task"
)

type Fallback struct {
	Brave    *Brave
	OpenSERP *OpenSERP
}

func (f *Fallback) Configured() bool { return f != nil && (f.Brave != nil || f.OpenSERP != nil) }
func (f *Fallback) Search(ctx context.Context, query string) ([]task.Hit, error) {
	var primaryErr error
	if f.Brave != nil {
		hits, err := f.Brave.Search(ctx, query)
		valid := task.ValidHits(hits)
		if err == nil && len(valid) > 0 {
			return valid, nil
		}
		primaryErr = err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if f.OpenSERP != nil {
		if f.Brave != nil {
			slog.InfoContext(ctx, "主搜索引擎 Brave 不可用或无结果，自动降级至 OpenSERP", "reason", primaryErr)
		} else {
			slog.InfoContext(ctx, "使用 OpenSERP 执行联网搜索")
		}
		hits, err := f.OpenSERP.Search(ctx, query)
		if err != nil {
			return nil, errors.Join(primaryErr, err)
		}
		return task.ValidHits(hits), nil
	}
	return nil, primaryErr
}

type ProbeResult struct {
	Source     string `json:"source"`
	State      string `json:"state"`
	Hits       int    `json:"hits"`
	DurationMS int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
}

func (f *Fallback) Probe(ctx context.Context) []ProbeResult {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	results := []ProbeResult{{Source: "Brave", State: "disabled"}, {Source: "OpenSERP", State: "disabled"}}
	var sources [2]task.Lookup
	if f != nil {
		if f.Brave != nil {
			sources[0] = f.Brave
		}
		if f.OpenSERP != nil {
			sources[1] = f.OpenSERP
		}
	}
	var wg sync.WaitGroup
	for i, source := range sources {
		if source == nil {
			continue
		}
		wg.Add(1)
		go func(i int, source task.Lookup) {
			defer wg.Done()
			started := time.Now()
			hits, err := source.Search(ctx, "golang")
			results[i].Hits = len(task.ValidHits(hits))
			results[i].DurationMS = time.Since(started).Milliseconds()
			results[i].State = "ok"
			if err != nil {
				results[i].State = "error"
				results[i].Error = err.Error()
			} else if results[i].Hits == 0 {
				results[i].State = "empty"
			}
		}(i, source)
	}
	wg.Wait()
	return results
}
