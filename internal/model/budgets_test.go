package model

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"lunarvow/internal/memory"
	"lunarvow/internal/rsi"
)

func TestGatewayBudgetsReachAdapterAndPreserveTimeouts(t *testing.T) {
	for _, tc := range []struct {
		name        string
		input, want Budgets
	}{
		{"zero", Budgets{}, Budgets{ChatMaxTokens: 2048, MemoryExtractMaxTokens: 2048, MemoryTransformMaxTokens: 4096, MemoryTransformTimeout: 45 * time.Second, RouteMaxTokens: 1024}},
		{"partial", Budgets{ChatMaxTokens: 512, MemoryTransformTimeout: 7 * time.Second}, Budgets{ChatMaxTokens: 512, MemoryExtractMaxTokens: 2048, MemoryTransformMaxTokens: 4096, MemoryTransformTimeout: 7 * time.Second, RouteMaxTokens: 1024}},
		{"custom", Budgets{ChatMaxTokens: 3072, MemoryExtractMaxTokens: 4096, MemoryTransformMaxTokens: 8192, MemoryTransformTimeout: 60 * time.Second, RouteMaxTokens: 2048}, Budgets{ChatMaxTokens: 3072, MemoryExtractMaxTokens: 4096, MemoryTransformMaxTokens: 8192, MemoryTransformTimeout: 60 * time.Second, RouteMaxTokens: 2048}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, operation := range []struct {
				name, reply string
				max         int
				timeout     time.Duration
				call        func(*Gateway) error
			}{
				{"chat", strings.Repeat("聊", 600), tc.want.ChatMaxTokens, 18 * time.Second, func(g *Gateway) error {
					text, err := g.Chat(t.Context(), "", nil, nil)
					if len(text) > 1200 || !utf8.ValidString(text) {
						t.Fatal("chat output truncation changed")
					}
					return err
				}},
				{"extract", `{"action":"none"}`, tc.want.MemoryExtractMaxTokens, tc.want.MemoryTransformTimeout, func(g *Gateway) error {
					_, err := g.AnalyzeMemory(t.Context(), "", memory.Input{Text: "我现在住深圳"}, nil)
					return err
				}},
				{"transform", strings.Repeat("忆", 3000), tc.want.MemoryTransformMaxTokens, tc.want.MemoryTransformTimeout, func(g *Gateway) error {
					text, err := g.TransformMemory(t.Context(), "summary", "已授权事实", func(context.Context) bool { return true })
					if len(text) > 8192 || !utf8.ValidString(text) {
						t.Fatal("transform output truncation changed")
					}
					return err
				}},
				{"route", `{"kind":"chat"}`, tc.want.RouteMaxTokens, 12 * time.Second, func(g *Gateway) error { _, err := g.Route(t.Context(), "", "你好", nil); return err }},
			} {
				t.Run(operation.name, func(t *testing.T) {
					called := false
					g := New(&roleLedger{}, rsiAdapter(func(ctx context.Context, _ Target, _ []Message, max int) (Result, error) {
						called = true
						deadline, ok := ctx.Deadline()
						remaining := time.Until(deadline)
						if max != operation.max || !ok || remaining > operation.timeout || remaining < operation.timeout-2*time.Second {
							t.Fatalf("budget/deadline: max=%d remaining=%v", max, remaining)
						}
						return Result{Text: operation.reply}, nil
					}), Uniform(Target{Provider: "test", Model: "fixture"}), map[string]bool{"test": true})
					g.Budgets = tc.input
					if err := operation.call(g); err != nil || !called {
						t.Fatal("gateway operation failed", err)
					}
				})
			}
		})
	}
}

func TestMemoryAndCriticConcurrencySlots(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	memStarted := make(chan struct{}, 3)
	criticStarted := make(chan struct{}, 3)
	chatStarted := make(chan struct{}, 2)
	release := make(chan struct{})
	defer close(release)
	b := Uniform(Target{"fixture", "chat", ""})
	b["critic"] = Target{"fixture", "critic", ""}
	b["summary"] = Target{"fixture", "summary", ""}
	g := New(&independentCriticLedger{}, rsiAdapter(func(ctx context.Context, target Target, _ []Message, _ int) (Result, error) {
		switch target.Model {
		case "summary":
			memStarted <- struct{}{}
		case "critic":
			criticStarted <- struct{}{}
		default:
			chatStarted <- struct{}{}
		}
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-release:
		}
		if target.Model == "critic" {
			return Result{Text: `{"naturalness":4,"social_timing":4,"grounding":4,"rhythm":4,"verdict":"good","scope":"none"}`}, nil
		}
		return Result{Text: "ok"}, nil
	}), b, map[string]bool{"fixture": true})
	for range 3 {
		go func() { _, _ = g.TransformMemory(ctx, "summary", "input", func(context.Context) bool { return true }) }()
		go func() { _, _ = g.EvaluateReply(ctx, "event", rsi.Input{}, nil) }()
	}
	for range 2 {
		go func() { _, _ = g.Chat(ctx, "", nil, nil) }()
	}
	for range 3 {
		select {
		case <-memStarted:
		case <-ctx.Done():
			t.Fatal("memorySlots did not reach 3 concurrent calls")
		}
		select {
		case <-criticStarted:
		case <-ctx.Done():
			t.Fatal("criticSlots did not reach 3 concurrent calls")
		}
	}
	for range 2 {
		select {
		case <-chatStarted:
		case <-ctx.Done():
			t.Fatal("memory or critic blocked chat slots")
		}
	}
}
