package model

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestRouterTargetAndGatewayLane(t *testing.T) {
	b := Uniform(Target{Provider: "fixture", Model: "summary"})
	delete(b, "router")
	started := make(chan string, 6)
	release := make(chan struct{})
	g := New(&independentCriticLedger{}, rsiAdapter(func(ctx context.Context, target Target, _ []Message, _ int) (Result, error) {
		started <- target.Model
		select {
		case <-release:
			return Result{Text: "ok"}, nil
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}), b, map[string]bool{"fixture": true})
	if !g.ValidateContext(t.Context(), b) || RouterTarget(b) != b["summary"] {
		t.Fatal("missing router")
	}
	b["router"] = Target{Provider: "disabled"}
	if !g.ValidateContext(t.Context(), b) || RouterTarget(b) != b["summary"] {
		t.Fatal("disabled router")
	}
	b["router"] = Target{Provider: "fixture", Model: "fast"}
	if !g.ValidateContext(t.Context(), b) || RouterTarget(b) != b["router"] {
		t.Fatal("independent router")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	defer close(release)
	call := func(lane, name string) {
		wg.Go(func() {
			_, _ = g.generate(ctx, Call{Lane: lane, Role: "chat", Target: Target{Provider: "fixture", Model: name}}, nil, 8, 1, time.Second, nil)
		})
	}
	for range 4 {
		call("gateway_dm", "dm")
	}
	for range 3 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("lane stalled")
		}
	}
	for range 2 {
		call("", "qq")
	}
	for range 2 {
		select {
		case name := <-started:
			if name != "qq" {
				t.Fatal("gateway exceeded lane")
			}
		case <-ctx.Done():
			t.Fatal("QQ starved")
		}
	}
}
