package search

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"lunarvow/internal/task"
	"lunarvow/internal/telemetry"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSearchFallbackTrace(t *testing.T) {
	rt, err := telemetry.Setup(t.Context(), telemetry.Config{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(t.Context())
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Query().Has("q") {
			return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`[{"Title":"Example","URL":"https://example.org","Snippet":"SENTINEL","Engine":"bing"}]`))}, nil
	})}
	f, err := NewFlow(t.Context(), &Fallback{Brave: &Brave{Client: client, Key: "SENTINEL"}, OpenSERP: &OpenSERP{Client: client, BaseURL: "http://local"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, root := telemetry.Root(t.Context(), "qq.search", "search")
	v, err := f.Invoke(ctx, Request{Query: "SENTINEL", Active: func(context.Context) bool { return true }})
	root.End()
	d, ok := rt.Projector.Get(root.SpanContext().TraceID().String())
	raw, _ := json.Marshal(d)
	if err != nil || v.Hits != 1 || !ok || d.Status != "degraded" || len(d.Spans) != 3 || d.Spans[1].Name != "search.brave" || d.Spans[2].Name != "search.openserp" || strings.Contains(string(raw), "SENTINEL") {
		t.Fatal("fallback trace", err, v.Hits, d.TraceSummary)
	}
}

func TestBraveUsesOnlyPublicQueryAndVettedSources(t *testing.T) {
	var calls int
	b := Brave{Key: "test-key", Client: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "api.search.brave.com" || r.URL.Scheme != "https" || r.URL.Query().Get("q") != "本周展览" ||
			r.Header.Get("X-Subscription-Token") != "test-key" || r.Method != http.MethodGet || r.Body != nil {
			t.Fatal("unexpected request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"web":{"results":[{"title":"A &amp; B","url":"https://example.org/a","description":"本周展览开幕"},{"url":"file:///tmp/doc"},{"url":"https://user:pass@example.org/"}]}}`))}, nil
	})}}
	hits, err := b.Search(context.Background(), "本周展览")
	if err != nil {
		t.Fatal(err)
	}
	body, urls := task.Evidence(hits)
	if calls != 1 || len(urls) != 1 || urls[0] != "https://example.org/a" || !strings.Contains(body, "A & B") || strings.Contains(body, "pass") || strings.Contains(body, "file:") {
		t.Fatalf("unexpected evidence %q %v", body, urls)
	}
	graph, err := NewFlow(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	_, err = graph.Invoke(context.Background(), Request{Query: "本周展览", Active: func(context.Context) bool { return false }})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal("revoked request reached the search service")
	}
}

type lookupFunc func(context.Context, string) ([]task.Hit, error)

func (f lookupFunc) Search(ctx context.Context, query string) ([]task.Hit, error) {
	return f(ctx, query)
}

func TestFlowRechecksPermissionAfterFetch(t *testing.T) {
	flow, err := NewFlow(t.Context(), lookupFunc(func(context.Context, string) ([]task.Hit, error) {
		return []task.Hit{{Title: "公开资料", URL: "https://example.org", Snippet: "资料摘要"}}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	var checks int
	reply, err := flow.Invoke(t.Context(), Request{Query: "展览", Active: func(context.Context) bool {
		checks++
		return checks == 1
	}})
	if !errors.Is(err, context.Canceled) || reply.Excerpts != "" || checks != 2 {
		t.Fatalf("revoked after fetch: reply=%v, err=%v, checks=%d", reply, err, checks)
	}
}

func TestFlowReturnsLookupErrorOrEmptyEvidence(t *testing.T) {
	wantErr := errors.New("lookup failed")
	flow, err := NewFlow(t.Context(), lookupFunc(func(_ context.Context, query string) ([]task.Hit, error) {
		if query == "fail" {
			return nil, wantErr
		}
		return nil, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"empty", "fail"} {
		t.Run(query, func(t *testing.T) {
			t.Parallel()
			reply, err := flow.Invoke(t.Context(), Request{Query: query, Active: func(context.Context) bool { return true }})
			if query == "fail" {
				if !errors.Is(err, wantErr) || reply.Excerpts != "" {
					t.Fatalf("lookup failure returned %v, %v", reply, err)
				}
			} else if err != nil || reply.Excerpts != "" || len(reply.Links) != 0 {
				t.Fatalf("empty lookup returned %v, %v", reply, err)
			}
		})
	}
}

func TestOpenSERPHandlesLargePayload(t *testing.T) {
	body := `{"results":[{"title":"结果 &amp; 1","url":"https://example.org/1","snippet":"摘要","engine":"baidu"}],"serp_features":"` + strings.Repeat("x", 512<<10) + `"}`
	o := OpenSERP{
		BaseURL: "http://openserp:7000",
		Engines: "baidu",
		Client: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})},
	}
	hits, err := o.Search(context.Background(), "测试")
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Title != "结果 & 1" || hits[0].Engine != "openserp/baidu" {
		t.Fatalf("unexpected hits: %+v", hits)
	}
}
