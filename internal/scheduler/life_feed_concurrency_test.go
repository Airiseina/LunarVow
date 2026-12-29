package scheduler

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"lunarvow/internal/store"
)

type feedQueue struct {
	mu           sync.Mutex
	left         int
	claimed      map[int64]bool
	finished     map[int64]bool
	done         chan struct{}
	active, peak int
}

func (q *feedQueue) ClaimLifeFeed(context.Context) (store.LifeFeed, bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.left == 0 {
		return store.LifeFeed{}, false, nil
	}
	id := int64(q.left)
	q.left--
	q.claimed[id] = true
	return store.LifeFeed{ID: id, Attempts: 1, Title: "public"}, true, nil
}
func (*feedQueue) RecentSelfTitles(context.Context) ([]string, error) { return nil, nil }
func (*feedQueue) CleanupLifeFeeds(context.Context) error             { return nil }
func (q *feedQueue) FinishLifeFeed(_ context.Context, f store.LifeFeed, _ store.LifeFeedResult, _ error) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.finished[f.ID] || !q.claimed[f.ID] {
		panic("duplicate or unclaimed completion")
	}
	q.finished[f.ID] = true
	if len(q.finished) == 13 {
		close(q.done)
	}
	return nil
}
func TestRunLifeFeedConcurrentlyDrainsPersistentQueue(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	q := &feedQueue{left: 13, claimed: map[int64]bool{}, finished: map[int64]bool{}, done: make(chan struct{})}
	started := make(chan struct{}, 5)
	release := make(chan struct{})
	summarize := func(c context.Context, _ string, _ []string) (string, error) {
		q.mu.Lock()
		q.active++
		if q.active > q.peak {
			q.peak = q.active
		}
		q.mu.Unlock()
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-c.Done():
			return "", c.Err()
		}
		q.mu.Lock()
		q.active--
		q.mu.Unlock()
		return `{"interest_score":7,"summary":"public"}`, nil
	}
	stopped := make(chan struct{})
	go func() {
		RunLifeFeedConcurrent(ctx, q, summarize, slog.New(slog.NewTextHandler(io.Discard, nil)), 5)
		close(stopped)
	}()
	for range 5 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("did not reach five parallel consumers")
		}
	}
	close(release)
	select {
	case <-q.done:
	case <-ctx.Done():
		t.Fatal("did not drain backlog in one wake")
	}
	cancel()
	<-stopped
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.peak != 5 || len(q.finished) != 13 || q.left != 0 {
		t.Fatal(q.peak, len(q.finished), q.left)
	}
}
