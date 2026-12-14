package external

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func chatRequest(r *Runner, path, token, body string) *httptest.ResponseRecorder {
	q := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	q.Header.Set("Authorization", token)
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, q)
	return w
}

func TestChatToolsAuthenticationLimitsAndState(t *testing.T) {
	r := &Runner{BearerToken: "secret", Manifest: Manifest{ChatTriggers: []ChatTrigger{{ID: "identify"}}}}
	r.HandleChatTool = func(ctx context.Context, in ChatToolRequest) (ChatToolResponse, error) {
		if in.TriggerID != "identify" {
			t.Errorf("trigger: %q", in.TriggerID)
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 180*time.Second || time.Until(deadline) < 179*time.Second {
			t.Error("missing 180s deadline")
		}
		return ChatToolResponse{ReplyText: "结果", QuoteOrigin: true}, nil
	}
	for _, tc := range []struct {
		name, path, token, body string
		status                  int
	}{
		{"auth", "/chat-tools/identify", "", "{}", 401},
		{"unknown", "/chat-tools/missing", "Bearer secret", "{}", 404},
		{"ok", "/chat-tools/identify", "Bearer secret", "{}", 200},
		{"malformed", "/chat-tools/identify", "Bearer secret", "{", 400},
		{"oversize", "/chat-tools/identify", "Bearer secret", `{"text":"` + strings.Repeat("a", 8<<20) + `"}`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := chatRequest(r, tc.path, tc.token, tc.body)
			if w.Code != tc.status {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
		})
	}
	r.mu.Lock()
	r.configured = true
	r.enabled = false
	r.mu.Unlock()
	if w := chatRequest(r, "/chat-tools/identify", "Bearer secret", "{}"); w.Code != 409 {
		t.Fatal(w.Code)
	}
	r.HandleChatTool = nil
	if w := chatRequest(r, "/chat-tools/identify", "Bearer secret", "{}"); w.Code != 404 {
		t.Fatal(w.Code)
	}
	r.mu.Lock()
	r.enabled = true
	r.mu.Unlock()
	r.HandleChatTool = func(context.Context, ChatToolRequest) (ChatToolResponse, error) {
		return ChatToolResponse{}, errors.New("private exception")
	}
	if w := chatRequest(r, "/chat-tools/identify", "Bearer secret", "{}"); w.Code != 502 || strings.Contains(w.Body.String(), "private exception") {
		t.Fatal(w.Code, w.Body.String())
	}
	r.HandleChatTool = func(context.Context, ChatToolRequest) (ChatToolResponse, error) {
		return ChatToolResponse{ReplyText: strings.Repeat("a", 1<<20)}, nil
	}
	if w := chatRequest(r, "/chat-tools/identify", "Bearer secret", "{}"); w.Code != 502 {
		t.Fatal(w.Code)
	}
}

func TestChatToolRunsOutsideRunnerLock(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	r := &Runner{Manifest: Manifest{ChatTriggers: []ChatTrigger{{ID: "identify"}}}, HandleChatTool: func(ctx context.Context, _ ChatToolRequest) (ChatToolResponse, error) {
		entered <- struct{}{}
		select {
		case <-release:
			return ChatToolResponse{ReplyText: "ok"}, nil
		case <-ctx.Done():
			return ChatToolResponse{}, ctx.Err()
		}
	}}
	defer close(release)
	done := make(chan int, 2)
	for range 2 {
		go func() { done <- chatRequest(r, "/chat-tools/identify", "", "{}").Code }()
	}
	for range 2 {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("handler serialized by runner lock")
		}
	}
	configured := make(chan struct{})
	go func() {
		defer close(configured)
		q := httptest.NewRequest("PUT", "/config", strings.NewReader(`{"enabled":true,"config_version":1}`))
		r.Handler().ServeHTTP(httptest.NewRecorder(), q)
	}()
	select {
	case <-configured:
	case <-time.After(time.Second):
		t.Fatal("config blocked by handler")
	}
	release <- struct{}{}
	release <- struct{}{}
	for range 2 {
		if status := <-done; status != 200 {
			t.Fatal(status)
		}
	}
}

func TestChatToolAcceptsFiveMiBBase64(t *testing.T) {
	r := &Runner{Manifest: Manifest{ChatTriggers: []ChatTrigger{{ID: "identify"}}}, HandleChatTool: func(_ context.Context, in ChatToolRequest) (ChatToolResponse, error) {
		if len(in.ImageBase64) < 5<<20 {
			t.Error("image truncated")
		}
		return ChatToolResponse{ReplyText: "ok"}, nil
	}}
	raw, _ := json.Marshal(ChatToolRequest{ImageBase64: strings.Repeat("A", (5<<20)*4/3+4)})
	if w := chatRequest(r, "/chat-tools/identify", "", string(raw)); w.Code != 200 {
		t.Fatal(w.Code)
	}
}
