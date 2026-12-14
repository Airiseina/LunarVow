package transport

import (
	"bufio"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"

	"lunarvow/internal/app"
	"lunarvow/internal/model"
	"lunarvow/internal/store"
	"lunarvow/internal/telemetry"
	"lunarvow/internal/trace"
)

const executionPath = "/api/admin/executions"

func executionHandler(t *testing.T) http.Handler {
	t.Helper()
	rt, err := telemetry.Setup(t.Context(), telemetry.Config{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	return NewHTTP(app.StatusService{}, "admin", "test-password", slog.Default(), Options{Executions: rt.Projector})
}

func getExecution(h http.Handler, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", executionPath+path, nil)
	req.SetBasicAuth("admin", "test-password")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestExecutionAPI(t *testing.T) {
	h := executionHandler(t)
	for _, path := range []string{"", "/history", "/stream", "/missing"} {
		w := httptest.NewRecorder()
		ctx, cancel := context.WithCancel(t.Context())
		cancel() // An unprotected stream must fail the assertion instead of blocking the test.
		req := httptest.NewRequestWithContext(ctx, "GET", executionPath+path, nil)
		h.ServeHTTP(w, req)
		if w.Code != 401 {
			t.Fatal(path, w.Code)
		}
	}
	if w := getExecution(h, ""); w.Code != 200 || w.Body.String() != "[]" {
		t.Fatal(w.Code, w.Body.String())
	}
	if getExecution(h, "/missing").Code != 404 || getExecution(h, "/history").Code != 503 {
		t.Fatal("static history route or missing trace")
	}
	ctx, root := telemetry.Root(t.Context(), "chat.turn", "chat",
		attribute.StringSlice("event_ids", []string{"e1", "e2"}), attribute.String("thread_id", "th"),
		attribute.String("turn_id", "tu"), attribute.String("action_id", "ac"))
	id := root.SpanContext().TraceID().String()
	_, child := telemetry.Start(ctx, "llm.call", attribute.String("role", "chat"), attribute.String("provider", "local"), attribute.String("model", "m1"))
	telemetry.Fail(child, "bad_format", "invalid JSON")
	child.End()
	root.End()
	_, healthy := telemetry.Root(t.Context(), "qq.ingress", "chat")
	healthy.End()
	_, running := telemetry.Root(t.Context(), "qq.search", "search")
	defer running.End()
	for q, count := range map[string]int{
		"status=all": 3, "status=degraded": 1, "status=running": 1, "status=error": 0, "status=ok": 1, "limit=2": 2,
		"status=failed&category=chat&role=chat&provider=local&model=m1&event_id=e2&turn_id=tu&thread_id=th&action_id=ac&q=json&only_llm=true": 1,
		"category=chat&only_llm=1": 1, "category=other": 0, "role=other": 0, "provider=other": 0, "model=other": 0,
		"event_id=other": 0, "turn_id=other": 0, "thread_id=other": 0, "action_id=other": 0, "q=other": 0,
	} {
		w := getExecution(h, "?"+q)
		var rows []telemetry.TraceSummary
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != count {
			t.Fatalf("%s: %d %s", q, w.Code, w.Body)
		}
	}
	w := getExecution(h, "/"+id)
	var detail telemetry.TraceDetail
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &detail) != nil || detail.TraceID != id || len(detail.Spans) != 2 || detail.ErrorCode != "bad_format" {
		t.Fatal(w.Code, w.Body.String())
	}
	for range 250 {
		_, s := telemetry.Root(t.Context(), "qq.ingress", "chat")
		s.End()
	}
	for query, want := range map[string]int{"": 200, "?limit=999": 253} {
		var rows []telemetry.TraceSummary
		if err := json.Unmarshal(getExecution(h, query).Body.Bytes(), &rows); err != nil || len(rows) != want {
			t.Fatal(query, err, len(rows))
		}
	}
}

func TestExecutionHistory(t *testing.T) {
	r := gin.New()
	var filter store.ErrorCallFilter
	history := func(_ context.Context, f store.ErrorCallFilter) ([]model.Record, error) {
		filter = f
		start := time.Now()
		end := start.Add(16 * time.Millisecond)
		var rows []model.Record
		for _, id := range []int64{10, 9, 5, 3} {
			if f.BeforeID == 0 || id < f.BeforeID {
				rows = append(rows, model.Record{ID: id, Started: start, Finished: &end, HTTPStatus: 429, State: "error", Code: "busy", ErrorDetail: "rate limit Bearer abc1234",
					Usage: &model.Usage{Input: 2, Output: 1, Total: 3},
					Call: model.Call{Role: "chat", Operation: "chat.reply", Purpose: "chat", TraceID: "tr", EventID: "e1", TurnID: "tu", Attempt: 2,
						Target: model.Target{Provider: "local", Model: "m1"}}})
			}
		}
		return rows[:min(len(rows), f.Limit)], nil
	}
	registerExecutionAPI(r.Group("/api/admin", newAdminAuth("admin", "test-password").protect), telemetry.NewTraceProjector(), history)
	page := func(query string) errorPage {
		t.Helper()
		w := getExecution(r, "/history"+query)
		var p errorPage
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil || p.Items == nil || strings.Contains(w.Body.String(), "abc1234") {
			t.Fatal(w.Code, w.Body.String())
		}
		return p
	}
	p := page("?limit=2&role=chat&provider=local&operation=chat.reply&q=Rate")
	if filter != (store.ErrorCallFilter{Limit: 3, Role: "chat", Provider: "local", Operation: "chat.reply", Q: "Rate"}) || len(p.Items) != 2 || p.NextBeforeID != 9 {
		t.Fatal(filter, p)
	}
	item := p.Items[0]
	if item.ID != 10 || item.HTTPStatus != 429 || item.DurationMS != 16 || item.Model != "m1" || item.TraceID != "tr" || item.TotalTokens != 3 || !strings.Contains(item.ErrorDetail, "rate limit") {
		t.Fatal(item)
	}
	if last := page("?limit=2&before_id=9"); len(last.Items) != 2 || last.Items[0].ID != 5 || last.NextBeforeID != 0 {
		t.Fatal(last)
	}
	if empty := page("?before_id=3"); len(empty.Items) != 0 || empty.NextBeforeID != 0 || filter.Limit != 51 {
		t.Fatal(filter, empty)
	}
	page("?limit=999")
	if filter.Limit != 101 || getExecution(r, "/history?before_id=oops").Code != 400 {
		t.Fatal(filter)
	}
}

func TestExecutionStream(t *testing.T) {
	server := httptest.NewUnstartedServer(executionHandler(t))
	server.Config.WriteTimeout = 80 * time.Millisecond
	server.Start()
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", server.URL+executionPath+"/stream", nil)
	req.SetBasicAuth("admin", "test-password")
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" || resp.Header.Get("Cache-Control") != "no-cache" || resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatal(resp.StatusCode, resp.Header)
	}
	s := bufio.NewScanner(resp.Body)
	if !s.Scan() || s.Text() != ": connected" || !s.Scan() || s.Text() != "" {
		t.Fatal("handshake", s.Err())
	}
	_, root := telemetry.Root(t.Context(), "qq.ingress", "chat")
	root.End()
	var delta telemetry.Delta
	if !s.Scan() || s.Text() != "event: delta" || !s.Scan() || !strings.HasPrefix(s.Text(), "data: ") {
		t.Fatal("missing delta after write timeout", s.Text(), s.Err())
	}
	if json.Unmarshal([]byte(strings.TrimPrefix(s.Text(), "data: ")), &delta) != nil ||
		len(delta.Upserts) != 1 || delta.Upserts[0].TraceID != root.SpanContext().TraceID().String() ||
		!s.Scan() || s.Text() != "" {
		t.Fatal("delta after write timeout", s.Text(), s.Err())
	}
}

func TestExecutionHeartbeatsBeyondRequestTimeout(t *testing.T) {
	for _, path := range []string{executionPath + "/stream", "/api/admin/traces/stream"} {
		synctest.Test(t, func(t *testing.T) {
			h := NewHTTP(app.StatusService{}, "admin", "test-password", slog.Default(), Options{Executions: telemetry.NewTraceProjector(), Trace: trace.NewRing()})
			ctx, cancel := context.WithCancel(t.Context())
			req := httptest.NewRequestWithContext(ctx, "GET", path, nil)
			req.SetBasicAuth("admin", "test-password")
			w := httptest.NewRecorder()
			go h.ServeHTTP(w, req)
			time.Sleep(31 * time.Second)
			cancel()
			synctest.Wait()
			if strings.Count(w.Body.String(), ": heartbeat\n\n") != 2 {
				t.Fatal(path, w.Body.String())
			}
		})
	}
}
