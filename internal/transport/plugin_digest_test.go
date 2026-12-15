package transport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"lunarvow/internal/app"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/store"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestScopedPluginDigestAuthorizationContractAndDeadline(t *testing.T) {
	repo := &platformFake{plugins: map[string]store.ExternalPlugin{"demo": {ExternalManifest: store.ExternalManifest{PluginID: "demo", Capabilities: []string{"llm_digest"}}, Enabled: true}}, tokens: map[string]string{store.PluginTokenHash("scoped-fixture"): "demo"}}
	calls := 0
	fail := false
	svc := &pluginhost.ExternalService{Open: func(context.Context) (pluginhost.ExternalRepository, error) { return repo, nil }, Digest: func(ctx context.Context, in pluginhost.PluginDigestRequest) (pluginhost.PluginDigestResult, error) {
		calls++
		d, ok := ctx.Deadline()
		if !ok || time.Until(d) < 180*time.Second {
			t.Error("digest deadline", d)
		}
		if in.System != "custom" || in.User != "material" || in.MaxTokens != 512 || !in.JSONObject || in.Operation != "custom" {
			t.Error(in)
		}
		if fail {
			return pluginhost.PluginDigestResult{}, errors.New("scoped-fixture")
		}
		return pluginhost.PluginDigestResult{Text: `{"ok":true}`}, nil
	}}
	h := NewHTTP(app.StatusService{}, "admin", "test-password", slog.New(slog.NewTextHandler(io.Discard, nil)), Options{ExternalPlugins: svc})
	request := func(body, token string) *deadlineRecorder {
		r := httptest.NewRequest("POST", "/api/plugins/v1/digest", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		h.ServeHTTP(w, r)
		return w
	}
	body := `{"system":"custom","user":"material","max_tokens":512,"json_object":true,"operation":"custom"}`
	if w := request(body, "invalid"); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := request(body, "scoped-fixture"); w.Code != 403 || calls != 0 {
		t.Fatal(w.Code, calls)
	}
	p := repo.plugins["demo"]
	p.GrantedCapabilities = []string{"llm_digest"}
	repo.plugins["demo"] = p
	w := request(body, "scoped-fixture")
	var out pluginhost.PluginDigestResult
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != 200 || out.Text != `{"ok":true}` || time.Until(w.deadline) < 185*time.Second {
		t.Fatal(w.Code, w.Body.String(), w.deadline)
	}
	if w = request(`{"user":"`+strings.Repeat("a", 256<<10)+`"}`, "scoped-fixture"); w.Code != 400 || calls != 1 {
		t.Fatal(w.Code, calls)
	}
	fail = true
	w = request(body, "scoped-fixture")
	if w.Code < 400 || strings.Contains(w.Body.String(), "scoped-fixture") {
		t.Fatal(w.Code, w.Body.String())
	}
}
