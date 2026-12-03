package transport

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"lunarvow/internal/app"
	"lunarvow/internal/worker/briefing"
)

func TestBriefingIngestAuthIdempotentResponseAndBodyLimit(t *testing.T) {
	created := 0
	stored := map[string]briefing.IngestResult{}
	h := NewHTTP(app.StatusService{}, "admin", "test-password", slog.New(slog.NewTextHandler(io.Discard, nil)), Options{BriefingIngest: func(_ context.Context, input briefing.LocalEdition) (briefing.IngestResult, error) {
		if old, ok := stored[input.IdempotencyKey]; ok {
			old.Duplicate = true
			return old, nil
		}
		created++
		summary, _ := json.Marshal(input.Summary())
		if strings.Contains(string(summary), "images") {
			t.Error("archive includes image field")
		}
		result := briefing.IngestResult{RunID: int64(created), State: "sending"}
		stored[input.IdempotencyKey] = result
		return result, nil
	}})
	do := func(path, body, token string, basic bool) *httptest.ResponseRecorder {
		method := "POST"
		if path == "/api/auth/session" {
			method = "GET"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", token)
		if basic {
			r.SetBasicAuth("admin", "test-password")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	const path = "/api/admin/briefing/ingest"
	const input = `{"idempotency_key":"daily:1","title":"今日热点","trigger_kind":"scheduled","sections":[{"name":"要闻","items":[{"title":"新闻","lead":"导语","detail":"详情","urls":["https://example.org/a"],"images":["base64://aGk="]}]}]}`
	if w := do(path, input, "", false); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := do(path, input, "", true); w.Code != 403 {
		t.Fatal(w.Code)
	}
	var session struct {
		Token string `json:"csrf_token"`
	}
	w := do("/api/auth/session", "", "", true)
	if json.Unmarshal(w.Body.Bytes(), &session) != nil || session.Token == "" {
		t.Fatal("no CSRF")
	}
	if w := do(path, `{"idempotency_key":"invalid"}`, session.Token, true); w.Code != 400 {
		t.Fatal(w.Code)
	}
	w = do(path, input, session.Token, true)
	if w.Code != 202 || !strings.Contains(w.Body.String(), `"run_id":1`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = do(path, input, session.Token, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"duplicate":true`) || created != 1 {
		t.Fatal(w.Code, w.Body.String(), created)
	}
	large := strings.Replace(input, `"daily:1"`, `"large"`, 1)
	large = strings.Replace(large, `"详情"`, `"`+strings.Repeat("x", 9<<20)+`"`, 1)
	if w := do(path, large, session.Token, true); w.Code != 202 {
		t.Fatal("16MiB endpoint inherited small body limit", w.Code, w.Body.String())
	}
	tooLarge := strings.Replace(large, strings.Repeat("x", 9<<20), strings.Repeat("x", 17<<20), 1)
	if w := do(path, tooLarge, session.Token, true); w.Code != 400 {
		t.Fatal("oversize request accepted", w.Code)
	}
}
