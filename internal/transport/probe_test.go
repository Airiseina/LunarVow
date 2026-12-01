package transport

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"lunarvow/internal/memory/retriever"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lunarvow/internal/app"
	"lunarvow/internal/model"
)

type probeLedger struct{ calls atomic.Int32 }

func (*probeLedger) Active(context.Context) (model.Revision, error) { return model.Revision{}, nil }
func (l *probeLedger) StartCall(context.Context, model.Call) (int64, error) {
	return int64(l.calls.Add(1)), nil
}
func (*probeLedger) FinishCall(context.Context, int64, string, *model.Usage) error { return nil }

type parallelProbeAdapter struct{ active, max atomic.Int32 }

func (a *parallelProbeAdapter) Generate(ctx context.Context, _ model.Target, _ []model.Message, budget int) (model.Result, error) {
	if budget != 128 {
		return model.Result{}, model.Failure{Code: "wrong_budget"}
	}
	n := a.active.Add(1)
	defer a.active.Add(-1)
	for {
		old := a.max.Load()
		if old >= n || a.max.CompareAndSwap(old, n) {
			break
		}
	}
	select {
	case <-ctx.Done():
		return model.Result{}, ctx.Err()
	case <-time.After(50 * time.Millisecond):
		return model.Result{Text: "OK"}, nil
	}
}
func TestProbeAPIDeduplicatesTargetsAndRunsThemConcurrently(t *testing.T) {
	ledger, adapter := &probeLedger{}, &parallelProbeAdapter{}
	bindings := model.Uniform(model.Target{Provider: "test", Model: "shared"})
	bindings["vision"] = model.Target{Provider: "test", Model: "optional"}
	bindings["critic"] = bindings["vision"]
	bindings["embedding"], bindings["reranker"] = bindings["chat"], bindings["chat"]
	var retrievalCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		retrievalCalls.Add(1)
		var body map[string]json.RawMessage
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid retrieval payload")
		}
		if r.URL.Path == "/embedding" {
			if !strings.Contains(string(body["input"]), "连通性测试") {
				t.Error("missing embedding probe input")
			}
			_, _ = io.WriteString(w, `{"data":[{"index":0,"embedding":[1,0]}]}`)
		} else {
			if r.URL.Path != "/reranker" || !strings.Contains(string(body["documents"]), "测试文档") {
				t.Error("wrong rerank probe")
			}
			_, _ = io.WriteString(w, `{"results":[{"index":0}]}`)
		}
	}))
	defer upstream.Close()
	g := model.New(ledger, adapter, bindings, map[string]bool{"test": true})
	g.Retrieval = func(_ context.Context, role string, target model.Target) (retriever.Remote, error) {
		return retriever.Remote{Endpoint: retriever.Endpoint{URL: upstream.URL + "/" + role, Model: target.Model}, Client: upstream.Client()}, nil
	}
	h := NewHTTP(app.StatusService{}, "admin", "fixture-password", slog.New(slog.NewTextHandler(io.Discard, nil)), Options{Models: &ModelAdmin{Gateway: g}})
	r := httptest.NewRequest("GET", "/api/auth/session", nil)
	r.SetBasicAuth("admin", "fixture-password")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var session struct {
		Token string `json:"csrf_token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &session)
	raw, _ := json.Marshal(map[string]any{"bindings": bindings})
	r = httptest.NewRequest("POST", "/api/admin/models/probe", strings.NewReader(string(raw)))
	r.SetBasicAuth("admin", "fixture-password")
	r.Header.Set("X-CSRF-Token", session.Token)
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var result struct {
		Results []model.ProbeResult `json:"results"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	if w.Code != 200 || len(result.Results) != 8 || ledger.calls.Load() != 2 || adapter.max.Load() != 2 || retrievalCalls.Load() != 2 {
		t.Fatal("deduplication/concurrency", w.Code, len(result.Results), ledger.calls.Load(), adapter.max.Load())
	}
	for _, probe := range result.Results {
		if probe.Role == "embedding" && (probe.Dimension != 2 || probe.State != "ok") {
			t.Fatalf("embedding result: %+v", probe)
		}
	}

}
