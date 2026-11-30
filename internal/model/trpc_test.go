package model

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

func TestTRPCStickerVisionRequest(t *testing.T) {
	const sample = "data:image/png;base64,c3ludGhldGlj"
	requests := make(chan bool, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string
			MaxTokens int `json:"max_tokens"`
			Stream    bool
			Messages  []struct {
				Role    string
				Content []struct {
					Type, Text string
					ImageURL   struct{ URL string } `json:"image_url"`
				}
			}
		}
		err := json.NewDecoder(r.Body).Decode(&req)
		requests <- err == nil && r.URL.Path == "/v1/chat/completions" && r.URL.Query().Get("api-version") == "2026-01" && r.Header.Get("Authorization") == "Bearer local-test" &&
			req.Model == "vision-test" && req.MaxTokens == 16 && !req.Stream &&
			len(req.Messages) == 1 && req.Messages[0].Role == "user" && len(req.Messages[0].Content) == 2 &&
			req.Messages[0].Content[0].Type == "text" && req.Messages[0].Content[0].Text == "建议一个标签" &&
			req.Messages[0].Content[1].Type == "image_url" &&
			req.Messages[0].Content[1].ImageURL.URL == sample
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"庆祝"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()
	a := TRPC{Client: server.Client(), Providers: map[string]Provider{"default": {BaseURL: server.URL + "/v1?api-version=2026-01", Key: "local-test"}}}
	result, err := a.Generate(context.Background(), Target{Provider: "default", Model: "vision-test"},
		[]Message{{Role: "user", Text: "建议一个标签", ImageData: sample}}, 16)
	if err != nil || result.Text != "庆祝" || result.Usage != nil {
		t.Fatalf("vision returned %q, %v", result.Text, err)
	}
	if !<-requests {
		t.Fatal("vision image was not sent as a separate input part")
	}
}

func TestTRPCProviderFailures(t *testing.T) {
	const private = `{"error":{"message":"provider-private-body"}}`
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   Failure
	}{
		{"unauthorized", 401, private, Failure{Code: "provider_auth"}},
		{"forbidden", 403, private, Failure{Code: "provider_auth"}},
		{"rate limit", 429, private, Failure{Code: "rate_limited", Retry: true}},
		{"unavailable", 503, private, Failure{Code: "provider_unavailable", Retry: true}},
		{"bad request", 400, private, Failure{Code: "provider_request"}},
		{"redirect", 302, private, Failure{Code: "provider_request"}},
		{"embedded status", 200, `{"error":{"code":429,"message":"provider-private-body"}}`, Failure{Code: "rate_limited", Retry: true}},
		{"embedded message", 200, private, Failure{Code: "provider_error"}},
		{"malformed", 200, "provider-private-body", Failure{Code: "provider_error"}},
		{"empty choices", 200, `{"choices":[]}`, Failure{Code: "empty_response"}},
		{"empty text", 200, `{"choices":[{"message":{"role":"assistant","content":" "}}]}`, Failure{Code: "empty_response"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if tc.status == http.StatusFound {
					w.Header().Set("Location", "/must-not-follow")
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer server.Close()
			client := server.Client()
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			a := TRPC{Client: client, Providers: map[string]Provider{"local": {BaseURL: server.URL + "/v1", Key: "test"}}}
			_, err := a.Generate(t.Context(), Target{"local", "chat", ""}, []Message{{Role: "user", Text: "hello"}}, 16)
			var f Failure
			if !errors.As(err, &f) || f != tc.want || err.Error() != tc.want.Code || attempts.Load() != 1 {
				t.Fatalf("failure = %v, attempts = %d, want %v in one attempt", err, attempts.Load(), tc.want)
			}
		})
	}
}

func TestTRPCDeadlineCancelsHTTP(t *testing.T) {
	stopped := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(stopped)
	}))
	defer server.Close()
	a := TRPC{Client: server.Client(), Providers: map[string]Provider{"local": {BaseURL: server.URL, Key: "test"}}}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err := a.Generate(ctx, Target{"local", "chat", ""}, []Message{{Role: "user", Text: "hello"}}, 16)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline returned %v", err)
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("provider did not observe HTTP cancellation")
	}
}

type modelTransport func(*http.Request) (*http.Response, error)

func (f modelTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTRPCCompatibleEndpointAndResponseReadTimeout(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "https://unused.invalid/v1")
	for _, tc := range []struct{ baseURL, endpoint string }{
		{"", "https://api.openai.com/v1/chat/completions"},
		{"http://127.0.0.1:8088/v1/", "http://127.0.0.1:8088/v1/chat/completions"},
	} {
		client := &http.Client{Transport: modelTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != tc.endpoint {
				t.Errorf("endpoint = %s, want %s", r.URL, tc.endpoint)
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(iotest.ErrReader(os.ErrDeadlineExceeded))}, nil
		})}
		a := TRPC{Client: client, Providers: map[string]Provider{"default": {BaseURL: tc.baseURL, Key: "test"}}}
		_, err := a.Generate(t.Context(), Target{"default", "chat", ""}, []Message{{Role: "user", Text: "hello"}}, 16)
		var f Failure
		if !errors.As(err, &f) || f != (Failure{Code: "timeout"}) {
			t.Fatalf("body timeout returned %v", err)
		}
	}
}
