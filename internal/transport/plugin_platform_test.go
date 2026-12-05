package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lunarvow/internal/app"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

type platformFake struct {
	pluginhost.PlatformRepository
	plugins  map[string]store.ExternalPlugin
	tokens   map[string]string
	commands map[string][]store.PluginCommand
	rotated  int
	runs     map[string]map[string]store.ExternalRun
}

func (f *platformFake) Recipients(context.Context, string) ([]qq.PushRecipient, error) {
	return nil, nil
}
func (f *platformFake) Begin(_ context.Context, id string, r store.ExternalRun) (store.ExternalRun, bool, error) {
	if f.runs == nil {
		f.runs = map[string]map[string]store.ExternalRun{}
	}
	if f.runs[id] == nil {
		f.runs[id] = map[string]store.ExternalRun{}
	}
	if old, ok := f.runs[id][r.IdempotencyKey]; ok {
		return old, true, nil
	}
	r.ID = int64(len(f.runs[id]) + 1)
	r.State = "sending"
	f.runs[id][r.IdempotencyKey] = r
	return r, false, nil
}
func (f *platformFake) Finish(_ context.Context, id string, r store.ExternalRun) error {
	f.runs[id][r.IdempotencyKey] = r
	return nil
}
func (f *platformFake) Runs(_ context.Context, id string) ([]store.ExternalRun, error) {
	out := []store.ExternalRun{}
	for _, r := range f.runs[id] {
		out = append(out, r)
	}
	return out, nil
}

func (f *platformFake) Plugin(_ context.Context, id string) (store.ExternalPlugin, error) {
	p, ok := f.plugins[id]
	if !ok {
		return p, store.ErrPluginMissing
	}
	return p, nil
}
func (f *platformFake) CreatePlugin(_ context.Context, m store.ExternalManifest, outbound string, granted []string) (string, error) {
	if _, exists := f.plugins[m.PluginID]; exists {
		return "", store.ErrPluginConflict
	}
	token := "fixture-token-" + m.PluginID
	f.tokens[store.PluginTokenHash(token)] = m.PluginID
	f.plugins[m.PluginID] = store.ExternalPlugin{ExternalManifest: m, Enabled: true, ConfigVersion: 1, ConfigValues: map[string]any{}, EndpointToken: outbound, GrantedCapabilities: granted}
	return token, nil
}
func (f *platformFake) AuthenticatePlugin(_ context.Context, token string) (string, error) {
	id, ok := f.tokens[store.PluginTokenHash(token)]
	if !ok {
		return "", errors.New("invalid token")
	}
	return id, nil
}
func (f *platformFake) RotatePluginToken(_ context.Context, id string) (string, error) {
	for k, v := range f.tokens {
		if v == id {
			delete(f.tokens, k)
		}
	}
	f.rotated++
	token := fmt.Sprintf("rotated-%d", f.rotated)
	f.tokens[store.PluginTokenHash(token)] = id
	return token, nil
}
func (f *platformFake) UpdateManifest(_ context.Context, m store.ExternalManifest, values map[string]any, _ int64) error {
	p := f.plugins[m.PluginID]
	m.Mode, m.EndpointURL = p.Mode, p.EndpointURL
	p.ExternalManifest = m
	p.ConfigValues = values
	p.ConfigVersion++
	f.plugins[m.PluginID] = p
	return nil
}
func (f *platformFake) SavePluginConfig(_ context.Context, id string, values map[string]any) (int64, error) {
	p := f.plugins[id]
	p.ConfigValues = values
	p.ConfigVersion++
	f.plugins[id] = p
	return p.ConfigVersion, nil
}
func (f *platformFake) HeartbeatPlugin(context.Context, string, string, string, *[]string) error {
	return nil
}
func (f *platformFake) QueuePluginCommand(_ context.Context, id, action string, payload json.RawMessage) (int64, error) {
	cid := int64(len(f.commands[id]) + 1)
	f.commands[id] = append(f.commands[id], store.PluginCommand{ID: cid, ActionID: action, Payload: payload, State: "queued"})
	return cid, nil
}
func (f *platformFake) ClaimPluginCommands(_ context.Context, id string) ([]store.PluginCommand, error) {
	var result []store.PluginCommand
	for i := range f.commands[id] {
		if f.commands[id][i].State == "queued" {
			f.commands[id][i].State = "running"
			result = append(result, f.commands[id][i])
		}
	}
	return result, nil
}
func (f *platformFake) FinishPluginCommand(_ context.Context, id string, cid int64, state, result string) error {
	for i := range f.commands[id] {
		if f.commands[id][i].ID == cid {
			f.commands[id][i].State = state
			f.commands[id][i].Result = result
			return nil
		}
	}
	return store.InputError("missing command")
}
func (f *platformFake) Commands(_ context.Context, id string) ([]store.PluginCommand, error) {
	return f.commands[id], nil
}
func TestPluginPlatformPullScopedTokenConfigAndCommands(t *testing.T) {
	repo := &platformFake{plugins: map[string]store.ExternalPlugin{}, tokens: map[string]string{}, commands: map[string][]store.PluginCommand{}}
	sent := 0
	service := &pluginhost.ExternalService{AdminID: "10001", Send: func(context.Context, qq.ForwardRequest) qq.ForwardResult {
		sent++
		return qq.ForwardResult{State: "confirmed", Receipt: "123"}
	}, Open: func(context.Context) (pluginhost.ExternalRepository, error) { return repo, nil }}
	h := NewHTTP(app.StatusService{}, "admin", "test-password", slog.New(slog.NewTextHandler(io.Discard, nil)), Options{ExternalPlugins: service})
	request := func(method, path, body, token, csrf string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		} else {
			r.SetBasicAuth("admin", "test-password")
		}
		r.Header.Set("X-CSRF-Token", csrf)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	var session struct {
		Token string `json:"csrf_token"`
	}
	w := request("GET", "/api/auth/session", "", "", "")
	_ = json.Unmarshal(w.Body.Bytes(), &session)
	for _, id := range []string{"demo-a", "demo-b"} {
		w = request("POST", "/api/admin/plugins", `{"plugin_id":"`+id+`","name":"Demo","mode":"pull"}`, "", session.Token)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "plugin_token") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	token := "fixture-token-demo-a"
	w = request("POST", "/api/plugins/v1/register", `{"plugin_id":"demo-a","name":"Demo","version":"1.0.0","config_schema":{"clock":{"type":"time","default":"21:00"},"enabled":{"type":"bool","default":true}},"actions":[{"id":"refresh","label":"刷新"}]}`, token, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "21:00") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("POST", "/api/plugins/v1/heartbeat", `{"plugin_id":"demo-b"}`, token, "")
	if w.Code != 403 {
		t.Fatal("cross-plugin token", w.Code)
	}
	w = request("PUT", "/api/admin/plugins/demo-a/config", `{"clock":"09:00","enabled":false}`, "", session.Token)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("PUT", "/api/admin/plugins/demo-a/config", `{"clock":null,"enabled":false}`, "", session.Token)
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"path":"clock"`) || !strings.Contains(w.Body.String(), `"field_errors"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("GET", "/api/admin/plugins/demo-a", "", "", session.Token)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"granted_capabilities"`) || strings.Contains(w.Body.String(), "endpoint_token") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("POST", "/api/admin/plugins/demo-a/actions/refresh", `{}`, "", session.Token)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("POST", "/api/plugins/v1/heartbeat", `{}`, token, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":false`) || !strings.Contains(w.Body.String(), `"action_id":"refresh"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("POST", "/api/plugins/v1/commands/1/finish", `{"state":"completed","result":"done"}`, "fixture-token-demo-b", "")
	if w.Code != 400 {
		t.Fatal("cross-plugin receipt accepted", w.Code)
	}
	w = request("POST", "/api/plugins/v1/commands/1/finish", `{"state":"completed","result":"done"}`, token, "")
	if w.Code != 200 || repo.commands["demo-a"][0].State != "completed" {
		t.Fatal(w.Code, w.Body.String())
	}
	for range 2 {
		w = request("POST", "/api/plugins/v1/push", `{"trigger_kind":"manual","idempotency_key":"once","fallback_text":"hello"}`, token, "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if sent != 1 {
		t.Fatal("scoped push lost idempotency", sent)
	}
	w = request("GET", "/api/plugins/v1/runs?plugin_id=demo-b", "", token, "")
	if w.Code != 403 {
		t.Fatal("cross-plugin runs exposed", w.Code)
	}
	w = request("GET", "/api/plugins/v1/runs", "", token, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"confirmed"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("POST", "/api/admin/plugins/demo-a/token", `{}`, "", session.Token)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("POST", "/api/plugins/v1/heartbeat", `{}`, token, "")
	if w.Code != 401 {
		t.Fatal("rotated token stayed valid", w.Code)
	}
}

func TestPluginConnectConflictsReturn409(t *testing.T) {
	repo := &platformFake{plugins: map[string]store.ExternalPlugin{}, tokens: map[string]string{}}
	builtins, err := pluginhost.New(store.Plugins{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	reserved := builtins.RegisteredIDs()[0]
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(store.ExternalManifest{PluginID: reserved, Name: "Collision", Version: "1"})
	}))
	defer remote.Close()
	s := &pluginhost.ExternalService{Open: func(context.Context) (pluginhost.ExternalRepository, error) { return repo, nil }, HTTPClient: remote.Client()}
	h := NewHTTP(app.StatusService{}, "admin", "test-password", slog.New(slog.NewTextHandler(io.Discard, nil)), Options{ExternalPlugins: s, Plugins: builtins})
	request := func(method, path, body, csrf string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.SetBasicAuth("admin", "test-password")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	var auth struct {
		Token string `json:"csrf_token"`
	}
	_ = json.Unmarshal(request("GET", "/api/auth/session", "", "").Body.Bytes(), &auth)
	for _, body := range []string{`{"plugin_id":"` + reserved + `","name":"Conflict","mode":"pull"}`, `{"mode":"http","endpoint_url":"` + remote.URL + `"}`} {
		w := request("POST", "/api/admin/plugins", body, auth.Token)
		if w.Code != 409 || !strings.Contains(w.Body.String(), "插件 ID 已被内置插件使用") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if len(repo.plugins) != 0 {
		t.Fatal("reserved ID created a slot")
	}
	body := `{"plugin_id":"new-demo","name":"Demo","mode":"pull"}`
	if w := request("POST", "/api/admin/plugins", body, auth.Token); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request("POST", "/api/admin/plugins", body, auth.Token); w.Code != 409 || !strings.Contains(w.Body.String(), "插件 ID 已存在") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestPluginPlatformHTTPConnectConfigureAndAction(t *testing.T) {
	configured, acted := false, false
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("version") != "2" || r.Header.Get("Authorization") != "Bearer fixture-outbound" {
			t.Error("lost query or outbound auth")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/manifest":
			_, _ = w.Write([]byte(`{"plugin_id":"http-demo","name":"HTTP Demo","version":"1.0.0","config_schema":{"value":{"type":"int","default":3}},"actions":[{"id":"refresh","label":"刷新"}]}`))
		case "/config":
			configured = true
			_, _ = w.Write([]byte(`{}`))
		case "/actions/refresh":
			acted = true
			_, _ = w.Write([]byte(`{"state":"completed","result":"ready"}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer remote.Close()
	repo := &platformFake{plugins: map[string]store.ExternalPlugin{}, tokens: map[string]string{}, commands: map[string][]store.PluginCommand{}}
	s := pluginhost.ExternalService{Open: func(context.Context) (pluginhost.ExternalRepository, error) { return repo, nil }, HTTPClient: remote.Client()}
	token, sync, err := s.Connect(t.Context(), pluginhost.PluginConnect{ExternalManifest: store.ExternalManifest{Mode: "http", EndpointURL: remote.URL + "?version=2"}, BearerToken: "fixture-outbound"})
	if err != nil || token == "" || sync.PluginID != "http-demo" {
		t.Fatal(token, sync, err)
	}
	if _, err = s.Configure(t.Context(), "http-demo", map[string]any{"value": 4.0}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.PluginAction(t.Context(), "http-demo", "refresh", nil); err != nil {
		t.Fatal(err)
	}
	if !configured || !acted || repo.commands["http-demo"][0].State != "completed" {
		t.Fatal(configured, acted, repo.commands)
	}
}
