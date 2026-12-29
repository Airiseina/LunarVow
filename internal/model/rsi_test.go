package model

import (
	"context"
	"encoding/json"
	"lunarvow/internal/prompt"
	"lunarvow/internal/rsi"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type rsiAdapter func(context.Context, Target, []Message, int) (Result, error)

func (f rsiAdapter) Generate(c context.Context, t Target, m []Message, n int) (Result, error) {
	return f(c, t, m, n)
}

type independentCriticLedger struct{ next atomic.Int64 }

func (*independentCriticLedger) Active(context.Context) (Revision, error) { return Revision{}, nil }
func (l *independentCriticLedger) StartCall(context.Context, Call) (int64, error) {
	return l.next.Add(1), nil
}
func (*independentCriticLedger) FinishCall(context.Context, int64, CallOutcome) error { return nil }

func TestCriticDoesNotConsumeChatConcurrency(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	criticStarted := make(chan struct{}, 1)
	chatStarted := make(chan struct{}, 2)
	release := make(chan struct{})
	defer close(release)
	b := Uniform(Target{"fixture", "chat", ""})
	b["critic"] = Target{"fixture", "critic", ""}
	g := New(&independentCriticLedger{}, rsiAdapter(func(ctx context.Context, target Target, _ []Message, _ int) (Result, error) {
		if target.Model == "critic" {
			criticStarted <- struct{}{}
		} else {
			chatStarted <- struct{}{}
		}
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-release:
		}
		if target.Model == "critic" {
			raw, _ := json.Marshal(rsi.Mock(rsi.Input{}))
			return Result{Text: string(raw)}, nil
		}
		return Result{Text: "好呀"}, nil
	}), b, map[string]bool{"fixture": true})
	go func() { _, _ = g.EvaluateReply(ctx, "event", rsi.Input{}, nil) }()
	select {
	case <-criticStarted:
	case <-ctx.Done():
		t.Fatal("critic did not start")
	}
	for range 2 {
		go func() { _, _ = g.Chat(ctx, "", nil, nil) }()
	}
	for range 2 {
		select {
		case <-chatStarted:
		case <-ctx.Done():
			t.Fatal("critic blocked a chat slot")
		}
	}
}
func TestOptionalCriticLegacyBindings(t *testing.T) {
	for _, vision := range []bool{false, true} {
		b := Uniform(Target{"fixture", "chat", ""})
		if len(b) != 4 {
			t.Fatal("optional role in Uniform")
		}
		if vision {
			b["vision"] = Target{"fixture", "image", ""}
		}
		l := &roleLedger{revision: Revision{ID: 8, Bindings: b}}
		defaults := Uniform(Target{"fixture", "chat", ""})
		defaults["critic"] = Target{"fixture", "judge", ""}
		g := New(l, nil, defaults, map[string]bool{"fixture": true})
		if !g.ValidateContext(t.Context(), b) {
			t.Fatal("legacy rejected")
		}
		r, err := g.Active(context.Background())
		if err != nil || r.Bindings["critic"].Model != "judge" {
			t.Fatal(r, err)
		}
		if _, ok := b["critic"]; ok {
			t.Fatal("original map mutated")
		}
		r.Bindings["chat"] = Target{}
		if b["chat"].Model != "chat" {
			t.Fatal("aliased map")
		}
	}
}

func TestProactiveCriticKeepsDialogueRolesAndExcludesSystemBlocks(t *testing.T) {
	l := &roleLedger{}
	b := Uniform(Target{"fixture", "chat", ""})
	b["critic"] = Target{"fixture", "critic", ""}
	g := New(l, rsiAdapter(func(_ context.Context, _ Target, m []Message, _ int) (Result, error) {
		var in rsi.Input
		if err := json.Unmarshal([]byte(m[len(m)-1].Text), &in); err != nil {
			t.Fatal(err)
		}
		if len(in.Context) != 3 || in.Context[0].Role != "user" || in.Context[0].Speaker != "阿川" || in.Context[1].Role != "assistant" || in.Context[2].Speaker != "青禾" {
			t.Fatal("conversation roles lost", in)
		}
		if strings.Contains(m[len(m)-1].Text, "INTERNAL_PERSONA") {
			t.Fatal("internal instructions became dialogue")
		}
		return Result{Text: `{"verdict":"allow"}`}, nil
	}), b, map[string]bool{"fixture": true})
	_, err := g.CritiqueProactive(context.Background(), "turn", []Message{{Role: "system", Text: "INTERNAL_PERSONA"}, {Role: "user", Kind: "dialogue", Speaker: "阿川", Text: "这个问题怎么解"}, {Role: "assistant", Kind: "dialogue", Text: "可以试第一个方法"}, {Role: "system", Text: "INTERNAL_PERSONA"}, {Role: "user", Kind: "dialogue", Speaker: "青禾", Text: "我试过了，第二个才对"}}, "那就试试", nil)
	if err != nil {
		t.Fatal(err)
	}
}
func TestCriticAuditedAndInvalidJSONRecorded(t *testing.T) {
	l := &roleLedger{}
	b := Uniform(Target{"mock", "chat", ""})
	b["critic"] = Target{"mock", "critic", ""}
	g := New(l, nil, b, map[string]bool{"mock": true})
	card, err := g.EvaluateReply(context.Background(), "event", rsi.Input{Signal: "negative"}, func(context.Context) bool { return true })
	if err != nil || card.Verdict != "needs_improvement" || len(l.calls) != 1 || l.calls[0].Role != "critic" || l.calls[0].Purpose != "rsi" {
		t.Fatal(card, l.calls, err)
	}
	b["critic"] = Target{"fixture", "critic", ""}
	g = New(l, rsiAdapter(func(context.Context, Target, []Message, int) (Result, error) {
		return Result{Text: `{"naturalness":9}`}, nil
	}), b, map[string]bool{"fixture": true})
	if _, err = g.EvaluateReply(context.Background(), "event", rsi.Input{}, nil); Code(err) != "invalid_rsi_assessment" {
		t.Fatal(err)
	}
}

type styleSourceFunc func(context.Context) (Style, error)

func TestCriticBudgetDefaultsAndOverrides(t *testing.T) {
	g := Gateway{}
	tokens, timeout := g.criticBudget()
	if tokens != 2048 || timeout != 45*time.Second {
		t.Fatal(tokens, timeout)
	}
	g.Budgets.CriticMaxTokens = 3072
	g.Budgets.CriticTimeout = 30 * time.Second
	tokens, timeout = g.criticBudget()
	if tokens != 3072 || timeout != 30*time.Second {
		t.Fatal(tokens, timeout)
	}
}

func TestEvaluateReplyRetriesOnceOnEmptyResponse(t *testing.T) {
	l := &roleLedger{}
	b := Uniform(Target{"fixture", "chat", ""})
	b["critic"] = Target{"fixture", "critic", ""}
	var attempts atomic.Int32
	g := New(l, rsiAdapter(func(context.Context, Target, []Message, int) (Result, error) {
		if attempts.Add(1) == 1 {
			return Result{Text: ""}, nil
		}
		return Result{Text: `{"naturalness":3,"social_timing":4,"grounding":4,"rhythm":3,"verdict":"needs_improvement","scope":"global_style","lesson_key":"over_verbose","lesson_body":"回复太长，尽量压短"}`}, nil
	}), b, map[string]bool{"fixture": true})
	card, err := g.EvaluateReply(context.Background(), "event", rsi.Input{Reply: "长篇大论"}, nil)
	if err != nil || attempts.Load() != 2 || card.Scope != "global_style" || card.LessonKey != "over_verbose" {
		t.Fatal(card, attempts.Load(), err)
	}
}

func TestAssembleChatInjectsBeijingTime(t *testing.T) {
	msgs := AssembleChat(prompt.DefaultPersona(), "", []Message{{Role: "user", Kind: "dialogue", Text: "下课了"}})
	if len(msgs) == 0 || !strings.Contains(msgs[0].Text, "当前北京时间：") {
		t.Fatal(msgs)
	}
}

func TestMineHumanStyleUsesValidRSIPurpose(t *testing.T) {
	l := &roleLedger{}
	b := Uniform(Target{"fixture", "chat", ""})
	b["critic"] = Target{"fixture", "critic", ""}
	g := New(l, rsiAdapter(func(context.Context, Target, []Message, int) (Result, error) {
		return Result{Text: `{"expressions":[{"situation":"对方迟到时","style_note":"简短调侃一句","example":"又踩点啊"}],"jargons":[{"term":"早八人","meaning":"上早上八点课的人","usage_hint":"吐槽早课"}]}`}, nil
	}), b, map[string]bool{"fixture": true})
	res, err := g.MineHumanStyle(context.Background(), rsi.HumanStyleInput{Scope: "group", Snippets: []string{"早八人又要迟到了"}}, nil)
	if err != nil || len(res.Expressions) != 1 || len(res.Jargons) != 1 {
		t.Fatal(res, err)
	}
	if len(l.calls) != 1 || l.calls[0].Purpose != "rsi" || l.calls[0].Lane != "style_mine" {
		t.Fatalf("expected Purpose=rsi Lane=style_mine for DB constraint compatibility, got %+v", l.calls)
	}
}

func (f styleSourceFunc) ActiveStyle(c context.Context) (Style, error) { return f(c) }
func TestStyleAppliesAtChatStartWithoutCancellingInFlight(t *testing.T) {
	l := &roleLedger{}
	version := int64(7)
	g := New(l, rsiAdapter(func(_ context.Context, _ Target, m []Message, _ int) (Result, error) {
		if !strings.HasPrefix(m[0].Text, Personality) || !strings.Contains(m[0].Text, "简短自然") {
			t.Error("style absent")
		}
		version = 8
		return Result{Text: "好呀"}, nil
	}), Uniform(Target{"fixture", "chat", ""}), map[string]bool{"fixture": true})
	g.Styles = styleSourceFunc(func(context.Context) (Style, error) { return Style{version, "简短自然"}, nil })
	text, err := g.Chat(context.Background(), "", nil, func(context.Context) bool { return true })
	if err != nil || text != "好呀" || l.calls[0].Personality != prompt.DefaultVersion+"+rsi:7" {
		t.Fatal(text, l.calls, err)
	}
}
