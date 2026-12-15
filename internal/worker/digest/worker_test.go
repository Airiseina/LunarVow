package digest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func eventually(t *testing.T, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatal("condition timed out")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestFIFOBackpressureCancellationAndGracefulDrain(t *testing.T) {
	w, _ := New(1, 3)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	release := make(chan struct{})
	started := make(chan struct{})
	results := make(chan string, 4)
	go func() {
		out, _ := w.Submit(ctx, func(context.Context) (string, error) { close(started); <-release; return "0", nil })
		results <- out
	}()
	<-started
	for i := 1; i <= 3; i++ {
		go func() {
			out, err := w.Submit(ctx, func(context.Context) (string, error) { return fmt.Sprint(i), nil })
			if err != nil {
				results <- err.Error()
			} else {
				results <- out
			}
		}()
		eventually(t, func() bool { return len(w.jobs) == i })
	}
	blocked, cancelBlocked := context.WithCancel(ctx)
	ended := make(chan error, 1)
	go func() {
		_, err := w.Submit(blocked, func(context.Context) (string, error) { t.Error("cancelled job executed"); return "", nil })
		ended <- err
	}()
	select {
	case err := <-ended:
		t.Fatal("full queue dropped request", err)
	case <-time.After(20 * time.Millisecond):
	}
	cancelBlocked()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	shutdown := make(chan error, 1)
	go func() { shutdown <- w.Shutdown(ctx) }()
	eventually(t, func() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.closed })
	close(release)
	if err := <-shutdown; err != nil {
		t.Fatal(err)
	}
	// Execution order is FIFO; return goroutines can be scheduled in any order.
	seen := map[string]bool{}
	for range 4 {
		seen[<-results] = true
	}
	for i := range 4 {
		if !seen[fmt.Sprint(i)] {
			t.Fatal("lost job", i, seen)
		}
	}
	if _, err := w.Submit(ctx, nil); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}

func TestQueuedExecutionOrderAndFiveWorkers(t *testing.T) {
	w, _ := New(1, 10)
	release := make(chan struct{})
	started := make(chan struct{})
	var order []int
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _ = w.Submit(t.Context(), func(context.Context) (string, error) { close(started); <-release; return "", nil })
	})
	<-started
	for i := range 10 {
		wg.Go(func() {
			_, _ = w.Submit(t.Context(), func(context.Context) (string, error) { order = append(order, i); return "", nil })
		})
		eventually(t, func() bool { return len(w.jobs) == i+1 })
	}
	close(release)
	wg.Wait()
	if err := w.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	for i, v := range order {
		if i != v {
			t.Fatal(order)
		}
	}
	w, _ = New(0, 4)
	var active, peak atomic.Int32
	gate := make(chan struct{})
	allStarted := make(chan struct{}, 5)
	for range 14 {
		wg.Go(func() {
			_, err := w.Submit(t.Context(), func(context.Context) (string, error) {
				n := active.Add(1)
				for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
				}
				allStarted <- struct{}{}
				<-gate
				active.Add(-1)
				return "ok", nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	for range 5 {
		<-allStarted
	}
	if active.Load() != 5 {
		t.Fatal(active.Load())
	}
	close(gate)
	// Continue draining start notifications for all queued jobs.
	for range 9 {
		<-allStarted
	}
	wg.Wait()
	if peak.Load() != 5 {
		t.Fatal(peak.Load())
	}
	if err := w.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestShutdownDeadlineCancelsRunningAndQueuedWork(t *testing.T) {
	w, _ := New(1, 1)
	started := make(chan struct{})
	done := make(chan error, 2)
	go func() {
		_, err := w.Submit(t.Context(), func(ctx context.Context) (string, error) { close(started); <-ctx.Done(); return "", ctx.Err() })
		done <- err
	}()
	<-started
	go func() {
		_, err := w.Submit(t.Context(), func(context.Context) (string, error) { t.Error("shutdown job ran"); return "", nil })
		done <- err
	}()
	eventually(t, func() bool { return len(w.jobs) == 1 })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := w.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	if err := w.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
}
