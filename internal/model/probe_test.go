package model

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProbeReportsReasoningOnlyAndUses128Tokens(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Max int `json:"max_tokens"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Max != 128 {
			t.Error("wrong probe budget", in.Max)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":""},"finish_reason":"length"}],"usage":{"prompt_tokens":4,"completion_tokens":128,"total_tokens":132}}`))
	}))
	defer server.Close()
	l := &roleLedger{}
	g := New(l, TRPC{Client: server.Client(), Providers: map[string]Provider{"test": {server.URL, "fixture-key"}}}, nil, map[string]bool{"test": true})
	result, err := g.ProbeDetailed(context.Background(), Revision{}, Target{"test", "reasoning", ""}, "chat")
	if err != nil || result.State != "reasoning_only" || result.Message != "可连接（思考截断无正文）" || result.Usage == nil || result.Usage.Total != 132 {
		t.Fatal("reasoning-only connectivity", result, err)
	}
	// The same empty completion is still a generation error for normal chat.
	_, err = g.generate(context.Background(), Call{Role: "chat", Purpose: "chat", Target: Target{"test", "reasoning", ""}}, []Message{{Role: "user", Text: "hi"}}, 128, 1, 15e9, nil)
	if Code(err) != "empty_response" {
		t.Fatal("chat accepted empty completion", err)
	}
}
