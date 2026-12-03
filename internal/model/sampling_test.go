package model

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTRPCSamplingOptionsReachProvider(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			for key, want := range map[string]float64{"temperature": 0.9, "presence_penalty": 0.3, "frequency_penalty": -0.4} {
				got, ok := body[key]
				if enabled {
					if !ok || got != want {
						t.Errorf("%s: %v", key, got)
					}
				} else if ok {
					t.Errorf("unset %s emitted", key)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"好呀"},"finish_reason":"stop"}]}`))
		}))
		a := TRPC{Client: server.Client(), Providers: map[string]Provider{"test": {server.URL, "test-key"}}}
		s := Sampling{}
		if enabled {
			s = NewSampling(0.9, 0.3, -0.4)
		}
		if _, err := a.GenerateWithOptions(t.Context(), Target{Provider: "test", Model: "chat"}, []Message{{Role: "user", Text: "嗨"}}, 32, s); err != nil {
			t.Fatal(err)
		}
		server.Close()
	}
}

type samplingCapture struct {
	options, plain int
	last           Sampling
}

func (a *samplingCapture) Generate(_ context.Context, target Target, _ []Message, _ int) (Result, error) {
	a.plain++
	if target.Model == "route" {
		return Result{Text: `{"kind":"chat"}`}, nil
	}
	if target.Model == "rsi" {
		return Result{Text: `{"body":"不要连续用反问句结尾","generic":true}`}, nil
	}
	return Result{Text: "普通输出"}, nil
}
func (a *samplingCapture) GenerateWithOptions(_ context.Context, _ Target, _ []Message, _ int, s Sampling) (Result, error) {
	a.options++
	a.last = s
	return Result{Text: "聊天输出"}, nil
}
func TestSamplingOnlyAppliesToChatPurpose(t *testing.T) {
	a := &samplingCapture{}
	g := New(&roleLedger{}, a, Uniform(Target{"test", "chat", ""}), map[string]bool{"test": true})
	g.ChatSampling = NewSampling(0.9, 0, 0)
	for _, purpose := range []string{"chat", "memory", "vision", "briefing", "probe", "plugin", "route", "rsi"} {
		_, err := g.generate(t.Context(), Call{Role: "chat", Purpose: purpose, Target: Target{"test", purpose, ""}}, []Message{{Role: "user", Text: "输入"}}, 32, 1, time.Second, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	if a.options != 1 || a.plain != 7 || a.last.Temperature == nil || *a.last.Temperature != 0.9 {
		t.Fatal("sampling escaped chat purpose", a)
	}
	if s := NewSampling(0, 0, 0); s != (Sampling{}) {
		t.Fatal("zero options were not omitted")
	}
}
