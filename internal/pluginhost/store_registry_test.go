package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"lunarvow/internal/pluginrunner"
	"lunarvow/internal/store"
)

type registryFake struct {
	RegistryRepository
	mu   sync.Mutex
	regs map[int64]store.PluginRegistry
}

func (f *registryFake) ListRegistries(context.Context) ([]store.PluginRegistry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []store.PluginRegistry{}
	for _, r := range f.regs {
		out = append(out, r)
	}
	return out, nil
}
func (f *registryFake) GetRegistry(_ context.Context, id int64) (store.PluginRegistry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.regs[id]
	if !ok {
		return r, store.ErrPluginMissing
	}
	return r, nil
}
func (f *registryFake) SaveRegistryCache(_ context.Context, id int64, raw json.RawMessage, lastError string) error {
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

type installFake struct {
	InstallRepository
	mu          sync.Mutex
	plugins     map[string]store.ExternalPlugin
	createErr   error
	grantActors []string
	readHook    func() error
	tokenHash   string
}

func (f *installFake) Plugin(ctx context.Context, id string) (store.ExternalPlugin, error) {
	if err := ctx.Err(); err != nil {
		return store.ExternalPlugin{}, err
	}
	if f.readHook != nil {
		if err := f.readHook(); err != nil {
			return store.ExternalPlugin{}, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.plugins[id]
	if !ok {
		return p, store.ErrPluginMissing
	}
	return p, nil
}
func (f *installFake) List(context.Context) ([]store.ExternalPlugin, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []store.ExternalPlugin{}
	for _, p := range f.plugins {
		out = append(out, p)
	}
	return out, nil
}
func (f *installFake) CreatePlugin(_ context.Context, m store.ExternalManifest, token string, grants []string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createErr != nil {
		return "", f.createErr
	}
	if _, ok := f.plugins[m.PluginID]; ok {
		return "", store.ErrPluginConflict
	}
	f.plugins[m.PluginID] = store.ExternalPlugin{ExternalManifest: m, ConfigValues: map[string]any{}, Enabled: true, EndpointToken: token, GrantedCapabilities: grants}
	f.tokenHash = store.PluginTokenHash("fixture-plugin-token")
	return "fixture-plugin-token", nil
}
func (f *installFake) UpdatePluginInstallMeta(_ context.Context, id, source string, rid *int64, managed bool, runtime string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.plugins[id]
	p.InstallSource = source
	p.RegistryID = rid
	p.ManagedByRunner = managed
	p.InstalledRuntime = runtime
	f.plugins[id] = p
	return nil
}
func (f *installFake) UpdateEndpoint(_ context.Context, id, endpoint, token, version, source string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.plugins[id]
	p.EndpointURL = endpoint
	p.EndpointToken = token
	p.Version = version
	p.InstallSource = source
	f.plugins[id] = p
	return nil
}
func (f *installFake) UpdateManifest(_ context.Context, m store.ExternalManifest, v map[string]any, version int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.plugins[m.PluginID]
	m.Mode = p.Mode
	m.EndpointURL = p.EndpointURL
	p.ExternalManifest = m
	p.ConfigValues = v
	f.plugins[m.PluginID] = p
	return nil
}
func (f *installFake) HeartbeatPlugin(context.Context, string, string, string, *[]string) error {
	return nil
}
func (f *installFake) GrantPluginCapabilities(_ context.Context, id string, grants []string, actor string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.plugins[id]
	p.GrantedCapabilities = append([]string{}, grants...)
	f.plugins[id] = p
	f.grantActors = append(f.grantActors, actor)
	return nil
}
func (f *installFake) RotatePluginToken(context.Context, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokenHash = store.PluginTokenHash("rotated-fixture-token")
	return "rotated-fixture-token", nil
}
func (f *installFake) Operate(_ context.Context, id, op, actor string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.plugins[id]
	if op == "delete" {
		delete(f.plugins, id)
	} else {
		p.Enabled = op == "enable"
		f.plugins[id] = p
	}
	return nil
}
func fixtureEntry() StoreEntry {
	return StoreEntry{PluginID: "demo", Name: "Demo", Version: "1.0.0", Runtime: "local_pull", Capabilities: []string{"push_forward", "pull_read"}, RecommendedGrants: []string{"pull_read"}, Entrypoint: pluginrunner.Entrypoint{Binary: "demo"}, Artifacts: map[string]StoreArtifact{}}
}
func entryIndex(p StoreEntry) []byte {
	idx := StoreIndex{Plugins: map[string]StoreEntry{p.PluginID: p}}
	idx.Meta.SchemaVersion = 1
	raw, _ := json.Marshal(idx)
	return raw
}
func fixtureStore() (*StoreService, *registryFake, *installFake) {
	regs := &registryFake{regs: map[int64]store.PluginRegistry{1: {ID: 1, Name: "Fixture", Enabled: true, CachedIndex: entryIndex(fixtureEntry())}}}
	repo := &installFake{plugins: map[string]store.ExternalPlugin{}}
	ext := &ExternalService{Open: func(context.Context) (ExternalRepository, error) { return repo, nil }}
	return &StoreService{Registries: regs, External: ext}, regs, repo
}
func TestStoreSyncCacheAndGracefulNoRunner(t *testing.T) {
	s, regs, _ := fixtureStore()
	bad := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if bad {
			w.Write([]byte(`{"$meta":{"schema_version":2}}`))
		} else {
			w.Write(entryIndex(fixtureEntry()))
		}
	}))
	defer srv.Close()
	r := regs.regs[1]
	r.IndexURL = srv.URL
	regs.regs[1] = r
	results, e := s.Sync(t.Context(), 1)
	if e != nil || len(results) != 1 || results[0].Error != "" {
		t.Fatal(results, e)
	}
	old, _ := regs.GetRegistry(t.Context(), 1)
	bad = true
	results, e = s.Sync(t.Context(), 1)
	if e != nil || results[0].Error == "" {
		t.Fatal(results, e)
	}
	current, _ := regs.GetRegistry(t.Context(), 1)
	if string(current.CachedIndex) != string(old.CachedIndex) {
		t.Fatal("failed sync destroyed usable cache")
	}
	catalog, e := s.Catalog(t.Context())
	if e != nil || len(catalog.Plugins) != 1 || catalog.RunnerError == "" || !catalog.Plugins[0].Compatible {
		t.Fatal(catalog, e)
	}
	p := fixtureEntry()
	p.Runtime = "managed_binary"
	r = regs.regs[1]
	r.CachedIndex = entryIndex(p)
	regs.regs[1] = r
	preview, e := s.PrepareStoreInstall(t.Context(), PrepareInstall{RegistryID: 1, PluginID: "demo"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.ConfirmStoreInstall(t.Context(), ConfirmInstall{StageToken: preview.StageToken}); !errors.Is(e, ErrRunnerUnavailable) {
		t.Fatal(e)
	}
}
func TestStorePreviewConfirmNeverAutoGrantsAndRejectsConflicts(t *testing.T) {
	s, _, repo := fixtureStore()
	preview, e := s.PrepareStoreInstall(t.Context(), PrepareInstall{RegistryID: 1, PluginID: "demo"})
	if e != nil {
		t.Fatal(e)
	}
	if !slices.Contains(preview.RecommendedGrants, "pull_read") {
		t.Fatal(preview)
	}
	out, e := s.ConfirmStoreInstall(t.Context(), ConfirmInstall{StageToken: preview.StageToken, GrantedCapabilities: []string{"push_forward"}})
	if e != nil || out.PluginToken == "" {
		t.Fatal(out, e)
	}
	p, _ := repo.Plugin(t.Context(), "demo")
	if slices.Contains(p.GrantedCapabilities, "pull_read") || !slices.Contains(p.Capabilities, "pull_read") {
		t.Fatal("declaration self-authorized", p)
	}
	if _, e = s.ConfirmStoreInstall(t.Context(), ConfirmInstall{StageToken: preview.StageToken}); e == nil {
		t.Fatal("stage replay accepted")
	}
	p.InstallSource = "manual"
	repo.plugins["demo"] = p
	if _, e = s.PrepareStoreInstall(t.Context(), PrepareInstall{RegistryID: 1, PluginID: "demo"}); e == nil {
		t.Fatal("cross-source overwrite accepted")
	}
	p.InstallSource = "registry"
	p.Version = "2.0.0"
	repo.plugins["demo"] = p
	if _, e = s.PrepareStoreInstall(t.Context(), PrepareInstall{RegistryID: 1, PluginID: "demo"}); e == nil {
		t.Fatal("downgrade accepted")
	}
	delete(repo.plugins, "demo")
	s.BuiltinIDs = func(context.Context) ([]string, error) { return []string{"demo"}, nil }
	if _, e = s.PrepareStoreInstall(t.Context(), PrepareInstall{RegistryID: 1, PluginID: "demo"}); !errors.Is(e, store.ErrPluginBuiltin) {
		t.Fatal(e)
	}
}
func TestStageTTLBoundAndConfirmRechecksSource(t *testing.T) {
	s, _, repo := fixtureStore()
	for i := 0; i < 16; i++ {
		if _, e := s.PrepareStoreInstall(t.Context(), PrepareInstall{RegistryID: 1, PluginID: "demo"}); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := s.PrepareStoreInstall(t.Context(), PrepareInstall{RegistryID: 1, PluginID: "demo"}); e == nil {
		t.Fatal("stage table is unbounded")
	}
	for k, st := range s.stages {
		st.Expires = time.Now().Add(-time.Second)
		s.stages[k] = st
		if _, e := s.ConfirmStoreInstall(t.Context(), ConfirmInstall{StageToken: k}); e == nil {
			t.Fatal("expired preview accepted")
		}
	}
	preview, e := s.PrepareStoreInstall(t.Context(), PrepareInstall{RegistryID: 1, PluginID: "demo"})
	if e != nil {
		t.Fatal(e)
	}
	repo.plugins["demo"] = store.ExternalPlugin{ExternalManifest: store.ExternalManifest{PluginID: "demo", Version: "1.0.0"}, InstallSource: "manual"}
	if _, e = s.ConfirmStoreInstall(t.Context(), ConfirmInstall{StageToken: preview.StageToken}); e == nil {
		t.Fatal("confirm failed to recheck source")
	}
}
func TestSemanticVersions(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		cmp  int
	}{{"1.10.0", "1.9.0", 1}, {"v2.0.0", "2.0.0", 0}, {"2.0.0-alpha.2", "2.0.0-alpha.10", -1}, {"1.0.0", "1.0.0-rc.1", 1}, {"1.0.0+build", "1.0.0", 0}} {
		c, e := compareVersion(tc.a, tc.b)
		if c != tc.cmp || e != nil {
			t.Fatal(tc, c, e)
		}
	}
	for _, v := range []string{"1.0", "01.0.0", "1.0.0-01"} {
		if _, e := compareVersion(v, "1.0.0"); e == nil {
			t.Fatal(v)
		}
	}
}
func TestRunnerClientDeletePreservesQueryAndAuthentication(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" || r.URL.Path != "/prefix/runner/v1/plugins/demo" || r.URL.Query().Get("tenant") != "a" || r.URL.Query().Get("purge_data") != "true" || r.Header.Get("Authorization") != "Bearer control" {
			t.Error(r.Method, r.URL, r.Header)
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	r := RunnerClient{BaseURL: srv.URL + "/prefix?tenant=a", Token: "control"}
	if e := r.Operate(t.Context(), "demo", "delete", true); e != nil {
		t.Fatal(e)
	}
}
func TestManagedUpgradePersistsExplicitGrantsAndPreservesConfig(t *testing.T) {
	s, regs, repo := fixtureStore()
	p := fixtureEntry()
	p.Runtime = "managed_binary"
	p.Version = "2.0.0"
	p.Artifacts = map[string]StoreArtifact{"linux/amd64": {URL: "http://artifact.test/a.tar.gz", SHA256: strings.Repeat("1", 64), Size: 10}}
	r := regs.regs[1]
	r.CachedIndex = entryIndex(p)
	regs.regs[1] = r
	rid := int64(1)
	repo.plugins["demo"] = store.ExternalPlugin{ExternalManifest: store.ExternalManifest{PluginID: "demo", Name: "Demo", Version: "1.0.0", Mode: "http", Capabilities: []string{"push_forward"}}, InstallSource: "registry", RegistryID: &rid, ManagedByRunner: true, InstalledRuntime: "managed_binary", Enabled: true, GrantedCapabilities: []string{"push_forward"}, ConfigValues: map[string]any{"topic": "keep"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		repo.mu.Lock()
		repo.mu.Unlock()
		switch r.URL.Path {
		case "/runner/v1/health":
			json.NewEncoder(w).Encode(pluginrunner.Health{OK: true, Platform: "linux/amd64"})
		case "/runner/v1/plugins/demo/install":
			var in pluginrunner.InstallRequest
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.BotBaseURL == "" || store.PluginTokenHash(in.PluginToken) != repo.tokenHash {
				t.Error("Runner credential differs from committed token hash")
			}
			json.NewEncoder(w).Encode(pluginrunner.InstallResult{PluginID: "demo", Version: "2.0.0", BearerToken: "outbound-test-token", Status: "running"})
		case "/p/demo/manifest":
			json.NewEncoder(w).Encode(store.ExternalManifest{PluginID: "demo", Name: "Demo", Version: "2.0.0", Capabilities: p.Capabilities})
		case "/p/demo/config":
			var sync PluginSync
			json.NewDecoder(r.Body).Decode(&sync)
			if sync.ConfigValues["topic"] != "keep" || !slices.Equal(sync.GrantedCapabilities, []string{"pull_read"}) {
				t.Error("config/grants overwritten", sync)
			}
			w.Write([]byte(`{}`))
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	s.Runner = &RunnerClient{BaseURL: srv.URL, Token: "control"}
	preview, e := s.PrepareStoreInstall(t.Context(), PrepareInstall{RegistryID: 1, PluginID: "demo"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.ConfirmStoreInstall(t.Context(), ConfirmInstall{StageToken: preview.StageToken, GrantedCapabilities: []string{"pull_read"}, Actor: "admin:review"}); e != nil {
		t.Fatal(e)
	}
	got, _ := repo.Plugin(t.Context(), "demo")
	if got.Version != "2.0.0" || got.ConfigValues["topic"] != "keep" || !slices.Equal(got.GrantedCapabilities, []string{"pull_read"}) || !slices.Equal(repo.grantActors, []string{"admin:review"}) {
		t.Fatal(got)
	}
}
