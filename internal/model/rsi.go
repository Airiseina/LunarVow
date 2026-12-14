package model

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	prompts "lunarvow/internal/prompt"
	"lunarvow/internal/rsi"
)

func (g *Gateway) CheckCriticModel(ctx context.Context) error {
	r, err := g.Active(ctx)
	if err != nil {
		return err
	}
	t := r.Bindings["critic"]
	if t.Model == "" || t.Provider == "disabled" || !g.HasProvider(ctx, t.Provider) {
		return Failure{Code: "disabled"}
	}
	return nil
}
func (g *Gateway) critique(ctx context.Context, event, turn string, in rsi.Input, online bool, active func(context.Context) bool) (string, error) {
	r, err := g.Active(ctx)
	if err != nil {
		return "", err
	}
	t := r.Bindings["critic"]
	if t.Model == "" || t.Provider == "disabled" || !g.HasProvider(ctx, t.Provider) {
		return "", Failure{Code: "disabled"}
	}
	prompt := prompts.EvaluateReply
	tokens, timeout := g.criticBudget()
	if online {
		tokens = 256
		timeout = 8 * time.Second
		prompt = prompts.CritiqueProactive
	}
	persona, err := g.ActivePersona(ctx)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(persona.RSIAnchor) != "" {
		prompt += "\n人设裁判锚点：\n" + persona.RSIAnchor
	}
	raw, _ := json.Marshal(in)
	messages := []Message{{Role: "system", Text: prompt}, {Role: "user", Text: string(raw)}}
	op := "rsi.evaluate"
	if online {
		op = "rsi.proactive_gate"
	}
	callMeta := Call{Operation: op, Revision: r.ID, EventID: event, TurnID: turn, Role: "critic", Purpose: "rsi", Personality: persona.Version, Target: t}
	runOnce := func() (Result, error) {
		call, stop := context.WithTimeout(ctx, timeout)
		defer stop()
		return g.generate(call, callMeta, messages, tokens, 1, timeout, active)
	}
	out, err := runOnce()
	if !online && err != nil && Code(err) == "empty_response" && ctx.Err() == nil {
		out, err = runOnce()
	}
	return out.Text, err
}
func (g *Gateway) EvaluateReply(ctx context.Context, event string, in rsi.Input, active func(context.Context) bool) (rsi.Scorecard, error) {
	raw, err := g.critique(ctx, event, "", in, false, active)
	if err != nil {
		return rsi.Scorecard{}, err
	}
	return rsi.Parse(raw)
}
func (g *Gateway) CritiqueProactive(ctx context.Context, turn string, messages []Message, draft string, active func(context.Context) bool) (bool, error) {
	in := rsi.Input{Reply: truncate(draft, 2400), Signal: "neutral"}
	for _, m := range messages {
		if (m.Kind != "dialogue" && m.Kind != "group_transcript") || (m.Role != "user" && m.Role != "assistant") {
			continue
		}
		in.Context = append(in.Context, rsi.Message{Role: m.Role, Speaker: m.Speaker, Text: truncate(m.Text, 800)})
		if m.Role == "user" {
			in.Question = truncate(m.Text, 1200)
		}
	}
	in.Context = in.Context[max(0, len(in.Context)-8):]
	raw, err := g.critique(ctx, "", turn, in, true, active)
	if err != nil {
		return false, err
	}
	return rsi.Suppress(raw)
}

// GeneralizeStyle receives only style observations, never source conversations,
// identities or memory. This independent pass removes sample-specific detail.
func (g *Gateway) GeneralizeStyle(ctx context.Context, in rsi.StyleInput, active func(context.Context) bool) (rsi.StyleDraft, error) {
	r, err := g.Active(ctx)
	if err != nil {
		return rsi.StyleDraft{}, err
	}
	tokens, timeout := g.criticBudget()
	raw, _ := json.Marshal(in)
	prompt := prompts.GeneralizeStyle
	messages := []Message{{Role: "system", Text: prompt}, {Role: "user", Text: string(raw)}}
	callMeta := Call{Operation: "rsi.generalize_style", Revision: r.ID, Role: "critic", Purpose: "rsi", Target: r.Bindings["critic"]}
	runOnce := func() (Result, error) {
		call, stop := context.WithTimeout(ctx, timeout)
		defer stop()
		return g.generate(call, callMeta, messages, tokens, 1, timeout, active)
	}
	out, err := runOnce()
	if err != nil && Code(err) == "empty_response" && ctx.Err() == nil {
		out, err = runOnce()
	}
	if err != nil {
		return rsi.StyleDraft{}, err
	}
	return rsi.ParseStyle(out.Text)
}

// MineHumanStyle distills colloquial expression patterns and recurring group jargon
// using the critic slot pool, keeping chat slots untouched.
func (g *Gateway) MineHumanStyle(ctx context.Context, in rsi.HumanStyleInput, active func(context.Context) bool) (rsi.HumanStyleResult, error) {
	r, err := g.Active(ctx)
	if err != nil {
		return rsi.HumanStyleResult{}, err
	}
	t := r.Bindings["critic"]
	if t.Model == "" || t.Provider == "disabled" || !g.HasProvider(ctx, t.Provider) {
		return rsi.HumanStyleResult{}, Failure{Code: "disabled"}
	}
	if t.Provider == "mock" {
		return rsi.HumanStyleResult{}, nil
	}
	tokens, timeout := g.criticBudget()
	raw, _ := json.Marshal(in)
	messages := []Message{{Role: "system", Text: prompts.MineHumanStyle}, {Role: "user", Text: string(raw)}}
	callMeta := Call{Operation: "rsi.mine_human_style", Lane: "style_mine", Revision: r.ID, Role: "critic", Purpose: "rsi", Target: t}
	runOnce := func() (Result, error) {
		call, stop := context.WithTimeout(ctx, timeout)
		defer stop()
		return g.generate(call, callMeta, messages, tokens, 1, timeout, active)
	}
	out, err := runOnce()
	if err != nil && Code(err) == "empty_response" && ctx.Err() == nil {
		out, err = runOnce()
	}
	if err != nil {
		return rsi.HumanStyleResult{}, err
	}
	return rsi.ParseHumanStyle(out.Text)
}

func (g *Gateway) criticBudget() (int, time.Duration) {
	tokens, timeout := g.Budgets.CriticMaxTokens, g.Budgets.CriticTimeout
	if tokens <= 0 {
		tokens = 2048
	}
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	return tokens, timeout
}
