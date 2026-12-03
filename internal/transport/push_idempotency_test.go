package transport

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lunarvow/internal/app"
	"lunarvow/internal/qq"
)

func TestPushAPIConcurrentIdempotency(t *testing.T) {
	var sends atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	h := NewHTTP(app.StatusService{}, "admin", "test-password", slog.New(slog.NewTextHandler(io.Discard, nil)), Options{Push: &ForwardAdmin{AdminID: "10001", Send: func(context.Context, qq.ForwardRequest) qq.ForwardResult {
		sends.Add(1)
		close(started)
		<-release
		return qq.ForwardResult{State: "confirmed", Code: "receipt", Receipt: "123"}
	}}})
	r := httptest.NewRequest("GET", "/api/auth/session", nil)
	r.SetBasicAuth("admin", "test-password")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var session struct {
		Token string `json:"csrf_token"`
	}
	if json.Unmarshal(w.Body.Bytes(), &session) != nil || session.Token == "" {
		t.Fatal("no CSRF")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := httptest.NewRequest("POST", "/api/admin/push/forward", strings.NewReader(`{"idempotency_key":"daily:1","fallback_text":"hi"}`))
			r.SetBasicAuth("admin", "test-password")
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("X-CSRF-Token", session.Token)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"receipt":"123"`) {
				t.Error(w.Code, w.Body.String())
			}
		}()
	}
	<-started
	close(release)
	wg.Wait()
	if sends.Load() != 1 {
		t.Fatal("duplicate send", sends.Load())
	}
}

func TestForwardCacheCancellationRetryAndExpiry(t *testing.T) {
	cache := &forwardCache{}
	r := qq.ForwardRequest{IdempotencyKey: "one"}
	ctx, cancel := context.WithCancel(t.Context())
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	send := func(c context.Context, _ qq.ForwardRequest) qq.ForwardResult {
		calls.Add(1)
		close(started)
		<-release
		if c.Err() != nil {
			t.Error("request cancellation killed in-flight push")
		}
		return qq.ForwardResult{State: "unknown", Code: "receipt_not_observed"}
	}
	done := make(chan qq.ForwardResult, 1)
	go func() { done <- cache.send(ctx, r, send) }()
	<-started
	cancel()
	if got := <-done; got.State != "unknown" {
		t.Fatal(got)
	}
	close(release)
	got := cache.send(t.Context(), r, send)
	if got.State != "unknown" || calls.Load() != 1 {
		t.Fatal("uncertain retry resent", got, calls.Load())
	}
	cache.Lock()
	cache.entries["one"].expires = time.Now().Add(-time.Second)
	cache.Unlock()
	retry := func(context.Context, qq.ForwardRequest) qq.ForwardResult {
		calls.Add(1)
		return qq.ForwardResult{State: "not_sent", Code: "not_submitted"}
	}
	cache.send(t.Context(), r, retry)
	cache.send(t.Context(), r, retry)
	if calls.Load() != 3 {
		t.Fatal("not_submitted or TTL blocked retry", calls.Load())
	}
	r.IdempotencyKey = ""
	cache.send(t.Context(), r, retry)
	cache.send(t.Context(), r, retry)
	if calls.Load() != 5 {
		t.Fatal("empty key was deduplicated")
	}
}
