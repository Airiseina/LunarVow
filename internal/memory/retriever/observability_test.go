package retriever_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lunarvow/internal/memory/retriever"
	"lunarvow/internal/telemetry"
)

func TestRemoteProjection(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ok" {
			_, _ = io.WriteString(w, `{"data":[{"index":0,"embedding":[1,0]}]}`)
			return
		}
		w.WriteHeader(429)
		_, _ = io.WriteString(w, `{"error":{"type":"limited","message":"quota exhausted at https://gateway/path?sig=SENTINEL Bearer SENTINEL"},"input":"SENTINEL"}`)
	}))
	defer s.Close()
	rt, err := telemetry.Setup(t.Context(), telemetry.Config{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(t.Context())
	ctx, root := telemetry.Root(t.Context(), "test", "memory")
	r := retriever.Remote{Endpoint: retriever.Endpoint{URL: s.URL + "/ok", Model: "embed"}, Provider: "cloud", Client: s.Client()}
	if _, err = r.Embed(ctx, []string{"SENTINEL"}); err != nil {
		t.Fatal(err)
	}
	r.URL = s.URL + "/rate"
	r.Model = "rerank"
	_, err = r.Rank(ctx, "SENTINEL", []string{"SENTINEL"}, 1)
	var e retriever.ProviderError
	if !errors.As(err, &e) || e.Status != 429 || !strings.Contains(e.Reason, "quota exhausted") || strings.Contains(e.Reason, "SENTINEL") {
		t.Fatal("unsafe provider error", err)
	}
	root.End()
	d, _ := rt.Projector.Get(root.SpanContext().TraceID().String())
	data, _ := json.Marshal(d)
	if strings.Contains(string(data), "SENTINEL") || d.Operation != "retrieval.rerank" || d.LLMCalls != 2 || d.Model != "rerank" || len(d.Spans) != 3 || d.Spans[1].Name != "retrieval.embed" || d.Spans[1].Attributes["dim"] != int64(2) || d.Spans[2].Attributes["http.status_code"] != int64(429) || d.Spans[2].Attributes["upstream.error_message"] != e.Reason {
		t.Fatal(d.TraceSummary)
	}
}
