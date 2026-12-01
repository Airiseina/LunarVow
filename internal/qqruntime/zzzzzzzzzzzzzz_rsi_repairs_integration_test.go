//go:build integration

package qqruntime_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"lunarvow/internal/rsi"
	"lunarvow/internal/store"
)

func proceduralCard(body string) rsi.Scorecard {
	card := rsi.Mock(rsi.Input{Signal: "negative"})
	card.Scope = "user_procedural"
	card.LessonKey = "节奏"
	card.LessonBody = body
	return card
}

func TestRSIRealDMOpeningHasNoUserMemoryEvidence(t *testing.T) {
	f := phaseOneDB(t, "26701")
	actor := "26711"
	f.set("friend", actor, 85)
	f.p.ProactiveDM = true
	if err := f.s.ConfigurePrivateChat(f.ctx, f.p); err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(time.FixedZone("CST", 8*3600))
	noon := time.Date(now.Year(), now.Month(), now.Day()+1, 12, 0, 0, 0, now.Location())
	if _, _, err := f.s.SchedulePrivateChat(f.ctx, f.p, []string{actor}, noon, true); err != nil {
		t.Fatal(err)
	}
	turn := f.turn(true, true)
	f.finish(turn, "最近过得怎么样")
	f.confirm()
	if f.n(`SELECT count(*) FROM qq_messages WHERE event_id=$1`, turn.Event) != 0 {
		t.Fatal("fixture fabricated inbound evidence")
	}
	g := rsiGateway(f, nil, model.Target{Provider: "mock", Model: "critic"})
	s := rsiService(f, g)
	s.Evaluate = func(context.Context, string, rsi.Input, func(context.Context) bool) (rsi.Scorecard, error) {
		return proceduralCard("开场不要催对方立即回答"), nil
	}
	night := rsiNight().AddDate(0, 0, 1)
	if p, err := s.RunBatch(f.ctx, f.s.SourceID, night); err != nil || !p {
		t.Fatal(p, err)
	}
	if f.n(`SELECT count(*) FROM rsi_evaluations WHERE event_id=$1`, turn.Event) != 1 || f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1`, f.s.SourceID) != 0 {
		t.Fatal("opener assessment lost or unproven memory written")
	}
	if f.n(`SELECT used FROM rsi_watermarks WHERE source_id=$1`, f.s.SourceID) != 1 {
		t.Fatal("opener burned repeated budget")
	}
	if p, err := s.RunBatch(f.ctx, f.s.SourceID, night); err != nil || p {
		t.Fatal("opener was claimed again", p, err)
	}
}

func TestRSIProceduralRevisionAndRealMemoryFeedback(t *testing.T) {
	f := phaseOneDB(t, "26801")
	actor := "26811"
	f.set("friend", actor, 80)
	g := rsiGateway(f, nil, model.Target{Provider: "mock", Model: "critic"})
	s := rsiService(f, g)
	body := "先听完再回应"
	s.Evaluate = func(context.Context, string, rsi.Input, func(context.Context) bool) (rsi.Scorecard, error) {
		return proceduralCard(body), nil
	}
	var originals []string
	for i := 1; i <= 2; i++ {
		f.receive(i, actor, "", "今天想随便说会儿", false, qq.GroupRoster{}, true)
		turn := f.turn(false, true)
		originals = append(originals, turn.Event)
		f.finish(turn, "慢慢说")
		f.confirm()
		if i == 2 {
			body = "先确认对方是否想听建议，再简短回应"
		}
		if _, err := s.RunBatch(f.ctx, f.s.SourceID, rsiNight()); err != nil {
			t.Fatal(err)
		}
	}
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND fact_key='相处习惯·节奏' AND active AND memory_type='procedural' AND visibility_level='private_only' AND body=$2`, f.s.SourceID, body) != 1 {
		t.Fatal("same-key revision discarded")
	}
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND fact_key='相处习惯·节奏' AND NOT active`, f.s.SourceID) != 1 || f.n(`SELECT count(*) FROM memory_hidden_events WHERE event_id=$1`, originals[0]) != 0 {
		t.Fatal("revision erased its conversation evidence")
	}
	// Real synchronous commands, with a normal conversation reply as the target.
	f.receive(3, actor, "", "更正记忆：相处习惯·节奏=先听完再回应", false, qq.GroupRoster{}, true)
	f.replyNaturally()
	f.confirm()
	f.receive(4, actor, "", "你在听吗", false, qq.GroupRoster{}, true)
	target := f.turn(false, true)
	f.finish(target, "在听呢")
	f.confirm()
	f.receive(5, actor, "", "忘记：相处习惯·节奏", false, qq.GroupRoster{}, true)
	f.replyNaturally()
	f.confirm()
	if f.n(`SELECT count(*) FROM memory_feedback mf JOIN events e ON e.id=mf.event_id WHERE e.source_id=$1`, f.s.SourceID) != 2 {
		t.Fatal("real edit/forget path lacks feedback")
	}
	var signal string
	evaluate := s.Evaluate
	s.Evaluate = func(ctx context.Context, event string, in rsi.Input, active func(context.Context) bool) (rsi.Scorecard, error) {
		if event == target.Event {
			signal = in.Signal
		}
		return evaluate(ctx, event, in, active)
	}
	if _, err := s.RunBatch(f.ctx, f.s.SourceID, rsiNight()); err != nil {
		t.Fatal(err)
	}
	if signal != "negative" {
		t.Fatal("forget did not become negative feedback", signal)
	}
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND fact_key='相处习惯·节奏' AND active`, f.s.SourceID) != 0 {
		t.Fatal("RSI bypassed forget suppression")
	}
}

func TestRSIFailureDoesNotStarveCoreMemory(t *testing.T) {
	f := phaseOneDB(t, "26901")
	actor := "26911"
	f.set("friend", actor, 80)
	f.receive(1, actor, "", "记住：偏好=周末喜欢星露谷", false, qq.GroupRoster{}, true)
	f.replyNaturally()
	f.confirm()
	f.receive(2, actor, "", "今天聊聊近况", false, qq.GroupRoster{}, true)
	turn := f.turn(false, true)
	f.finish(turn, "嗯，最近怎么样")
	f.confirm()
	g := rsiGateway(f, nil, model.Target{Provider: "mock", Model: "critic"})
	rsiService(f, g)
	m := &memoryModels{calls: map[string]int{}}
	f.s.Memory = store.MemoryServices{Encoder: m, Transform: m.transform}
	f.sql(`CREATE FUNCTION test_rsi_failure() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected RSI write failure'; END; $$`)
	f.sql(`CREATE TRIGGER test_rsi_failure BEFORE INSERT ON rsi_evaluations FOR EACH ROW EXECUTE FUNCTION test_rsi_failure()`)
	defer f.sql(`DROP FUNCTION test_rsi_failure() CASCADE`)
	if p, err := f.s.RunMemoryBatch(f.ctx, rsiNight()); err != nil || !p {
		t.Fatal("RSI failure stopped compression", p, err)
	}
	if f.n(`SELECT count(*) FROM user_persona_nav WHERE source_id=$1`, f.s.SourceID) == 0 {
		t.Fatal("core L3 refresh was starved")
	}
}

func TestRSIOfflineTranscriptIncludesBotAndInterleavedGroupMembers(t *testing.T) {
	f := phaseOneDB(t, "27001")
	actor, group := "27011", "37001"
	f.set("friend", actor, 80)
	f.receive(1, actor, group, "先聊个别的话题", true, qq.GroupRoster{SenderIsFriend: true}, true)
	first := f.turn(false, true)
	f.finish(first, "你觉得呢？")
	f.confirm()
	f.receive(2, actor, group, "现在问一个新问题", true, qq.GroupRoster{SenderIsFriend: true}, true)
	target := f.turn(false, true)
	f.receive(3, "27012", group, "我已经查到答案了，先试第二个选项", false, qq.GroupRoster{}, false)
	// The low-score group ignores non-mentions. Raise it and accept a real observed answer.
	f.set("group", group, 85)
	f.receive(4, "27012", group, "我已经查到答案了，先试第二个选项", false, qq.GroupRoster{}, true)
	f.finish(target, "可以试试看")
	f.confirm()
	g := rsiGateway(f, nil, model.Target{Provider: "mock", Model: "critic"})
	s := rsiService(f, g)
	seen := false
	s.Evaluate = func(_ context.Context, event string, in rsi.Input, _ func(context.Context) bool) (rsi.Scorecard, error) {
		if event == target.Event {
			var bot, answer bool
			for _, m := range in.Context {
				bot = bot || m.Role == "assistant" && strings.Contains(m.Text, "你觉得呢")
				answer = answer || m.Role == "user" && m.Speaker != "" && strings.Contains(m.Text, "查到答案")
			}
			seen = bot && answer
		}
		return rsi.Mock(rsi.Input{}), nil
	}
	for range 2 {
		if _, err := s.RunBatch(f.ctx, f.s.SourceID, rsiNight()); err != nil {
			t.Fatal(err)
		}
	}
	if !seen {
		t.Fatal("critic lost bot replies or intervening group answer")
	}
}

func TestRSIDynamicGlobalAdviceUsesIndependentSynthesis(t *testing.T) {
	f := phaseOneDB(t, "27101")
	key, body := "连续反问收尾", "不要连续两轮以反问句收尾；对方只分享情绪时，用一句陈述接住情绪。"
	g := rsiGateway(f, rsiTestAdapter(func(_ context.Context, _ model.Target, m []model.Message, _ int) (model.Result, error) {
		if strings.Contains(m[0].Text, "多份回复文风观察") {
			var in rsi.StyleInput
			if err := json.Unmarshal([]byte(m[1].Text), &in); err != nil || len(in.Lessons) < 3 {
				t.Fatal("aggregation lacks independent evidence", err)
			}
			raw, _ := json.Marshal(rsi.StyleDraft{Body: body, Generic: true})
			return model.Result{Text: string(raw)}, nil
		}
		card := rsi.Mock(rsi.Input{Signal: "negative"})
		card.LessonKey = key
		card.LessonBody = "不要连续反问，也不要重复提具体好友的私事"
		raw, _ := json.Marshal(card)
		return model.Result{Text: string(raw)}, nil
	}), model.Target{Provider: "fixture", Model: "critic"})
	s := rsiService(f, g)
	s.Defaults.AutoApplyGlobal = true
	for i, actor := range []string{"27111", "27112", "27113"} {
		f.receive(i*2+1, actor, "", "说件普通小事", false, qq.GroupRoster{}, true)
		turn := f.turn(false, true)
		f.finish(turn, "你觉得呢？")
		f.confirm()
		f.receive(i*2+2, actor, "", "关闭配图", false, qq.GroupRoster{}, true)
		f.replyNaturally()
		f.confirm()
	}
	if _, err := s.RunBatch(f.ctx, f.s.SourceID, rsiNight()); err != nil {
		t.Fatal(err)
	}
	style, err := s.ActiveStyle(f.ctx)
	if err != nil || !strings.Contains(style.Body, body) {
		t.Fatal("specific learned style was replaced or lost", style, err)
	}
	if f.n(`SELECT count(*) FROM rsi_style_rules WHERE lesson_key=$1 AND body=$2 AND state='active'`, key, body) != 1 {
		t.Fatal("dynamic key rejected")
	}
	if err = s.SetRule(f.ctx, key, "disabled", "test"); err != nil {
		t.Fatal(err)
	}
}

func TestRSIPrivateCandidateIsNotPublishedAsGlobalProse(t *testing.T) {
	f := phaseOneDB(t, "27201")
	g := rsiGateway(f, nil, model.Target{Provider: "mock", Model: "critic"})
	s := rsiService(f, g)
	s.Defaults.AutoApplyGlobal = true
	s.Evaluate = func(context.Context, string, rsi.Input, func(context.Context) bool) (rsi.Scorecard, error) {
		c := rsi.Mock(rsi.Input{Signal: "negative"})
		c.LessonKey = "个人化例子"
		c.LessonBody = "聊到私密经历时少说教"
		return c, nil
	}
	s.Generalize = func(_ context.Context, in rsi.StyleInput, _ func(context.Context) bool) (rsi.StyleDraft, error) {
		if len(in.Lessons) < 3 {
			t.Fatal("single-sample promotion")
		}
		return rsi.StyleDraft{Body: "跟小穗分享她的具体经历，再给建议", Generic: true}, nil
	}
	for i, actor := range []string{"27211", "27212", "27213"} {
		raw, _ := json.Marshal(map[string]any{"post_type": "message", "message_type": "private", "sub_type": "friend", "self_id": f.p.Account, "user_id": actor, "message_id": i + 1, "time": time.Now().Unix(), "sender": map[string]string{"nickname": "小穗"}, "message": []qq.Segment{{Type: "text", Data: map[string]string{"text": "随便聊几句吧"}}}})
		msg, reason := f.p.Normalize(raw)
		if reason != "" {
			t.Fatal(reason)
		}
		if ok, err := f.s.AcceptChat(f.ctx, msg, f.p, store.ChatIngress{}); err != nil || !ok {
			t.Fatal(ok, err)
		}
		turn := f.turn(false, true)
		f.finish(turn, "嗯，慢慢说")
		f.confirm()
	}
	// At most one neutral sample per batch, with three independent events.
	for range 3 {
		if _, err := s.RunBatch(f.ctx, f.s.SourceID, rsiNight()); err != nil {
			t.Fatal(err)
		}
	}
	if f.n(`SELECT count(*) FROM rsi_style_rules WHERE lesson_key='个人化例子' AND body<>''`) > 0 {
		t.Fatal("source identity leaked into global body")
	}
	if err := s.SetRule(f.ctx, "个人化例子", "active", "test"); err == nil {
		t.Fatal("unverified candidate manually activated")
	}
}
