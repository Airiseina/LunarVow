package model

import (
	"context"
	"strings"
	"testing"
)

func TestLifeFeedSummaryUsesBoundVisionAndPersona(t *testing.T) {
	calls := []string{}
	bindings := Uniform(Target{Provider: "fixture", Model: "summary"})
	bindings["vision"] = Target{Provider: "fixture", Model: "vision"}
	g := New(&independentCriticLedger{}, rsiAdapter(func(ctx context.Context, target Target, msg []Message, _ int) (Result, error) {
		calls = append(calls, target.Model)
		if target.Model == "vision" {
			if len(msg[1].Images) != 1 {
				t.Fatal(msg)
			}
			return Result{Text: "画面描述"}, nil
		}
		if !strings.Contains(msg[1].Text, "画面描述") {
			t.Fatal(msg)
		}
		return Result{Text: `{"interest_score":8}`}, nil
	}), bindings, map[string]bool{"fixture": true})
	out, e := g.SummarizeLifeFeed(t.Context(), "公开素材", []string{"https://example.com/image.gif"})
	if e != nil || !strings.Contains(out, "interest_score") || len(calls) != 2 {
		t.Fatal(out, calls, e)
	}
}

func TestVideoLifeFeedNoVision(t *testing.T) {
	vision := 0
	b := Uniform(Target{Provider: "fixture", Model: "summary"})
	b["vision"] = Target{Provider: "fixture", Model: "vision"}
	g := New(&independentCriticLedger{}, rsiAdapter(func(_ context.Context, target Target, m []Message, _ int) (Result, error) {
		if target.Model == "vision" || len(m[1].Images) > 0 {
			vision++
		}
		return Result{Text: `{"interest_score":8}`}, nil
	}), b, map[string]bool{"fixture": true})
	_, err := g.SummarizeLifeFeed(t.Context(), `{"kind":"video","title":"clip"}`, []string{"https://example.org/cover"})
	if err != nil || vision != 0 {
		t.Fatal(err, vision)
	}
}
