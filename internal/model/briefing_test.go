package model

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"lunarvow/internal/worker/briefing"
)

type briefingAdapter struct{ t *testing.T }

func (a briefingAdapter) Generate(_ context.Context, _ Target, in []Message, budget int) (Result, error) {
	if budget <= 900 || len(in) != 2 {
		a.t.Fatal("insufficient summary budget")
	}
	var input struct {
		MaxItems   int `json:"max_items"`
		Candidates []briefing.Candidate
	}
	if json.Unmarshal([]byte(in[1].Text), &input) != nil || input.MaxItems != 10 || len(input.Candidates) != 10 {
		a.t.Fatal("summary input")
	}
	items := []briefing.Item{}
	for _, c := range input.Candidates {
		items = append(items, briefing.Item{Topic: "热点", Title: c.Title, Summary: strings.Repeat("中文摘要", 20), Source: c.SourceName, URL: c.URL})
	}
	raw, _ := json.Marshal(map[string]any{"items": items})
	return Result{Text: string(raw)}, nil
}
func TestBriefingUsesSummaryLedgerWithoutChatTruncation(t *testing.T) {
	l := &roleLedger{}
	g := New(l, briefingAdapter{t}, Uniform(Target{Provider: "test", Model: "small"}), map[string]bool{"test": true})
	candidates := []briefing.Candidate{}
	for i := range 10 {
		candidates = append(candidates, briefing.Candidate{Title: "候选", URL: "https://example.org/" + strings.Repeat("x", i+1), Snippet: "摘录", SourceName: "RSS"})
	}
	items, e := g.SummarizeBriefing(context.Background(), candidates, 10)
	if e != nil || len(items) != 10 || len(l.calls) != 1 || l.calls[0].Role != "summary" || l.calls[0].Purpose != "briefing" {
		t.Fatal(items, l.calls, e)
	}
}
