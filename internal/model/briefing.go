package model

import (
	"context"
	"encoding/json"
	prompts "lunarvow/internal/prompt"
	"time"

	"lunarvow/internal/worker/briefing"
)

func (g *Gateway) SummarizeBriefing(ctx context.Context, candidates []briefing.Candidate, limit int) ([]briefing.Item, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	r, e := g.Active(ctx)
	if e != nil {
		return nil, e
	}
	// At most 30 compact candidates; never pass raw pages to the model.
	compact := make([]briefing.Candidate, 0, min(30, len(candidates)))
	budget := 32000
	for _, v := range candidates[:min(30, len(candidates))] {
		v.CanonicalURL = ""
		v.Snippet = briefing.Clip(v.Snippet, 350)
		raw, _ := json.Marshal(v)
		if len(raw) > budget {
			continue
		}
		budget -= len(raw)
		compact = append(compact, v)
	}
	data, _ := json.Marshal(compact)
	instruction := prompts.Briefing
	input, _ := json.Marshal(struct {
		MaxItems   int             `json:"max_items"`
		Candidates json.RawMessage `json:"candidates"`
	}{limit, data})
	out, e := g.generate(ctx, Call{Revision: r.ID, Role: "summary", Purpose: "briefing", Target: r.Bindings["summary"]}, []Message{{Role: "system", Text: instruction}, {Role: "user", Text: string(input)}}, min(7000, limit*220+300), 1, 35*time.Second, func(c context.Context) bool { return c.Err() == nil })
	if e != nil {
		return nil, e
	}
	return briefing.ParseSummary(out.Text, candidates, limit)
}
