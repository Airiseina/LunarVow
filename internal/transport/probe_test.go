package transport

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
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
	g := model.New(ledger, adapter, bindings, map[string]bool{"test": true})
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
	if w.Code != 200 || len(result.Results) != 6 || ledger.calls.Load() != 2 || adapter.max.Load() != 2 {
		t.Fatal("deduplication/concurrency", w.Code, len(result.Results), ledger.calls.Load(), adapter.max.Load())
	}
}
