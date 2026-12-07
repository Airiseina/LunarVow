package model

import (
	"context"
	"lunarvow/internal/task"
	"slices"
	"testing"
)

func TestSurfQueriesAcceptObjectsArraysAndLines(t *testing.T) {
	for _, raw := range []string{`{"queries":["最近新番","爵士新专辑"]}`, `["最近新番","爵士新专辑"]`, "```json\n[\"最近新番\",\"爵士新专辑\"]\n```", "- 最近新番\n2. 爵士新专辑\n第三个应忽略"} {
		queries, err := parseSurfQueries(raw)
		if err != nil || !slices.Equal(queries, []string{"最近新番", "爵士新专辑"}) {
			t.Fatal(queries, err)
		}
	}
	for _, raw := range []string{"", `{"queries":false}`, `{"queries":[]}`, `["broken"`} {
		if _, err := parseSurfQueries(raw); err == nil {
			t.Fatal(raw)
		}
	}
}
func TestSurfQueriesBudgetIsEightHundred(t *testing.T) {
	g := New(&independentCriticLedger{}, rsiAdapter(func(_ context.Context, _ Target, _ []Message, tokens int) (Result, error) {
		if tokens != 800 {
			t.Fatal(tokens)
		}
		return Result{Text: `["新番资讯"]`}, nil
	}), Uniform(Target{Provider: "fixture", Model: "summary"}), map[string]bool{"fixture": true})
	if q, err := g.SurfQueries(t.Context(), task.SurfContext{}); err != nil || len(q) != 1 {
		t.Fatal(q, err)
	}
}
