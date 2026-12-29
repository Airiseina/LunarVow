package model

import (
	"context"
	"encoding/json"
	"lunarvow/internal/memory"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMemoryExtractionUpdateAndCalendarInstructions(t *testing.T) {
	l := &roleLedger{revision: Revision{ID: 1, Bindings: Uniform(Target{Provider: "test", Model: "extract"})}}
	g := New(l, rsiAdapter(func(ctx context.Context, _ Target, messages []Message, _ int) (Result, error) {
		system := messages[0].Text
		if !strings.Contains(system, "必须填对应旧记忆的 memory_id") || !strings.Contains(system, "具体公历日期") || !strings.Contains(messages[1].Text, "2026-12-02T10:00:00+08:00") {
			t.Fatal("missing update/date anchoring contract", messages)
		}
		return Result{Text: `{"action":"upsert","memory_id":8,"key":"面试计划","value":"2026-12-09周三终面","visibility":"private_only"}`}, nil
	}), nil, map[string]bool{"test": true})
	d, err := g.AnalyzeMemory(t.Context(), "", memory.Input{Text: "改到下周三终面", Now: "2026-12-02T10:00:00+08:00", Facts: []memory.KnownFact{{ID: 8, Key: "面试计划", Body: "原定本周五"}}}, nil)
	if err != nil || d.MemoryID != 8 || !strings.Contains(d.Value, "2026-12-09") {
		t.Fatal(d, err)
	}
}

func TestMemoryAnalyzerReceivesCleanTextAndSocialContext(t *testing.T) {
	l := &roleLedger{revision: Revision{ID: 1, Bindings: Uniform(Target{Provider: "test", Model: "extract"})}}
	g := New(l, rsiAdapter(func(_ context.Context, _ Target, messages []Message, _ int) (Result, error) {
		var in memory.Input
		if err := json.Unmarshal([]byte(messages[1].Text), &in); err != nil {
			t.Fatal(err)
		}
		if in.Text != "记住：偏好=星露谷" || in.MessageContext != "[张三]: @李四 记住：偏好=星露谷" {
			t.Fatal("social context or clean text lost", in)
		}
		return Result{Text: `{"action":"upsert","key":"偏好","value":"星露谷","visibility":"chat_shareable"}`}, nil
	}), nil, map[string]bool{"test": true})
	d, err := g.AnalyzeMemory(t.Context(), "", memory.Input{Kind: "group", Text: "记住：偏好=星露谷", MessageContext: "[张三]: @李四 记住：偏好=星露谷"}, nil)
	if err != nil || d.Value != "星露谷" || len(l.calls) != 1 {
		t.Fatal(d, err, l.calls)
	}
}

type roleLedger struct {
	revision Revision
	calls    []Call
}

func (l *roleLedger) Active(context.Context) (Revision, error) { return l.revision, nil }
func (l *roleLedger) StartCall(_ context.Context, c Call) (int64, error) {
	l.calls = append(l.calls, c)
	return int64(len(l.calls)), nil
}
func (*roleLedger) FinishCall(context.Context, int64, CallOutcome) error { return nil }

func TestNamedVisionAndNaturalExtraction(t *testing.T) {
	const statement = "周末总会打开黑神话悟空，已经玩了207小时。"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string
			Messages []struct{ Content json.RawMessage }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		reply := `{"is_meme":true,"tags":["庆祝"],"description":"开心庆祝"}`
		switch req.Model {
		case "extract":
			if r.Header.Get("Authorization") != "Bearer notes-key" || !strings.Contains(string(req.Messages[len(req.Messages)-1].Content), statement) {
				t.Error("extractor lost speaker's original statement or selected the wrong provider")
			}
			reply = `{"keep":true,"key":"常玩游戏","value":"周末常玩黑神话悟空","visibility":"chat_shareable"}`
		case "image":
			if r.Header.Get("Authorization") != "Bearer vision-key" || !strings.Contains(string(req.Messages[len(req.Messages)-1].Content), "image_url") {
				t.Error("wrong vision credentials or image input")
			}
		default:
			t.Error("unexpected model", req.Model)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"index": 0, "message": map[string]string{"role": "assistant", "content": reply}, "finish_reason": "stop"}}})
	}))
	defer server.Close()
	legacy := Uniform(Target{"notes", "extract", ""})
	defaults := Uniform(Target{"notes", "extract", ""})
	defaults["vision"] = Target{"pictures", "image", ""}
	l := &roleLedger{revision: Revision{ID: 8, Bindings: legacy}}
	g := New(l, TRPC{Client: server.Client(), Providers: map[string]Provider{"notes": {server.URL, "notes-key"}, "pictures": {server.URL, "vision-key"}}}, defaults, map[string]bool{"notes": true, "pictures": true})
	ctx := context.Background()
	allowed := func(context.Context) bool { return true }
	if !g.ValidateContext(ctx, legacy) {
		t.Fatal("existing four-role revision rejected")
	}
	n, err := g.AnalyzeMemory(ctx, "event", memory.Input{Text: statement}, allowed)
	if err != nil || n.Action != "upsert" || n.Visibility != "chat_shareable" || n.Value != "周末常玩黑神话悟空" {
		t.Fatal("remote classifier", n, err)
	}
	label, err := g.StickerTag(ctx, "data:image/png;base64,c3ludGhldGlj", allowed)
	if err != nil || !strings.Contains(label, `"is_meme":true`) || len(l.calls) != 2 || l.calls[0].Purpose != "memory" || l.calls[1].Target.Provider != "pictures" {
		t.Fatal("independent vision binding", label, l.calls, err)
	}
	if _, modified := legacy["vision"]; modified {
		t.Fatal("fallback mutated a published revision")
	}
	n, err = g.AnalyzeMemory(ctx, "private", memory.Input{Text: "仅本地记住：" + statement}, allowed)
	if n.Action != "upsert" || err != nil || len(l.calls) != 3 {
		t.Fatal("former local-only prefix bypassed ordinary analysis")
	}
}

func TestGroupSpeakerNamesReachProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Name, Content string }
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.Messages) != 3 || req.Messages[0].Name != "" || req.Messages[1].Name != "" || req.Messages[1].Content != "[青禾]: 刚开始玩" || req.Messages[2].Content != "[阿川]: 我也喜欢这个游戏" {
			t.Errorf("speaker metadata: %+v", req.Messages)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"听起来不错"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()
	a := TRPC{Client: server.Client(), Providers: map[string]Provider{"test": {server.URL, "local"}}}
	_, err := a.Generate(context.Background(), Target{"test", "chat", ""}, []Message{{Role: "system", Text: "群聊"}, {Role: "user", Text: "刚开始玩", Speaker: "青禾"}, {Role: "user", Text: "我也喜欢这个游戏", Speaker: "阿川"}}, 32)
	if err != nil {
		t.Fatal(err)
	}
}

func TestTimestampedSpeakerPrefixReachesProviderOnce(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if len(req.Messages) != 1 || req.Messages[0].Content != "[青禾 15:04]: 刚开始玩" {
			t.Errorf("duplicate speaker: %+v", req.Messages)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"嗯嗯"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()
	a := TRPC{Client: server.Client(), Providers: map[string]Provider{"test": {server.URL, "local"}}}
	_, err := a.Generate(t.Context(), Target{"test", "chat", ""}, []Message{{Role: "user", Text: "[青禾 15:04]: 刚开始玩", Speaker: "青禾"}}, 32)
	if err != nil {
		t.Fatal(err)
	}
	if StripSpeakerPrefix("[青禾 15:04]: 刚开始玩", "青禾") != "刚开始玩" {
		t.Fatal("query still contains speaker")
	}
}
