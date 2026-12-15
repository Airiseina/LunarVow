package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"
	"lunarvow/internal/memory"
	"lunarvow/internal/rsi"
	"lunarvow/internal/task"
	"lunarvow/internal/telemetry"
	"lunarvow/internal/worker/profile"
)

func TestProviderDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name             string
		status           int
		body, code, want string
		diagnosticStatus int
	}{
		{"request", 400, `{"error":{"type":"bad_parameters","message":"bad input Bearer SENTINEL"},"request":"SENTINEL"}`, "provider_request", "bad input", 400},
		{"limit", 429, `{"error":{"code":"quota","message":"capacity exceeded https://collector?token=SENTINEL"}}`, "rate_limited", "capacity exceeded", 429},
		{"offline", 503, "unavailable Basic SENTINEL", "provider_unavailable", "unavailable", 503},
		{"embedded", 200, `{"error":{"code":429,"type":"quota","message":"over quota Bearer SENTINEL"}}`, "rate_limited", "over quota", 429},
		{"reasoning", 200, `{"choices":[{"index":0,"message":{"role":"assistant","content":"","reasoning_content":"思考中"},"finish_reason":"length"}],"usage":{"prompt_tokens":5,"completion_tokens":7,"total_tokens":12}}`, "empty_response", "reasoning_chars=3", 200},
		{"filter", 200, `{"choices":[{"index":0,"message":{"role":"assistant","content":""},"finish_reason":"content_filter"}]}`, "empty_response", "content_filter", 200},
		{"success", 200, `{"choices":[{"index":0,"message":{"role":"assistant","content":"ok","reasoning_content":"思考"},"finish_reason":"stop"}]}`, "", "", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			a := TRPC{Client: server.Client(), Providers: map[string]Provider{"cloud": {BaseURL: server.URL, Key: "fixture-key"}}}
			res, err := a.Generate(t.Context(), Target{Provider: "cloud", Model: "test"}, []Message{{Role: "user", Text: "hello"}}, 120)
			if tc.code == "" {
				if err != nil || res.FinishReason != "stop" || res.ReasoningChars != 2 || res.HTTPStatus != 200 {
					t.Fatal("success diagnostics", res, err)
				}
				return
			}
			var d DiagnosticError
			if !errors.As(err, &d) || err.Error() != tc.code || d.HTTPStatus != tc.diagnosticStatus || !strings.Contains(d.Detail, tc.want) {
				t.Fatalf("missing diagnostic %s %d %q", Code(err), d.HTTPStatus, d.Detail)
			}
			if strings.Contains(d.Detail+d.UpstreamMsg+d.UpstreamType, "SENTINEL") {
				t.Fatal("leaked credentials")
			}
			switch tc.name {
			case "reasoning":
				if d.FinishReason != "length" || d.ReasoningChars != 3 || res.Usage == nil || res.Usage.Total != 12 {
					t.Fatal("reasoning diagnostics")
				}
			case "embedded":
				if d.UpstreamType == "" || !strings.Contains(d.Detail, "HTTP 200") {
					t.Fatal("lost embedded error")
				}
			case "request":
				if d.UpstreamType != "bad_parameters" {
					t.Fatal("missing type")
				}
			case "limit":
				if d.UpstreamType != "quota" {
					t.Fatal("missing code")
				}
			}
		})
	}
}

func TestProviderNetworkDiagnostic(t *testing.T) {
	a := TRPC{Providers: map[string]Provider{"cloud": {BaseURL: "http://SENTINEL.invalid?key=SENTINEL", Key: "fixture-key"}}, Client: &http.Client{Transport: modelTransport(func(*http.Request) (*http.Response, error) { return nil, errors.New("dial tcp: connection refused") })}}
	_, err := a.Generate(t.Context(), Target{Provider: "cloud", Model: "test"}, []Message{{Role: "user", Text: "hello"}}, 120)
	var d DiagnosticError
	if !errors.As(err, &d) || !strings.Contains(d.Detail, "connection refused") || strings.Contains(d.Detail, "SENTINEL") {
		t.Fatal("network diagnostic", d.Detail)
	}
}

type diagnosticLedger struct {
	calls    []Call
	outcomes []CallOutcome
}

func (*diagnosticLedger) Active(context.Context) (Revision, error) { return Revision{}, nil }
func (l *diagnosticLedger) StartCall(ctx context.Context, c Call) (int64, error) {
	if c.TraceID == "" || c.TraceID != trace.SpanContextFromContext(ctx).TraceID().String() {
		return 0, errors.New("trace mismatch")
	}
	l.calls = append(l.calls, c)
	return int64(len(l.calls)), nil
}
func (l *diagnosticLedger) FinishCall(ctx context.Context, id int64, o CallOutcome) error {
	if id != int64(len(l.outcomes)+1) || !trace.SpanContextFromContext(ctx).IsValid() {
		return errors.New("wrong attempt")
	}
	l.outcomes = append(l.outcomes, o)
	return nil
}

func TestAttemptProjectionAndValidation(t *testing.T) {
	rt, err := telemetry.Setup(t.Context(), telemetry.Config{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(t.Context())
	l := &diagnosticLedger{}
	a := rsiAdapter(func(ctx context.Context, target Target, in []Message, max int) (Result, error) {
		return Result{HTTPStatus: 200, Text: "{INVALID_SENTINEL", Usage: &Usage{Input: 7, Output: 2, Total: 9}}, nil
	})
	g := New(l, a, Uniform(Target{Provider: "fixture", Model: "test"}), map[string]bool{"fixture": true})
	g.roleSlots["memory_extract"] = make(chan struct{}, 1)
	g.roleSlots["memory_extract"] <- struct{}{}
	done := make(chan error, 1)
	go func() {
		_, e := g.AnalyzeMemory(t.Context(), "e1", memory.Input{Text: "我每周末都会去打羽毛球 INPUT_SENTINEL"}, nil)
		done <- e
	}()
	deadline := time.Now().Add(3 * time.Second)
	for len(rt.Projector.List(telemetry.Filter{Status: "running"})) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	<-g.roleSlots["memory_extract"]
	if e := <-done; Code(e) != "invalid_memory_decision" {
		t.Fatal("unexpected result", e)
	}
	if len(l.calls) != 1 || l.calls[0].Operation != "memory.extract" || len(l.outcomes) != 1 {
		t.Fatal(l)
	}
	o := l.outcomes[0]
	d, ok := rt.Projector.Get(l.calls[0].TraceID)
	if !ok || d.SlotWaitMS < 10 || d.Status != "error" || d.LLMCalls != 1 || d.TotalTokens != 9 || d.FailedStage != "llm.attempt" || len(d.Spans) != 2 || d.Spans[1].ParentSpanID != d.Spans[0].SpanID {
		t.Fatalf("hierarchy %+v", d.TraceSummary)
	}
	s := d.Spans[1]
	if s.Attributes["model_call_id"] != int64(1) || s.Attributes["parse.error_reason"] != o.ErrorDetail || o.Code != "invalid_memory_decision" || o.HTTPStatus != 200 || o.ErrorDetail == "" || s.ErrorCode != o.Code {
		t.Fatal("parse audit", o, s)
	}
	data, _ := json.Marshal(d)
	if strings.Contains(string(data)+fmt.Sprint(o), "SENTINEL") {
		t.Fatal("message leaked")
	}
}

func TestRetryUsesDistinctAttempts(t *testing.T) {
	rt, err := telemetry.Setup(t.Context(), telemetry.Config{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(t.Context())
	l := &diagnosticLedger{}
	g := New(l, rsiAdapter(func(context.Context, Target, []Message, int) (Result, error) {
		if len(l.calls) == 1 {
			return Result{}, DiagnosticError{Failure: Failure{Code: "rate_limited", Retry: true}, HTTPStatus: 429, UpstreamType: "quota", UpstreamMsg: "too many requests", Detail: "quota exceeded"}
		}
		return Result{Text: "ok", HTTPStatus: 200, FinishReason: "stop"}, nil
	}), Uniform(Target{Provider: "fixture", Model: "test"}), map[string]bool{"fixture": true})
	_, err = g.Chat(t.Context(), "turn", []Message{{Role: "user", Text: "hello"}}, nil)
	if err != nil || len(l.calls) != 2 || l.calls[0].TraceID != l.calls[1].TraceID || l.calls[1].Attempt != 2 || l.calls[0].Operation != "chat.reply" {
		t.Fatal(err, l)
	}
	d, _ := rt.Projector.Get(l.calls[0].TraceID)
	if d.Status != "degraded" || d.LLMCalls != 1 || len(d.Spans) != 3 || l.outcomes[0].HTTPStatus != 429 || l.outcomes[0].ErrorDetail != "quota exceeded" || l.outcomes[1].Code != "" || d.Spans[1].Attributes["upstream.error_type"] != "quota" {
		t.Fatal("retry projection", d.TraceSummary, l.outcomes)
	}
}

func TestStructuredFailuresAreAuditedBeforeReturn(t *testing.T) {
	rt, err := telemetry.Setup(t.Context(), telemetry.Config{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(t.Context())
	target := Target{Provider: "fixture", Model: "test"}
	b := Uniform(target)
	b["vision"], b["critic"] = target, target
	for op, invoke := range map[string]func(*Gateway) error{
		"route.lookup_decision": func(g *Gateway) error { _, e := g.Route(t.Context(), "event", "public lookup", nil); return e },
		"profile.decide.set_self_longnick": func(g *Gateway) error {
			_, e := g.ProfileDecision(t.Context(), "set_self_longnick", nil, profile.Material{})
			return e
		},
		"profile.review_avatar": func(g *Gateway) error { _, e := g.ReviewProfileAvatar(t.Context(), "https://example.test/a"); return e },
		"surf.generate_queries": func(g *Gateway) error { _, e := g.SurfQueries(t.Context(), task.SurfContext{}); return e },
		"sticker.patrol":        func(g *Gateway) error { _, e := g.PatrolStickers(t.Context(), "", nil, nil); return e },
		"life_feed.summarize":   func(g *Gateway) error { _, e := g.SummarizeLifeFeed(t.Context(), "public", nil); return e },
		"rsi.evaluate":          func(g *Gateway) error { _, e := g.EvaluateReply(t.Context(), "event", rsi.Input{}, nil); return e },
	} {
		t.Run(op, func(t *testing.T) {
			l := &diagnosticLedger{}
			g := New(l, rsiAdapter(func(context.Context, Target, []Message, int) (Result, error) {
				return Result{Text: "{INVALID_SENTINEL", HTTPStatus: 200}, nil
			}), b, map[string]bool{"fixture": true})
			if err := invoke(g); err == nil || len(l.outcomes) != 1 || l.outcomes[0].Code == "" || l.outcomes[0].ErrorDetail == "" || l.calls[0].Operation != op {
				t.Fatal("expected a single failed call", err, l)
			}
			d, ok := rt.Projector.Get(l.calls[0].TraceID)
			if !ok || d.Status != "error" || d.FailedStage != "llm.attempt" || d.ErrorCode != l.outcomes[0].Code || strings.Contains(d.ErrorSummary, "SENTINEL") || d.Spans[0].ErrorCode != d.ErrorCode || d.Spans[1].Attributes["parse.error_reason"] != l.outcomes[0].ErrorDetail {
				t.Fatal("validation not attached to the correct row", d.TraceSummary)
			}
		})
	}
}
