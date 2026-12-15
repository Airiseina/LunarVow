package transport

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"lunarvow/internal/app"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/pluginrunner"
	"lunarvow/internal/store"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminTokenRotationUpdatesRunnerAndWarnsWithoutRollback(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "updated", true: "warning"}[failed], func(t *testing.T) {
			repo := &platformFake{plugins: map[string]store.ExternalPlugin{"demo": {ExternalManifest: store.ExternalManifest{PluginID: "demo"}, ManagedByRunner: true}}, tokens: map[string]string{store.PluginTokenHash("previous-token"): "demo"}}
			calls := 0
			runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != "/runner/v1/plugins/demo/callback" || r.Header.Get("Authorization") != "Bearer runner-control" {
					t.Error(r.URL)
				}
				var in pluginrunner.CallbackRequest
				if e := json.NewDecoder(r.Body).Decode(&in); e != nil || in.BotBaseURL != "http://bot:8080" {
					t.Error(in, e)
				}
				if id, e := repo.AuthenticatePlugin(r.Context(), in.PluginToken); e != nil || id != "demo" {
					t.Error("runner received wrong scoped token")
				}
				if failed {
					w.WriteHeader(503)
				} else {
					w.Write([]byte(`{}`))
				}
			}))
			defer runner.Close()
			svc := &pluginhost.ExternalService{Open: func(context.Context) (pluginhost.ExternalRepository, error) { return repo, nil }, CallbackURL: "http://bot:8080", Runner: &pluginhost.RunnerClient{BaseURL: runner.URL, Token: "runner-control"}}
			h := NewHTTP(app.StatusService{}, "admin", "test-password", slog.New(slog.NewTextHandler(io.Discard, nil)), Options{ExternalPlugins: svc})
			get := httptest.NewRequest("GET", "/api/auth/session", nil)
			get.SetBasicAuth("admin", "test-password")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, get)
			var session struct {
				Token string `json:"csrf_token"`
			}
			_ = json.Unmarshal(w.Body.Bytes(), &session)
			req := httptest.NewRequest("POST", "/api/admin/plugins/demo/token", strings.NewReader(`{}`))
			req.SetBasicAuth("admin", "test-password")
			req.Header.Set("X-CSRF-Token", session.Token)
			w = httptest.NewRecorder()
			h.ServeHTTP(w, req)
			var out struct {
				PluginToken string `json:"plugin_token"`
				Warning     string `json:"warning"`
			}
			_ = json.Unmarshal(w.Body.Bytes(), &out)
			if w.Code != 200 || calls != 1 || out.PluginToken == "" || (out.Warning != "") != failed {
				t.Fatal(w.Code, calls, out.Warning)
			}
			if _, e := repo.AuthenticatePlugin(t.Context(), "previous-token"); e == nil {
				t.Fatal("old token still accepted")
			}
			if _, e := repo.AuthenticatePlugin(t.Context(), out.PluginToken); e != nil {
				t.Fatal("new token rolled back")
			}
		})
	}
}
