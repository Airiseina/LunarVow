package model

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"lunarvow/internal/memory"
)

func TestGatewayBudgetsReachAdapterAndPreserveTimeouts(t *testing.T) {
	for _, tc := range []struct {
		name        string
		input, want Budgets
	}{
		{"zero", Budgets{}, Budgets{ChatMaxTokens: 2048, MemoryExtractMaxTokens: 2048, MemoryTransformMaxTokens: 4096, MemoryTransformTimeout: 20 * time.Second, RouteMaxTokens: 1024}},
		{"partial", Budgets{ChatMaxTokens: 512, MemoryTransformTimeout: 7 * time.Second}, Budgets{ChatMaxTokens: 512, MemoryExtractMaxTokens: 2048, MemoryTransformMaxTokens: 4096, MemoryTransformTimeout: 7 * time.Second, RouteMaxTokens: 1024}},
		{"custom", Budgets{ChatMaxTokens: 3072, MemoryExtractMaxTokens: 4096, MemoryTransformMaxTokens: 8192, MemoryTransformTimeout: 45 * time.Second, RouteMaxTokens: 2048}, Budgets{ChatMaxTokens: 3072, MemoryExtractMaxTokens: 4096, MemoryTransformMaxTokens: 8192, MemoryTransformTimeout: 45 * time.Second, RouteMaxTokens: 2048}},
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
				{"extract", `{"action":"none"}`, tc.want.MemoryExtractMaxTokens, 15 * time.Second, func(g *Gateway) error {
					_, err := g.AnalyzeMemory(t.Context(), "", memory.Input{Text: "我现在住深圳"}, nil)
					return err
				}},
				{"transform", strings.Repeat("忆", 600), tc.want.MemoryTransformMaxTokens, tc.want.MemoryTransformTimeout, func(g *Gateway) error {
					text, err := g.TransformMemory(t.Context(), "summary", "已授权事实", func(context.Context) bool { return true })
					if len(text) > 1200 {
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
