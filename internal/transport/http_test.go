package transport

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lunarvow/internal/app"
	"lunarvow/internal/qq"
)

func TestHealthReadinessAndAdminIsolation(t *testing.T) {
	fixed := func(state string) app.Probe {
		return func(context.Context) app.Check { return app.Check{State: state} }
	}
	status := app.StatusService{Database: fixed("unavailable"), QQ: fixed("offline"), Model: fixed("unavailable")}
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	h := NewHTTP(status, "operator", "test-console-password", log, Options{QQSummary: func(context.Context) (qq.Summary, error) {
		return qq.Summary{States: map[string]int64{"needs_attention": 1}}, nil
	}})
	do := func(h http.Handler, route string, authenticate bool) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, route, nil)
		if authenticate {
			r.SetBasicAuth("operator", "test-console-password")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if got := do(h, "/healthz", false).Code; got != 200 {
		t.Fatalf("health during database failure = %d", got)
	}
	if got := do(h, "/readyz", false).Code; got != 503 {
		t.Fatalf("readiness during database failure = %d", got)
	}
	for _, path := range []string{"/", "/api/admin/status", "/api/admin/qq"} {
		if got := do(h, path, false).Code; got != 401 {
			t.Fatalf("unauthenticated %s = %d", path, got)
		}
	}
	ledger := do(h, "/api/admin/qq", true)
	if ledger.Code != 200 || !strings.Contains(ledger.Body.String(), `"needs_attention":1`) {
		t.Fatal("authenticated ledger unavailable")
	}
	got := do(h, "/api/admin/status", true)
	want := `{"database":{"state":"unavailable"},"qq":{"state":"offline"},"model":{"state":"unavailable"}}`
	if got.Code != 200 || strings.TrimSpace(got.Body.String()) != want {
		t.Fatalf("authenticated status = %d %s", got.Code, got.Body.String())
	}
	status.Database = fixed("ready")
	h = NewHTTP(status, "operator", "test-console-password", log)
	if got := do(h, "/readyz", false).Code; got != 200 {
		t.Fatalf("readiness with only QQ/model degraded = %d", got)
	}
}
