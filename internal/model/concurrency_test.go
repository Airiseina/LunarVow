package model

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestIndependentFiveCallRolePoolsAndProbe(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan string, 64)
	release := make(chan struct{})
	g := New(&independentCriticLedger{}, rsiAdapter(func(ctx context.Context, target Target, _ []Message, _ int) (Result, error) {
		started <- target.Model
		select {
		case <-release:
			return Result{Text: "ok"}, nil
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}), nil, map[string]bool{"fixture": true})
	var wg sync.WaitGroup
	for _, role := range Roles {
		for range 5 {
			wg.Go(func() {
				_, _ = g.generate(ctx, Call{Role: role, Target: Target{Provider: "fixture", Model: role}}, nil, 8, 1, time.Second, nil)
			})
		}
	}
	counts := map[string]int{}
	for range len(Roles) * 5 {
		select {
		case role := <-started:
			counts[role]++
		case <-ctx.Done():
			t.Fatal("roles blocked one another", counts)
		}
	}
	queued := make(chan error, 1)
	go func() {
		_, err := g.generate(ctx, Call{Role: "digest", Target: Target{Provider: "fixture", Model: "sixth"}}, nil, 8, 1, time.Second, nil)
		queued <- err
	}()
	select {
	case role := <-started:
		t.Fatal("role exceeded five", role)
	case <-time.After(30 * time.Millisecond):
	}
	probe := make(chan error, 1)
	go func() {
		_, err := g.ProbeDetailed(ctx, Revision{}, Target{Provider: "fixture", Model: "probe"}, "digest")
		probe <- err
	}()
	select {
	case role := <-started:
		if role != "probe" {
			t.Fatal(role)
		}
	case <-ctx.Done():
		t.Fatal("probe blocked by business slots")
	}
	close(release)
	wg.Wait()
	if err := <-queued; err != nil {
		t.Fatal("queued call lost", err)
	}
	if err := <-probe; err != nil {
		t.Fatal(err)
	}
}

func TestDigestBindingsAndBothQueuedEntryPoints(t *testing.T) {
	for _, binding := range []Target{{}, {Provider: "disabled"}, {Provider: "other", Model: "parser"}} {
		t.Run(binding.Provider, func(t *testing.T) {
			b := Uniform(Target{Provider: "fixture", Model: "summary"})
			if binding != (Target{}) {
				b["digest"] = binding
			}
			l := &roleLedger{revision: Revision{ID: 9, Bindings: b}}
			g := New(l, rsiAdapter(func(_ context.Context, target Target, _ []Message, _ int) (Result, error) {
				want := b["summary"]
				if binding.Model != "" {
					want = binding
				}
				if target != want {
					t.Error("wrong digest binding", target, want)
				}
				return Result{Text: `{"interest_score":7}`}, nil
			}), b, map[string]bool{"fixture": true, "other": true})
			if !OptionalRole("digest") || !g.ValidateContext(t.Context(), b) {
				t.Fatal("legacy or optional binding rejected")
			}
			if _, err := g.DigestPlugin(t.Context(), PluginDigestRequest{User: "public"}); err != nil {
				t.Fatal(err)
			}
			if _, err := g.SummarizeLifeFeed(t.Context(), "public", nil); err != nil {
				t.Fatal(err)
			}
			for _, c := range l.calls {
				if c.Role != "digest" {
					t.Fatal("not using digest pool", c)
				}
			}
			if len(l.calls) != 2 {
				t.Fatal(l.calls)
			}
			if err := g.Shutdown(t.Context()); err != nil {
				t.Fatal(err)
			}
			if _, err := g.SummarizeLifeFeed(t.Context(), "public", nil); err == nil {
				t.Fatal("entry point bypasses closed queue")
			}
			if _, err := g.DigestPlugin(t.Context(), PluginDigestRequest{User: "public"}); err == nil {
				t.Fatal("plugin bypasses closed queue")
			}
		})
	}
}

func TestRoleConcurrencyOptionsAndCancelledWait(t *testing.T) {
	for _, n := range []int{-1, 33} {
		if _, err := NewWithOptions(nil, nil, nil, nil, Options{RoleConcurrency: n}); err == nil {
			t.Fatal("invalid limit", n)
		}
	}
	g, err := NewWithOptions(nil, nil, nil, map[string]bool{"fixture": true}, Options{RoleConcurrency: 2})
	if err != nil || g.RoleConcurrency() != 2 {
		t.Fatal(err)
	}
	for range 2 {
		g.roleSlots["digest"] <- struct{}{}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = g.generate(ctx, Call{Role: "digest", Target: Target{Provider: "fixture"}}, nil, 1, 1, time.Second, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDigestEntryPointsShareWorkerAndCancelBeforeModelCall(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	l := &independentCriticLedger{}
	g, err := NewWithOptions(l, rsiAdapter(func(context.Context, Target, []Message, int) (Result, error) {
		t.Error("cancelled queued task reached the model")
		return Result{Text: `{}`}, nil
	}), Uniform(Target{Provider: "fixture", Model: "summary"}), map[string]bool{"fixture": true}, Options{RoleConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		_, _ = g.SubmitDigest(ctx, func(context.Context) (string, error) { close(started); <-release; return "", nil })
		close(done)
	}()
	<-started
	var callers sync.WaitGroup
	for _, run := range []func(context.Context) (string, error){
		func(c context.Context) (string, error) {
			r, err := g.DigestPlugin(c, PluginDigestRequest{User: "public"})
			return r.Text, err
		},
		func(c context.Context) (string, error) { return g.SummarizeLifeFeed(c, "public", nil) },
	} {
		callers.Go(func() {
			call, stop := context.WithTimeout(ctx, 30*time.Millisecond)
			defer stop()
			if _, err := run(call); !errors.Is(err, context.DeadlineExceeded) {
				t.Error("entry point bypassed shared worker", err)
			}
		})
	}
	callers.Wait()
	close(release)
	<-done
	if err := g.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if l.next.Load() != 0 {
		t.Fatal("cancelled queued requests were charged")
	}
}

func TestOldDigestRevisionFollowsItsOwnSummaryBinding(t *testing.T) {
	old := Uniform(Target{Provider: "fixture", Model: "old-summary"})
	defaults := Uniform(Target{Provider: "fixture", Model: "default-summary"})
	defaults["digest"] = Target{Provider: "other", Model: "default-parser"}
	g := New(&roleLedger{revision: Revision{ID: 9, Bindings: old}}, nil, defaults, nil)
	r, err := g.Active(t.Context())
	if err != nil || DigestTarget(r.Bindings) != old["summary"] {
		t.Fatal(r, err)
	}
	if _, ok := old["digest"]; ok {
		t.Fatal("mutated old revision")
	}
}
