package transport

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/app"
	"lunarvow/internal/qq"
)

func TestForwardPushAuthenticationAndValidation(t *testing.T) {
	var received []qq.ForwardRequest
	h := NewHTTP(app.StatusService{}, "admin", "test-password", slog.New(slog.NewTextHandler(io.Discard, nil)), Options{Push: &ForwardAdmin{
		AdminID: "10001", Send: func(_ context.Context, r qq.ForwardRequest) qq.ForwardResult {
			received = append(received, r)
			if r.TargetID == "20002" {
				return qq.ForwardResult{State: "not_sent", Code: "target_unavailable"}
			}
			return qq.ForwardResult{State: "confirmed", Code: "ok", Receipt: "forward-id", FallbackUsed: true}
		},
	}})
	do := func(method, path, body, token string, basic bool, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", token)
		if basic {
			r.SetBasicAuth("admin", "test-password")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	const path = "/api/admin/push/forward"
	const body = `{"nodes":[{"name":"插件","text":"摘要","images":["https://example.com/a.gif?size=2","base64://aGk="]}],"fallback_text":"简版"}`
	if w := do("POST", path, body, "", false, nil); w.Code != 401 {
		t.Fatal("unauthenticated push", w.Code)
	}
	if w := do("POST", path, body, "", true, nil); w.Code != 403 {
		t.Fatal("Basic bypassed CSRF", w.Code)
	}
	var session struct {
		Token string `json:"csrf_token"`
	}
	w := do("GET", "/api/auth/session", "", "", true, nil)
	if json.Unmarshal(w.Body.Bytes(), &session) != nil || session.Token == "" {
		t.Fatal("no Basic CSRF token")
	}
	for _, payload := range []string{
		`{`, `{"kind":"temp","target_id":"10001","fallback_text":"x"}`,
		`{"kind":"group","nodes":[{"text":"x"}]}`, `{"target_id":"0","fallback_text":"x"}`,
		`{"target_id":123,"fallback_text":"x"}`, `{"nodes":[{"name":"empty"}]}`,
		`{"nodes":[{"images":["file:///etc/passwd"]}]}`, `{}`,
	} {
		if w := do("POST", path, payload, session.Token, true, nil); w.Code != 400 {
			t.Fatal("bad payload accepted", w.Code, payload)
		}
	}
	if len(received) != 0 {
		t.Fatal("invalid or unauthorized request reached sender")
	}
	w = do("POST", path, body, session.Token, true, nil)
	var result qq.ForwardResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.State != "confirmed" || result.Receipt != "forward-id" || !result.FallbackUsed {
		t.Fatal(w.Code, w.Body.String())
	}
	if len(received) != 1 || received[0].Kind != "dm" || received[0].TargetID != "10001" || len(received[0].Nodes[0].Images) != 2 {
		t.Fatal("default admin or images lost", received)
	}
	w = do("POST", "/api/auth/login", `{"username":"admin","password":"test-password"}`, "", false, nil)
	if w.Code != 200 || len(w.Result().Cookies()) != 1 || json.Unmarshal(w.Body.Bytes(), &session) != nil {
		t.Fatal("cookie login failed")
	}
	cookie := w.Result().Cookies()[0]
	if w := do("POST", path, body, "wrong", false, cookie); w.Code != 403 {
		t.Fatal("cookie bypassed CSRF")
	}
	w = do("POST", path, `{"kind":"group","target_id":"30001","fallback_text":"纯文本"}`, session.Token, false, cookie)
	if w.Code != 200 || len(received) != 2 || len(received[1].Nodes) != 0 {
		t.Fatal("cookie or text-only push failed", w.Code)
	}
	w = do("POST", path, `{"target_id":"20002","fallback_text":"不可投递"}`, session.Token, false, cookie)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"code":"target_unavailable"`) {
		t.Fatal("target rejection lost", w.Code, w.Body.String())
	}
}

func TestForwardPushOutlivesGlobalWriteTimeout(t *testing.T) {
	h := NewHTTP(app.StatusService{}, "admin", "test-password", slog.New(slog.NewTextHandler(io.Discard, nil)), Options{Push: &ForwardAdmin{
		AdminID: "10001", Send: func(ctx context.Context, _ qq.ForwardRequest) qq.ForwardResult {
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) < 40*time.Second {
				t.Error("push inherited ordinary API timeout")
			}
			time.Sleep(80 * time.Millisecond)
			return qq.ForwardResult{State: "confirmed", Code: "ok", Receipt: "123"}
		},
	}})
	server := httptest.NewUnstartedServer(h)
	server.Config.WriteTimeout = 20 * time.Millisecond
	server.Start()
	defer server.Close()
	r, _ := http.NewRequestWithContext(t.Context(), "GET", server.URL+"/api/auth/session", nil)
	r.SetBasicAuth("admin", "test-password")
	response, err := server.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	var session struct {
		Token string `json:"csrf_token"`
	}
	err = json.NewDecoder(response.Body).Decode(&session)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	r, _ = http.NewRequestWithContext(t.Context(), "POST", server.URL+"/api/admin/push/forward", strings.NewReader(`{"fallback_text":"通知"}`))
	r.SetBasicAuth("admin", "test-password")
	r.Header.Set("X-CSRF-Token", session.Token)
	r.Header.Set("Content-Type", "application/json")
	response, err = server.Client().Do(r)
	if err != nil {
		t.Fatal("forward hit global HTTP write timeout", err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatal(response.StatusCode)
	}
}
