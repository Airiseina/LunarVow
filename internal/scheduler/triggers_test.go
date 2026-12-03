package scheduler

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"lunarvow/internal/store"
)

func TestSlowBriefingDoesNotBlockOtherTriggerKinds(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	started, dmFinished := make(chan struct{}), make(chan struct{})
	done := make(chan struct{}, 2)
	var claimedBriefing, claimedDM atomic.Bool
	claim := func(_ context.Context, kind string) (*store.AdminTrigger, error) {
		claimed := &claimedBriefing
		id := int64(1)
		if kind == "dm" {
			claimed = &claimedDM
			id = 2
		}
		if claimed.Swap(true) {
			return nil, nil
		}
		return &store.AdminTrigger{ID: id, Fence: 7, Kind: kind}, nil
	}
	work := func(c context.Context, t *store.AdminTrigger) (string, bool, error) {
		if t.Kind == "briefing" {
			close(started)
			<-c.Done()
			return "", false, c.Err()
		}
		return "DM完成", true, nil
	}
	finish := func(c context.Context, job *store.AdminTrigger, _ string, failed bool) error {
		if c.Err() != nil || job.Fence != 7 {
			t.Error("finish lost its independent context or fence")
		}
		if job.Kind == "dm" {
			if failed {
				t.Error("DM failed")
			}
			close(dmFinished)
		}
		return nil
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	go func() {
		defer func() { done <- struct{}{} }()
		consumeAdminTriggerKind(ctx, "briefing", time.Millisecond, 500*time.Millisecond, claim, work, finish, log)
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("briefing did not start")
	}
	go func() {
		defer func() { done <- struct{}{} }()
		consumeAdminTriggerKind(ctx, "dm", time.Millisecond, 500*time.Millisecond, claim, work, finish, log)
	}()
	select {
	case <-dmFinished:
	case <-ctx.Done():
		t.Fatal("briefing blocked DM")
	}
	cancel()
	<-done
	<-done
}

func TestTriggerDeadlineStillFinishesWithFence(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	var claimed atomic.Bool
	finished := make(chan bool, 1)
	claim := func(context.Context, string) (*store.AdminTrigger, error) {
		if claimed.Swap(true) {
			return nil, nil
		}
		return &store.AdminTrigger{ID: 1, Fence: 3}, nil
	}
	work := func(c context.Context, _ *store.AdminTrigger) (string, bool, error) {
		<-c.Done()
		return "", false, c.Err()
	}
	finish := func(c context.Context, job *store.AdminTrigger, result string, failed bool) error {
		if c.Err() != nil || job.Fence != 3 || result == "" {
			t.Error("invalid finish")
		}
		finished <- failed
		cancel()
		return nil
	}
	consumeAdminTriggerKind(ctx, "memory", time.Millisecond, 5*time.Millisecond, claim, work, finish, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if !<-finished {
		t.Fatal("deadline marked successful")
	}
}
