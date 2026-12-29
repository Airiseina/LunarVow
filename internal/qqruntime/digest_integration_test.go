//go:build integration

package qqruntime_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"lunarvow/internal/scheduler"
	"lunarvow/internal/store"
)

func TestDigestLifeFeedConcurrentClaimsDrainAndLeaseSafety(t *testing.T) {
	f := phaseOneDB(t, "29101")
	f.sql(`DELETE FROM bot_life_feeds WHERE source_id=$1`, f.s.SourceID)
	f.sql(`UPDATE life_feed_config SET enabled=true,hourly_summary_limit=100,summary_hour=date_trunc('hour',now()),summary_count=0`)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = f.pool.Exec(cleanup, `UPDATE life_feed_config SET hourly_summary_limit=20,summary_count=0`)
	})
	repo := store.ExternalPlugins{Pool: f.pool, SourceID: f.s.SourceID}
	for i := range 13 {
		f.sql(`INSERT INTO bot_life_feeds(source_id,origin,idempotency_key,kind,title,raw_text) VALUES($1,'surf',$2,'article','public','public text')`, f.s.SourceID, fmt.Sprint(i))
	}
	claims := make(chan store.LifeFeed, 5)
	errs := make(chan error, 5)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			v, ok, err := repo.ClaimLifeFeed(f.ctx)
			if err != nil {
				errs <- err
				return
			}
			if !ok {
				errs <- fmt.Errorf("claim blocked by other active leases")
				return
			}
			claims <- v
		})
	}
	wg.Wait()
	close(claims)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	seen := map[int64]bool{}
	var stale store.LifeFeed
	for v := range claims {
		if seen[v.ID] {
			t.Fatal("duplicate claim", v.ID)
		}
		seen[v.ID] = true
		stale = v
	}
	if len(seen) != 5 {
		t.Fatal(seen)
	}
	f.sql(`UPDATE bot_life_feeds SET lease_until=now()-interval '1 second' WHERE id=$1`, stale.ID)
	reclaimed, ok, err := repo.ClaimLifeFeed(f.ctx)
	if err != nil || !ok || reclaimed.ID != stale.ID || reclaimed.Attempts != stale.Attempts+1 {
		t.Fatal("expired lease recovery", reclaimed, err)
	}
	if err = repo.FinishLifeFeed(f.ctx, stale, store.LifeFeedResult{InterestScore: 7, Summary: "stale"}, nil); err != nil {
		t.Fatal(err)
	}
	if n := f.n(`SELECT count(*) FROM bot_life_feeds WHERE id=$1 AND state='summarizing' AND summary=''`, stale.ID); n != 1 {
		t.Fatal("stale lease overwrote newer owner")
	}
	// Put remaining claimed rows back through normal lease recovery, then prove
	// one scheduler wake processes the entire persisted backlog at five-way concurrency.
	f.sql(`UPDATE bot_life_feeds SET lease_until=now()-interval '1 second' WHERE source_id=$1 AND state='summarizing'`, f.s.SourceID)
	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	started := make(chan struct{}, 5)
	gate := make(chan struct{})
	done := make(chan struct{})
	go func() {
		scheduler.RunLifeFeedConcurrent(ctx, repo, func(c context.Context, _ string, _ []string) (string, error) {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-gate:
			case <-c.Done():
				return "", c.Err()
			}
			return `{"interest_score":7,"summary":"fresh"}`, nil
		}, slog.New(slog.NewTextHandler(io.Discard, nil)), 5)
		close(done)
	}()
	for range 5 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("five workers not active")
		}
	}
	close(gate)
	for f.n(`SELECT count(*) FROM bot_life_feeds WHERE source_id=$1 AND state='ready'`, f.s.SourceID) != 13 {
		if ctx.Err() != nil {
			t.Fatal("backlog did not drain", ctx.Err())
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
}
