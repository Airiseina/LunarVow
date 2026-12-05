package scheduler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lunarvow/internal/store"
)

func TestSlowSummaryDoesNotBlockOtherTriggerKinds(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	started, dmFinished := make(chan struct{}), make(chan struct{})
	done := make(chan struct{}, 2)
	var claimedSummary, claimedDM atomic.Bool
	claim := func(_ context.Context, kind string) (*store.AdminTrigger, error) {
		claimed := &claimedSummary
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
		if t.Kind == "memory" {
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
		consumeAdminTriggerKind(ctx, "memory", time.Millisecond, 500*time.Millisecond, claim, work, finish, log)
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("memory did not start")
	}
	go func() {
		defer func() { done <- struct{}{} }()
		consumeAdminTriggerKind(ctx, "dm", time.Millisecond, 500*time.Millisecond, claim, work, finish, log)
	}()
	select {
	case <-dmFinished:
	case <-ctx.Done():
		t.Fatal("memory blocked DM")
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

type manualMemoryFunc func(context.Context, time.Time, ...bool) (bool, error)

func (f manualMemoryFunc) RunMemoryBatch(ctx context.Context, now time.Time, manual ...bool) (bool, error) {
	return f(ctx, now, manual...)
}

func TestManualMemoryDrainsSlicesAndStopsOnErrorOrLimit(t *testing.T) {
	failure := errors.New("graph failed")
	for _, tc := range []struct {
		name                                string
		slices, failAt, cancelAt, wantCalls int
		wantResult                          string
		wantErr                             error
	}{
		{name: "six scopes with three stages", slices: 18, wantCalls: 19, wantResult: "共推进 18 个阶段切片"},
		{name: "empty", wantCalls: 1, wantResult: "当前暂无待整理的记忆切片。"},
		{name: "failure after progress", slices: 8, failAt: 4, wantCalls: 4, wantResult: "已推进 3 个阶段切片", wantErr: failure},
		{name: "immediate failure", slices: 8, failAt: 1, wantCalls: 1, wantResult: "已推进 0 个阶段切片", wantErr: failure},
		{name: "upper bound", slices: 100, wantCalls: 24, wantResult: "已达到单次上限"},
		{name: "context canceled", slices: 8, cancelAt: 2, wantCalls: 2, wantResult: "已推进 2 个阶段切片", wantErr: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work, cancel := context.WithCancel(t.Context())
			defer cancel()
			now := time.Now()
			calls := 0
			ledger := manualMemoryFunc(func(ctx context.Context, stamp time.Time, manual ...bool) (bool, error) {
				calls++
				if ctx != work || stamp != now || len(manual) != 1 || !manual[0] {
					t.Fatal("lost manual flag or task context")
				}
				if calls == tc.failAt {
					return false, failure
				}
				if calls == tc.cancelAt {
					cancel()
				}
				return calls <= tc.slices, nil
			})
			result, progress, err := runManualMemory(work, ledger, now)
			if calls != tc.wantCalls || !strings.Contains(result, tc.wantResult) || !errors.Is(err, tc.wantErr) {
				t.Fatal(result, progress, err, calls)
			}
			if progress != (tc.slices > 0 && tc.failAt != 1) {
				t.Fatal("wrong progress", progress)
			}
			if err != nil && !strings.Contains(result, "请查看链路日志") {
				t.Fatal("missing failure explanation", result)
			}
		})
	}
}

func TestManualMemoryDoesNotRunAfterCancellation(t *testing.T) {
	work, cancel := context.WithCancel(t.Context())
	cancel()
	result, progress, err := runManualMemory(work, manualMemoryFunc(func(context.Context, time.Time, ...bool) (bool, error) {
		t.Fatal("ran after cancellation")
		return false, nil
	}), time.Now())
	if progress || !errors.Is(err, context.Canceled) || !strings.Contains(result, "0 个阶段切片") {
		t.Fatal(result, progress, err)
	}
}
