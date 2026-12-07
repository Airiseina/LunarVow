package transport

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lunarvow/internal/app"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/pluginrunner"
	"lunarvow/internal/store"
)

type storeAPIFake struct {
	*platformFake
	budget      func(context.Context)
	grantActors []string
}

func (f *storeAPIFake) Plugin(c context.Context, id string) (store.ExternalPlugin, error) {
	if f.budget != nil {
		f.budget(c)
	}
	return f.platformFake.Plugin(c, id)
}
func (f *storeAPIFake) List(context.Context) ([]store.ExternalPlugin, error) {
	out := []store.ExternalPlugin{}
	for _, p := range f.plugins {
		out = append(out, p)
	}
	return out, nil
}
func (f *storeAPIFake) UpdatePluginInstallMeta(_ context.Context, id, source string, rid *int64, managed bool, runtime string) error {
	p := f.plugins[id]
	p.InstallSource = source
	p.RegistryID = rid
	p.ManagedByRunner = managed
	p.InstalledRuntime = runtime
	f.plugins[id] = p
	return nil
}
func (f *storeAPIFake) UpdateEndpoint(_ context.Context, id, endpoint, token, version, source string) error {
	p := f.plugins[id]
	p.EndpointURL = endpoint
	p.EndpointToken = token
	p.Version = version
	p.InstallSource = source
	f.plugins[id] = p
	return nil
}
func (f *storeAPIFake) Operate(_ context.Context, id, op, actor string) error {
	p := f.plugins[id]
	if op == "delete" {
		delete(f.plugins, id)
	} else {
		p.Enabled = op == "enable"
		f.plugins[id] = p
	}
	return nil
}
func (f *storeAPIFake) GrantPluginCapabilities(_ context.Context, id string, grants []string, actor string) error {
	p := f.plugins[id]
	p.GrantedCapabilities = append([]string{}, grants...)
	f.plugins[id] = p
	f.grantActors = append(f.grantActors, actor)
	return nil
}

type registryAPIFake struct {
	mu     sync.Mutex
	regs   map[int64]store.PluginRegistry
	budget func(context.Context)
}

func (f *registryAPIFake) ListRegistries(c context.Context) ([]store.PluginRegistry, error) {
	if f.budget != nil {
		f.budget(c)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []store.PluginRegistry{}
	for _, r := range f.regs {
		out = append(out, r)
	}
	return out, nil
}
func (f *registryAPIFake) GetRegistry(c context.Context, id int64) (store.PluginRegistry, error) {
	if f.budget != nil {
		f.budget(c)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.regs[id]
	if !ok {
		return r, store.ErrPluginMissing
	}
	return r, nil
}
func (f *registryAPIFake) CreateRegistry(_ context.Context, r store.PluginRegistry) (store.PluginRegistry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r.ID = int64(len(f.regs) + 1)
	f.regs[r.ID] = r
	return r, nil
}
func (f *registryAPIFake) UpdateRegistry(_ context.Context, r store.PluginRegistry) (store.PluginRegistry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.regs[r.ID] = r
	return r, nil
}
func (f *registryAPIFake) DeleteRegistry(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.regs, id)
	return nil
}
func (f *registryAPIFake) SaveRegistryCache(_ context.Context, id int64, raw json.RawMessage, lastError string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.regs[id]
	if raw != nil {
		r.CachedIndex = raw
	}
	r.LastError = lastError
	f.regs[id] = r
	return nil
}

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (w *deadlineRecorder) SetWriteDeadline(d time.Time) error { w.deadline = d; return nil }
func TestPluginStoreAdminCRUDInstallUpgradeAndTimeouts(t *testing.T) {
	repo := &storeAPIFake{platformFake: &platformFake{plugins: map[string]store.ExternalPlugin{}, tokens: map[string]string{}}}
	regs := &registryAPIFake{regs: map[int64]store.PluginRegistry{}}
	var latest, installed atomic.Value
	latest.Store("1.0.0")
	installed.Store("1.0.0")
	var configCalls atomic.Int32
	var lifecycle atomic.Int32
	index := func() []byte {
		p := pluginhost.StoreEntry{PluginID: "demo", Name: "Demo", Version: latest.Load().(string), Runtime: "managed_binary", Capabilities: []string{"pull_read", "push_forward"}, RecommendedGrants: []string{"pull_read"}, Entrypoint: pluginrunner.Entrypoint{Binary: "demo"}, Artifacts: map[string]pluginhost.StoreArtifact{"linux/amd64": {URL: "http://artifact.test/demo.tar.gz", SHA256: strings.Repeat("1", 64), Size: 10}}}
		idx := pluginhost.StoreIndex{Plugins: map[string]pluginhost.StoreEntry{"demo": p}}
		idx.Meta.SchemaVersion = 1
		b, _ := json.Marshal(idx)
		return b
	}
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/runner/") && r.Header.Get("Authorization") != "Bearer control" {
			t.Error("control auth")
		}
		switch r.URL.Path {
		case "/index":
			w.Write(index())
		case "/runner/v1/health":
			json.NewEncoder(w).Encode(pluginrunner.Health{OK: true, Platform: "linux/amd64"})
		case "/runner/v1/plugins/demo/install":
			var in pluginrunner.InstallRequest
			json.NewDecoder(r.Body).Decode(&in)
			installed.Store(in.Version)
			json.NewEncoder(w).Encode(pluginrunner.InstallResult{PluginID: "demo", Version: in.Version, BearerToken: "outbound-token", Status: "running"})
		case "/p/demo/manifest":
			if r.Header.Get("Authorization") != "Bearer outbound-token" {
				t.Error("proxy bearer")
			}
			json.NewEncoder(w).Encode(store.ExternalManifest{PluginID: "demo", Name: "Demo", Version: installed.Load().(string), Capabilities: []string{"pull_read", "push_forward"}, ConfigSchema: map[string]store.PluginField{"topic": {Type: "string", Default: "news"}}})
		case "/p/demo/config":
			var sync pluginhost.PluginSync
			json.NewDecoder(r.Body).Decode(&sync)
			if slices.Contains(sync.GrantedCapabilities, "pull_read") {
				t.Error("self-granted pull_read")
			}
			configCalls.Add(1)
			w.Write([]byte(`{}`))
		case "/runner/v1/plugins/demo/start", "/runner/v1/plugins/demo/stop", "/runner/v1/plugins/demo":
			lifecycle.Add(1)
			w.Write([]byte(`{}`))
		case "/runner/v1/plugins/demo/logs":
			json.NewEncoder(w).Encode(pluginrunner.Logs{Status: "running", Lines: []string{"safe"}})
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer runner.Close()
	regs.regs[1] = store.PluginRegistry{ID: 1, Name: "Fixture", IndexURL: runner.URL + "/index", Enabled: true}
	ext := &pluginhost.ExternalService{Open: func(context.Context) (pluginhost.ExternalRepository, error) { return repo, nil }}
	svc := &pluginhost.StoreService{External: ext, Registries: regs, Runner: &pluginhost.RunnerClient{BaseURL: runner.URL, Token: "control"}}
	handler := NewHTTP(app.StatusService{}, "admin", "test-password", slog.New(slog.NewTextHandler(io.Discard, nil)), Options{ExternalPlugins: ext, PluginStore: svc})
	csrf := ""
	request := func(method, path, body string, includeCSRF bool) *deadlineRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.SetBasicAuth("admin", "test-password")
		r.Header.Set("Content-Type", "application/json")
		if includeCSRF {
			r.Header.Set("X-CSRF-Token", csrf)
		}
		w := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		handler.ServeHTTP(w, r)
		return w
	}
	var session struct {
		Token string `json:"csrf_token"`
	}
	w := request("GET", "/api/auth/session", "", false)
	json.Unmarshal(w.Body.Bytes(), &session)
	csrf = session.Token
	if w = request("POST", "/api/admin/plugin-store/sync", `{}`, false); w.Code != 403 {
		t.Fatal("CSRF bypass", w.Code)
	}
	expected := 20
	budget := func(ctx context.Context) {
		d, ok := ctx.Deadline()
		remaining := time.Until(d)
		if !ok || remaining < time.Duration(expected-1)*time.Second || remaining > time.Duration(expected)*time.Second {
			t.Errorf("budget %v, want %ds", remaining, expected)
		}
	}
	regs.budget = budget
	repo.budget = budget
	for _, tc := range []struct{ method, path, body string }{{"GET", "/api/admin/plugin-store/registries", ""}, {"POST", "/api/admin/plugin-store/registries", `{"name":"Local","index_url":"http://registry.local/index?key=a"}`}, {"PUT", "/api/admin/plugin-store/registries/2", `{"name":"Renamed","index_url":"http://registry.local/new","enabled":false}`}, {"DELETE", "/api/admin/plugin-store/registries/2", ""}} {
		if w = request(tc.method, tc.path, tc.body, true); w.Code != 200 {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	expected = 30
	if w = request("POST", "/api/admin/plugin-store/sync", `{}`, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("POST", "/api/admin/plugin-store/prepare", `{"registry_id":1,"plugin_id":"demo"}`, true)
	var preview pluginhost.InstallPreview
	if json.Unmarshal(w.Body.Bytes(), &preview) != nil || preview.StageToken == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	expected = 90
	body, _ := json.Marshal(pluginhost.ConfirmInstall{StageToken: preview.StageToken, GrantedCapabilities: []string{"push_forward"}})
	w = request("POST", "/api/admin/plugin-store/confirm", string(body), true)
	if w.Code != 200 || time.Until(w.deadline) < 89*time.Second {
		t.Fatal(w.Code, w.Body.String(), w.deadline)
	}
	p := repo.plugins["demo"]
	if !p.ManagedByRunner || slices.Contains(p.GrantedCapabilities, "pull_read") {
		t.Fatal(p)
	}
	p.ConfigValues["topic"] = "keep"
	p.GrantedCapabilities = append(p.GrantedCapabilities, "life_feed")
	repo.plugins["demo"] = p
	latest.Store("2.0.0")
	w = request("POST", "/api/admin/plugins/demo/upgrade", `{}`, true)
	if w.Code != 200 || time.Until(w.deadline) < 89*time.Second {
		t.Fatal(w.Code, w.Body.String(), w.deadline)
	}
	p = repo.plugins["demo"]
	if p.Version != "2.0.0" || p.ConfigValues["topic"] != "keep" || !slices.Equal(p.GrantedCapabilities, []string{"push_forward"}) || configCalls.Load() < 2 || !slices.Equal(repo.grantActors, []string{"admin:admin"}) {
		t.Fatal(p)
	}
	expected = 30
	w = request("POST", "/api/admin/plugin-store/prepare", `{"registry_id":1,"plugin_id":"demo"}`, true)
	if json.Unmarshal(w.Body.Bytes(), &preview) != nil || w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	expected = 90
	body, _ = json.Marshal(map[string]any{"stage_token": preview.StageToken, "granted_capabilities": []string{}, "actor": "spoofed"})
	w = request("POST", "/api/admin/plugin-store/confirm", string(body), true)
	if w.Code != 200 || len(repo.plugins["demo"].GrantedCapabilities) != 0 || !slices.Equal(repo.grantActors, []string{"admin:admin", "admin:admin"}) {
		t.Fatal(w.Code, w.Body.String(), repo.grantActors)
	}
	expected = 20
	for _, op := range []string{"disable", "enable", "delete"} {
		w = request("POST", "/api/admin/plugins/demo", `{"operation":"`+op+`","purge_data":true}`, true)
		if w.Code != 200 {
			t.Fatal(op, w.Code, w.Body.String())
		}
	}
	if lifecycle.Load() != 3 {
		t.Fatal(lifecycle.Load())
	}
}
