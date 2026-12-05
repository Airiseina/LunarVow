//go:build integration

package qqruntime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/app"
	"lunarvow/internal/config"
	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"lunarvow/internal/rsi"
	"lunarvow/internal/store"
	"lunarvow/internal/transport"
	"lunarvow/internal/worker/chat"
)

func rsiNight() time.Time {
	now := time.Now().In(time.FixedZone("CST", 8*3600))
	return time.Date(now.Year(), now.Month(), now.Day()+1, 3, 30, 0, 0, now.Location())
}
func rsiGateway(f *phaseOne, adapter model.Adapter, critic model.Target) *model.Gateway {
	b := model.Uniform(model.Target{Provider: "fixture", Model: "chat"})
	b["critic"] = critic
	return model.New(store.Models{Pool: f.pool}, adapter, b, map[string]bool{"fixture": true, "mock": true})
}
func rsiService(f *phaseOne, g *model.Gateway) *store.RSI {
	s := &store.RSI{Pool: f.pool, Defaults: config.RSI{Enabled: true}, CheckModel: g.CheckCriticModel, Evaluate: g.EvaluateReply, Generalize: g.GeneralizeStyle}
	f.s.RSI = s
	g.Styles = s
	return s
}

type rsiTestAdapter func(context.Context, model.Target, []model.Message, int) (model.Result, error)

func (f rsiTestAdapter) Generate(c context.Context, t model.Target, m []model.Message, n int) (model.Result, error) {
	return f(c, t, m, n)
}

func TestRSIGlobalStagingAdminRollbackAndUsage(t *testing.T) {
	f := phaseOneDB(t, "26101")
	var prompts []string
	g := rsiGateway(f, rsiTestAdapter(func(_ context.Context, _ model.Target, m []model.Message, _ int) (model.Result, error) {
		prompts = append(prompts, m[0].Text)
		return model.Result{Text: "嗯，好呀"}, nil
	}), model.Target{Provider: "mock", Model: "critic"})
	s := rsiService(f, g)
	if err := s.Rollback(f.ctx, 0, "test"); err != nil {
		t.Fatal(err)
	}
	f.sql(`DELETE FROM rsi_rule_evidence`)
	f.sql(`DELETE FROM rsi_style_rules`)
	for i := 1; i <= 3; i++ {
		actor := strconv.Itoa(26110 + i)
		f.receive(i, actor, "", "今天聊点游戏", false, qq.GroupRoster{}, true)
		turn := f.turn(false, true)
		f.finish(turn, "你想玩什么？")
		f.confirm()
		f.sql(`UPDATE actions SET qq_proactive='dm' WHERE turn_id=$1`, turn.ID)
	}
	f.sql(`UPDATE rsi_deliveries SET confirmed_at=now()-interval '3 hours' WHERE source_id=$1`, f.s.SourceID)
	ledgerBefore := f.n(`SELECT count(*) FROM affinity_ledger WHERE source_id=$1`, f.s.SourceID)
	// Disabled master switch performs neither model readiness checks nor calls.
	s.Defaults.Enabled = false
	if progress, err := s.RunBatch(f.ctx, f.s.SourceID, rsiNight()); err != nil || progress {
		t.Fatal(progress, err)
	}
	if f.n(`SELECT count(*) FROM model_calls c JOIN events e ON e.id=c.event_id WHERE purpose='rsi' AND e.source_id=$1`, f.s.SourceID) != 0 {
		t.Fatal("disabled RSI called critic")
	}
	s.Defaults.Enabled = true
	if progress, err := s.RunBatch(f.ctx, f.s.SourceID, rsiNight()); err != nil || !progress {
		t.Fatal(progress, err)
	}
	if f.n(`SELECT count(*) FROM model_calls c JOIN events e ON e.id=c.event_id WHERE purpose='rsi' AND role='critic' AND state='ok' AND total_tokens=0 AND e.source_id=$1`, f.s.SourceID) != 3 {
		t.Fatal("mock critiques missing usage ledger")
	}
	if f.n(`SELECT support FROM rsi_style_rules WHERE lesson_key='social_timing'`) != 3 || f.n(`SELECT count(*) FROM rsi_style_rules WHERE state='active'`) != 0 {
		t.Fatal("staging or support threshold")
	}
	if _, err := g.Chat(f.ctx, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prompts[len(prompts)-1], rsi.MockAdvice) {
		t.Fatal("staged rule changed prompt")
	}
	h := transport.NewHTTP(app.StatusService{}, "admin", "test-password", slog.New(slog.NewTextHandler(io.Discard, nil)), transport.Options{RSI: s})
	request := func(method, path string, value any, token string) *httptest.ResponseRecorder {
		var reader io.Reader
		if value != nil {
			raw, _ := json.Marshal(value)
			reader = strings.NewReader(string(raw))
		}
		req := httptest.NewRequest(method, path, reader)
		req.SetBasicAuth("admin", "test-password")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	page := request("GET", "/api/admin/rsi", nil, "")
	if page.Code != 200 {
		t.Fatal(page.Code, page.Body.String())
	}
	var session struct {
		Token string `json:"csrf_token"`
	}
	w := request("GET", "/api/auth/session", nil, "")
	if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	value := map[string]any{"operation": "active", "key": "social_timing"}
	if w := request("POST", "/api/admin/rsi", value, ""); w.Code != 403 {
		t.Fatal("missing CSRF accepted")
	}
	if w := request("POST", "/api/admin/rsi", value, session.Token); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}

	if _, err := g.Chat(f.ctx, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompts[len(prompts)-1], rsi.MockAdvice) {
		t.Fatal("active rule not injected")
	}
	var personality string
	var revision int64
	if err := f.pool.QueryRow(f.ctx, `SELECT personality_version FROM model_calls WHERE purpose='chat' ORDER BY id DESC LIMIT 1`).Scan(&personality); err != nil || !strings.Contains(personality, "+rsi:") {
		t.Fatal(personality, err)
	}
	if err := f.pool.QueryRow(f.ctx, `SELECT style_revision FROM rsi_settings`).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRule(f.ctx, "social_timing", "disabled", "test"); err != nil {
		t.Fatal(err)
	}
	if style, err := s.ActiveStyle(f.ctx); err != nil || style.Body != "" {
		t.Fatal(style, err)
	}
	if err := s.Rollback(f.ctx, revision, "test"); err != nil {
		t.Fatal(err)
	}
	if style, err := s.ActiveStyle(f.ctx); err != nil || style.Body == "" {
		t.Fatal(style, err)
	}
	yes := true
	f.sql(`UPDATE rsi_style_rules SET state='staged' WHERE lesson_key='social_timing'`)
	if err := s.SetSettings(f.ctx, &yes, &yes, "test"); err != nil {
		t.Fatal(err)
	}
	if style, err := s.ActiveStyle(f.ctx); err != nil || style.Body == "" {
		t.Fatal("supported draft was not automatically applied", err)
	}
	if v, err := s.Settings(f.ctx); err != nil || !v.AutoApplyGlobal || !v.ProactiveGate {
		t.Fatal(v, err)
	}
	if err := s.SetSettings(f.ctx, nil, nil, "test"); err != nil {
		t.Fatal(err)
	}
	if v, err := s.Settings(f.ctx); err != nil || v.AutoApplyGlobal || v.ProactiveGate {
		t.Fatal(v, err)
	}
	if ledgerBefore != f.n(`SELECT count(*) FROM affinity_ledger WHERE source_id=$1`, f.s.SourceID) {
		t.Fatal("RSI changed affinity ledger")
	}
	if f.n(`SELECT count(*) FROM audit_log WHERE object_kind='rsi' AND object_key='style_rules'`) < 4 {
		t.Fatal("style audit absent")
	}
	if err := s.Rollback(f.ctx, 0, "test"); err != nil {
		t.Fatal(err)
	}
}

func TestRSIProceduralAdmissionAndGroupIsolation(t *testing.T) {
	f := phaseOneDB(t, "26201")
	adapter := rsiTestAdapter(func(_ context.Context, tgt model.Target, _ []model.Message, _ int) (model.Result, error) {
		if tgt.Model != "critic" {
			return model.Result{Text: "好呀"}, nil
		}
		card := rsi.Mock(rsi.Input{Signal: "negative"})
		card.Scope = "user_procedural"
		card.LessonKey = "回应节奏"
		card.LessonBody = "先听完再简短回应，不要急着给建议"
		raw, _ := json.Marshal(card)
		return model.Result{Text: string(raw)}, nil
	})
	g := rsiGateway(f, adapter, model.Target{Provider: "fixture", Model: "critic"})
	s := rsiService(f, g)
	actors := []string{"26211", "26212", "26213", "26214", "26215"}
	for i, actor := range actors {
		if i != 0 {
			f.set("friend", actor, 75)
		}
		f.receive(i+1, actor, "", "今天想随便聊会儿", false, qq.GroupRoster{}, true)
		turn := f.turn(false, true)
		f.finish(turn, "慢慢说吧")
		f.confirm()
		f.sql(`UPDATE actions SET qq_proactive='dm' WHERE turn_id=$1`, turn.ID)
		if i == 2 {
			f.set("friend", actor, 59)
		}
		if i == 3 {
			f.sql(`INSERT INTO memory_hidden_events VALUES($1)`, turn.Event)
		}
		if i == 4 {
			f.sql(`UPDATE qq_messages SET sender_is_friend=false WHERE event_id=$1`, turn.Event)
		}
	}
	f.sql(`UPDATE rsi_deliveries SET confirmed_at=now()-interval '3 hours' WHERE source_id=$1`, f.s.SourceID)
	before := f.n(`SELECT count(*) FROM affinity_ledger WHERE source_id=$1`, f.s.SourceID)
	if p, err := s.RunBatch(f.ctx, f.s.SourceID, rsiNight()); err != nil || !p {
		t.Fatal(p, err)
	}
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND memory_type='procedural'`, f.s.SourceID) != 1 {
		t.Fatal("memory admission failed")
	}
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND subject=$2 AND visibility='PRIVATE' AND visibility_level='private_only' AND note_format='simple_note'`, f.s.SourceID, actors[1]) != 1 {
		t.Fatal("private procedural scope wrong")
	}
	f.receive(20, actors[1], "36201", "你记得我吗", true, qq.GroupRoster{SenderIsFriend: true}, true)
	turn := f.turn(false, true)
	input, err := f.s.PrepareContext(f.ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range input {
		if strings.Contains(m.Text, "先听完再简短回应") {
			t.Fatal("private procedural recalled in group")
		}
	}
	if before != f.n(`SELECT count(*) FROM affinity_ledger WHERE source_id=$1`, f.s.SourceID) {
		t.Fatal("RSI changed affinity")
	}
}

func TestRSIOnlineOnlyProactiveAndFailureAllowsDraft(t *testing.T) {
	f := phaseOneDB(t, "26301")
	criticCalls := 0
	mode := "suppress"
	adapter := rsiTestAdapter(func(ctx context.Context, tgt model.Target, _ []model.Message, _ int) (model.Result, error) {
		if tgt.Model == "critic" {
			criticCalls++
			if mode == "timeout" {
				return model.Result{}, context.DeadlineExceeded
			}
			return model.Result{Text: `{"verdict":"suppress"}`}, nil
		}
		return model.Result{Text: "最近在玩什么呀"}, nil
	})
	g := rsiGateway(f, adapter, model.Target{Provider: "fixture", Model: "critic"})
	s := rsiService(f, g)
	s.Defaults.ProactiveGate = true
	worker := chat.Worker{Gateway: g, Policy: f.p, RSI: s, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for i, group := range []string{"", "36301"} {
		f.receive(i+1, "26311", group, "闲聊一下", group != "", qq.GroupRoster{SenderIsFriend: true}, true)
		turn := f.turn(false, true)
		worker.Run(f.ctx, f.s, turn)
		f.confirm()
	}
	if criticCalls != 0 {
		t.Fatal("ordinary direct turn ran quick critique")
	}
	f.p.ProactiveDM = true
	if err := f.s.ConfigurePrivateChat(f.ctx, f.p); err != nil {
		t.Fatal(err)
	}
	worker.Policy = f.p
	for i, tc := range []struct {
		enabled, gate bool
		mode          string
		want          int
	}{{false, true, "suppress", 0}, {true, false, "suppress", 0}, {true, true, "suppress", 1}, {true, true, "timeout", 2}} {
		actor := strconv.Itoa(26320 + i)
		f.sql(`UPDATE actions SET created_at=now()-interval '3 minutes' WHERE source_id=$1 AND qq_proactive='dm'`, f.s.SourceID)
		f.set("friend", actor, 85)
		s.Defaults.Enabled, s.Defaults.ProactiveGate = tc.enabled, tc.gate
		mode = tc.mode
		worker.Friends = func(context.Context) ([]string, error) { return []string{actor}, nil }
		day := time.Now().In(time.FixedZone("CST", 8*3600))
		noon := time.Date(day.Year(), day.Month(), day.Day()+1, 12, 0, 0, 0, day.Location())
		if _, _, err := f.s.SchedulePrivateChat(f.ctx, f.p, []string{actor}, noon.Add(time.Duration(i)*3*time.Minute), true); err != nil {
			t.Fatal(err)
		}
		turn := f.turn(true, true)
		if !turn.Proactive {
			t.Fatal("fixture is not proactive")
		}
		worker.Run(f.ctx, f.s, turn)
		deliveries := f.n(`SELECT count(*) FROM actions WHERE turn_id=$1`, turn.ID)
		if tc.mode == "suppress" && tc.enabled && tc.gate {
			if deliveries != 0 {
				t.Fatal("suppress delivered")
			}
		} else {
			if deliveries != 1 {
				t.Fatal("draft lost", i, deliveries)
			}
			f.confirm()
		}
		if criticCalls != tc.want {
			t.Fatal("quick gate count", i, criticCalls, tc.want)
		}
	}
}

func TestRSINightlyBudgetAndUnavailableCritic(t *testing.T) {
	f := phaseOneDB(t, "26401")
	g := rsiGateway(f, nil, model.Target{Provider: "mock", Model: "critic"})
	s := rsiService(f, g)
	for i := 1; i <= 27; i++ {
		actor := fmt.Sprint(26410 + i)
		f.receive(i, actor, "", "聊一会儿", false, qq.GroupRoster{}, true)
		turn := f.turn(false, true)
		f.finish(turn, "好呀")
		f.confirm()
		f.sql(`UPDATE actions SET qq_proactive='dm' WHERE turn_id=$1`, turn.ID)
	}
	f.sql(`UPDATE rsi_deliveries SET confirmed_at=now()-interval '3 hours' WHERE source_id=$1`, f.s.SourceID)
	check := s.CheckModel
	s.CheckModel = func(context.Context) error { return model.Failure{Code: "disabled"} }
	if p, err := s.RunBatch(f.ctx, f.s.SourceID, rsiNight()); model.Code(err) != "disabled" || p {
		t.Fatal(p, err)
	}
	if f.n(`SELECT count(*) FROM rsi_watermarks WHERE source_id=$1`, f.s.SourceID) != 0 {
		t.Fatal("unavailable critic consumed cursor")
	}
	s.CheckModel = check
	beforeCalls := f.n(`SELECT count(*) FROM model_calls WHERE purpose='rsi'`)
	// Process a real backlog without resetting any processed flag.
	for i := 0; i < 8; i++ {
		if _, err := s.RunBatch(f.ctx, f.s.SourceID, rsiNight()); err != nil {
			t.Fatal(err)
		}
	}
	if f.n(`SELECT used FROM rsi_watermarks WHERE source_id=$1`, f.s.SourceID) != 20 {
		t.Fatal("nightly budget wrong")
	}
	if f.n(`SELECT count(*) FROM model_calls WHERE purpose='rsi'`)-beforeCalls != 20 {
		t.Fatal("critic ledger exceeded the shared nightly budget")
	}
	if f.n(`SELECT count(*) FROM rsi_evaluations r JOIN events e ON e.id=r.event_id WHERE e.source_id=$1`, f.s.SourceID) < 10 || f.n(`SELECT count(*) FROM rsi_deliveries WHERE source_id=$1 AND NOT processed`, f.s.SourceID) < 7 {
		t.Fatal("remote budget exceeded or repeated evaluations")
	}
}
