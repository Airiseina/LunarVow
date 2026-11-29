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
	"lunarvow/internal/trace"
)

func TestCookieSessionCSRFAndBasicCompatibility(t *testing.T) {
	probe := func(context.Context) app.Check { return app.Check{State: "ready"} }
	h := NewHTTP(app.StatusService{Database: probe, QQ: probe, Model: probe}, "admin", "test-password", slog.New(slog.NewTextHandler(io.Discard, nil)))
	do := func(method, path, body, csrf string, cookie *http.Cookie, basic bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrf)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if basic {
			req.SetBasicAuth("admin", "test-password")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := do("GET", "/", "", "", nil, false); w.Code != 200 {
		t.Fatal("shell requires auth", w.Code)
	}
	if w := do("GET", "/api/admin/status", "", "", nil, false); w.Code != 401 {
		t.Fatal("unprotected status")
	}
	if w := do("POST", "/api/auth/login", `{"username":"admin","password":"wrong"}`, "", nil, false); w.Code != 401 {
		t.Fatal("bad login")
	}
	w := do("POST", "/api/auth/login", `{"username":"admin","password":"test-password"}`, "", nil, false)
	if w.Code != 200 || len(w.Result().Cookies()) != 1 {
		t.Fatal("login failed", w.Code)
	}
	cookie := w.Result().Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("session cookie attributes")
	}
	var session struct {
		Token string `json:"csrf_token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &session)
	if session.Token == "" {
		t.Fatal("missing CSRF token")
	}
	if w = do("GET", "/api/admin/status", "", "", cookie, false); w.Code != 200 {
		t.Fatal("session access failed")
	}
	for _, token := range []string{"", "wrong"} {
		if w = do("POST", "/api/auth/logout", `{}`, token, cookie, false); w.Code != 403 {
			t.Fatal("logout CSRF bypass")
		}
	}
	if w = do("GET", "/api/admin/status", "", "", nil, true); w.Code != 200 {
		t.Fatal("Basic compatibility failed")
	}
	if w = do("POST", "/api/auth/logout", `{}`, session.Token, cookie, false); w.Code != 200 {
		t.Fatal("logout failed")
	}
	if w = do("GET", "/api/admin/status", "", "", cookie, false); w.Code != 401 {
		t.Fatal("logged-out cookie reused")
	}
}

func TestSSEOutlivesServerWriteTimeout(t *testing.T) {
	ring := trace.NewRing()
	log := trace.New(io.Discard, "info", "text", ring)
	h := NewHTTP(app.StatusService{}, "admin", "test-password", log, Options{Trace: ring})
	server := httptest.NewUnstartedServer(h)
	server.Config.WriteTimeout = 80 * time.Millisecond
	server.Start()
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/api/admin/traces/stream", nil)
	req.SetBasicAuth("admin", "test-password")
	response, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 || !strings.Contains(response.Header.Get("Content-Security-Policy"), "connect-src 'self'") {
		t.Fatal("SSE/CSP response")
	}
	time.AfterFunc(180*time.Millisecond, func() { log.Info("超时之后仍可接收", "fact_key", "咖啡偏好") })
	buf := make([]byte, 4096)
	var received strings.Builder
	for !strings.Contains(received.String(), "咖啡偏好") {
		n, err := response.Body.Read(buf)
		received.Write(buf[:n])
		if err != nil {
			t.Fatal("stream closed at global WriteTimeout", err, received.String())
		}
	}
}
