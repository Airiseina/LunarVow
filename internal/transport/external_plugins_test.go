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
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

type pluginAPITestStore struct {
	pluginhost.ExternalRepository
	enabled, registered bool
	runs                map[string]store.ExternalRun
}

func (f *pluginAPITestStore) Register(_ context.Context, m store.ExternalManifest) (bool, error) {
	f.registered = true
	return f.enabled, nil
}
func (f *pluginAPITestStore) List(context.Context) ([]store.ExternalPlugin, error) {
	return []store.ExternalPlugin{{ExternalManifest: store.ExternalManifest{PluginID: "bili-cli"}, Enabled: f.enabled, Online: true}}, nil
}
func (f *pluginAPITestStore) Begin(_ context.Context, _ string, r store.ExternalRun) (store.ExternalRun, bool, error) {
	if !f.registered {
		return r, false, store.ErrPluginMissing
	}
	if !f.enabled {
		return r, false, store.ErrPluginDisabled
	}
	if old, ok := f.runs[r.IdempotencyKey]; ok {
		return old, true, nil
	}
	r.ID = 1
	r.State = "sending"
	f.runs[r.IdempotencyKey] = r
	return r, false, nil
}
func (f *pluginAPITestStore) Recipients(context.Context, string) ([]qq.PushRecipient, error) {
	return nil, nil
}
func (f *pluginAPITestStore) Finish(_ context.Context, _ string, r store.ExternalRun) error {
	f.runs[r.IdempotencyKey] = r
	return nil
}
func (f *pluginAPITestStore) Runs(context.Context, string) ([]store.ExternalRun, error) {
	result := []store.ExternalRun{}
	for _, r := range f.runs {
		result = append(result, r)
	}
	return result, nil
}
func (f *pluginAPITestStore) Operate(_ context.Context, _, op, _ string) error {
	f.enabled = op == "enable"
	return nil
}

type missingPluginAPIStore struct{ pluginhost.ExternalRepository }

func (missingPluginAPIStore) Operate(context.Context, string, string, string) error {
	return store.ErrPluginMissing
}
func (missingPluginAPIStore) SaveRecipient(context.Context, string, qq.PushRecipient) error {
	return store.ErrPluginMissing
}

func TestMissingExternalPluginOperationsReturn404(t *testing.T) {
	h := NewHTTP(app.StatusService{}, "admin", "test-password", slog.New(slog.NewTextHandler(io.Discard, nil)), Options{ExternalPlugins: &pluginhost.ExternalService{AdminID: "10001", Open: func(context.Context) (pluginhost.ExternalRepository, error) { return missingPluginAPIStore{}, nil }}})
	sessionReq := httptest.NewRequest("GET", "/api/auth/session", nil)
	sessionReq.SetBasicAuth("admin", "test-password")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, sessionReq)
	var session struct {
		Token string `json:"csrf_token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &session)
	for _, tc := range []struct{ path, body string }{
		{"/api/admin/plugins/missing", `{"operation":"delete"}`},
		{"/api/admin/plugins/missing/recipients", `{"kind":"group","target_id":"20001"}`},
	} {
		req := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		req.SetBasicAuth("admin", "test-password")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", session.Token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 404 || !strings.Contains(w.Body.String(), store.ErrPluginMissing.Error()) {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
	}
}
func TestExternalPluginAPIAuthenticationRegistrationAndIdempotency(t *testing.T) {
	repo := &pluginAPITestStore{enabled: true, runs: map[string]store.ExternalRun{}}
	sent := 0
	svc := &pluginhost.ExternalService{AdminID: "10001", Open: func(context.Context) (pluginhost.ExternalRepository, error) { return repo, nil }, Send: func(ctx context.Context, r qq.ForwardRequest) qq.ForwardResult {
		sent++
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) < 50*time.Second {
			t.Error("wrong plugin push timeout")
		}
		return qq.ForwardResult{State: "confirmed", Receipt: "123"}
	}}
	h := NewHTTP(app.StatusService{}, "admin", "test-password", slog.New(slog.NewTextHandler(io.Discard, nil)), Options{ExternalPlugins: svc})
	do := func(method, path, body, csrf string, basic bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if basic {
			r.SetBasicAuth("admin", "test-password")
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	const path = "/api/admin/plugins/bili-cli/push"
	const body = `{"trigger_kind":"manual","idempotency_key":"same","title":"视频","nodes":[{"text":"图文","images":["http://images:8888/a.gif"]}],"summary_json":{"title":"视频"}}`
	if w := do("POST", path, body, "", false); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := do("POST", path, body, "", true); w.Code != 403 {
		t.Fatal(w.Code)
	}
	w := do("GET", "/api/auth/session", "", "", true)
	var session struct {
		Token string `json:"csrf_token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &session)
	if w = do("POST", path, body, session.Token, true); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = do("POST", "/api/admin/plugins/register", `{"plugin_id":"bili-cli","name":"视频","version":"1.0.0","capabilities":["push_forward"]}`, session.Token, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, duplicate := range []bool{false, true} {
		w = do("POST", path, body, session.Token, true)
		var result pluginhost.PluginPushResult
		_ = json.Unmarshal(w.Body.Bytes(), &result)
		if w.Code != 200 || result.Duplicate != duplicate || result.State != "completed" {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if sent != 1 {
		t.Fatal("duplicate delivered", sent)
	}
	w = do("GET", "/api/admin/plugins", "", "", true)
	if !strings.Contains(w.Body.String(), `"builtin":[]`) || !strings.Contains(w.Body.String(), `"external":[`) {
		t.Fatal(w.Body.String())
	}
	w = do("GET", "/api/admin/plugins/bili-cli/runs", "", "", true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"confirmed"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	_ = do("POST", "/api/admin/plugins/bili-cli", `{"operation":"disable"}`, session.Token, true)
	w = do("POST", path, body, session.Token, true)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "插件已在管理面板停用") {
		t.Fatal(w.Code, w.Body.String())
	}
	if sent != 1 {
		t.Fatal("disabled plugin sent")
	}
	for _, bad := range []string{`{}`, `{"trigger_kind":"manual","fallback_text":"x","summary_json":{"images":["base64://aGk="]}}`} {
		if w = do("POST", path, bad, session.Token, true); w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
func TestExternalPluginPushExtendsServerWriteDeadline(t *testing.T) {
	repo := &pluginAPITestStore{enabled: true, registered: true, runs: map[string]store.ExternalRun{}}
	h := NewHTTP(app.StatusService{}, "admin", "test-password", slog.New(slog.NewTextHandler(io.Discard, nil)), Options{ExternalPlugins: &pluginhost.ExternalService{AdminID: "10001", Open: func(context.Context) (pluginhost.ExternalRepository, error) { return repo, nil }, Send: func(context.Context, qq.ForwardRequest) qq.ForwardResult {
		time.Sleep(80 * time.Millisecond)
		return qq.ForwardResult{State: "confirmed"}
	}}})
	server := httptest.NewUnstartedServer(h)
	server.Config.WriteTimeout = 20 * time.Millisecond
	server.Start()
	defer server.Close()
	do := func(method, path, body, token string) *http.Response {
		r, _ := http.NewRequestWithContext(t.Context(), method, server.URL+path, strings.NewReader(body))
		r.SetBasicAuth("admin", "test-password")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", token)
		response, err := server.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	response := do("GET", "/api/auth/session", "", "")
	var session struct {
		Token string `json:"csrf_token"`
	}
	_ = json.NewDecoder(response.Body).Decode(&session)
	response.Body.Close()
	response = do("POST", "/api/admin/plugins/bili-cli/push", `{"trigger_kind":"manual","fallback_text":"test"}`, session.Token)
	defer response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatal(response.StatusCode)
	}
}
