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

	"github.com/gin-gonic/gin"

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
	if w := do("GET", "/api/admin/status", "", "", nil, false); w.Code != 401 || w.Header().Get("WWW-Authenticate") != "" {
		t.Fatal("API must reject without a browser Basic challenge", w.Code, w.Header())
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
	w = do("GET", "/api/auth/session", "", "", nil, true)
	var basicSession struct {
		Token string `json:"csrf_token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &basicSession)
	if basicSession.Token == "" || basicSession.Token == session.Token {
		t.Fatal("missing independent Basic token")
	}
	if w = do("POST", "/api/auth/logout", `{}`, basicSession.Token, nil, true); w.Code != 200 {
		t.Fatal("Basic write failed", w.Code)
	}
	w = do("GET", "/api/auth/session", "", "", cookie, true)
	var combinedSession struct {
		Token string `json:"csrf_token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &combinedSession)
	if combinedSession.Token != session.Token {
		t.Fatal("Basic overrode Cookie session")
	}
	if w = do("POST", "/api/auth/logout", `{}`, basicSession.Token, cookie, true); w.Code != 403 {
		t.Fatal("Cookie request accepted mismatched Basic token", w.Code)
	}
	if w = do("POST", "/api/auth/logout", `{}`, session.Token, cookie, true); w.Code != 200 {
		t.Fatal("logout failed")
	}
	if w = do("GET", "/api/admin/status", "", "", cookie, false); w.Code != 401 {
		t.Fatal("logged-out cookie reused")
	}
	if w = do("POST", "/api/auth/logout", `{}`, basicSession.Token, cookie, true); w.Code != 200 {
		t.Fatal("invalid Cookie prevented Basic fallback", w.Code)
	}
}

func TestExpiredCookieFallsBackToBasic(t *testing.T) {
	a := newAdminAuth("admin", "test-password")
	a.sessions["expired"] = adminSession{CSRF: "expired-token", Expires: time.Now().Add(-time.Minute)}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/api/auth/session", nil)
	c.Request.AddCookie(&http.Cookie{Name: "lunarvow_session", Value: "expired"})
	c.Request.SetBasicAuth("admin", "test-password")
	if token, ok := a.credentials(c); !ok || token != a.basicCSRF {
		t.Fatal("expired Cookie blocked Basic fallback")
	}
	if _, exists := a.sessions["expired"]; exists {
		t.Fatal("expired session was retained")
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
