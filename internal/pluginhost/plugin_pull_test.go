package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"lunarvow/internal/store"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type pullRepo struct {
	PlatformRepository
	LifeRepository
	mu    sync.Mutex
	p     store.ExternalPlugin
	feeds map[string]store.LifeFeed
}

func (r *pullRepo) Plugin(context.Context, string) (store.ExternalPlugin, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.p, nil
}
func (r *pullRepo) List(context.Context) ([]store.ExternalPlugin, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return []store.ExternalPlugin{r.p}, nil
}
func (r *pullRepo) HeartbeatPlugin(context.Context, string, string, string, *[]string) error {
	return nil
}
func (r *pullRepo) LifeConfig(context.Context) (store.LifeFeedConfig, error) {
	return store.LifeFeedConfig{Enabled: true}, nil
}
func (r *pullRepo) AddLifeFeed(_ context.Context, _ string, f store.LifeFeed) (int64, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, duplicate := r.feeds[f.IdempotencyKey]
	r.feeds[f.IdempotencyKey] = f
	return 1, duplicate, nil
}
func TestPullPluginGrantsSanitizesAndReusesFeedDedup(t *testing.T) {
	var requests atomic.Int32
	repo := &pullRepo{p: store.ExternalPlugin{ExternalManifest: store.ExternalManifest{PluginID: "briefing", Mode: "http", Capabilities: []string{"pull_read"}}, Enabled: true}, feeds: map[string]store.LifeFeed{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The state repository must be usable while HTTP IO is in flight.
		repo.mu.Lock()
		repo.mu.Unlock()
		requests.Add(1)
		if r.URL.Path != "/prefix/pull" || r.URL.Query().Get("tenant") != "demo" || r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("prefix/query/auth")
		}
		var req PullRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Limit != 2 {
			t.Error(req)
		}
		_ = json.NewEncoder(w).Encode(PullResponse{Items: []PullItem{{Kind: "article", Title: "公开\x00资讯", URL: "http://example.test/item", Text: strings.Repeat("中", 3000), Images: []string{"file:///bad", "http://images/a"}}, {Title: "bad", URL: "file:///bad"}, {Kind: "article", Title: "two", URL: "http://example.test/two"}, {Title: "above limit", URL: "http://example.test/three"}}})
	}))
	defer server.Close()
	repo.p.EndpointURL = server.URL + "/prefix?tenant=demo"
	repo.p.EndpointToken = "fixture-token"
	svc := &ExternalService{HTTPClient: server.Client(), Open: func(context.Context) (ExternalRepository, error) { return repo, nil }}
	if _, err := svc.PullPlugin(t.Context(), "briefing", PullRequest{}); !errors.Is(err, ErrPullReadDenied) || requests.Load() != 0 {
		t.Fatal("declaration self-authorized", err)
	}
	repo.p.GrantedCapabilities = []string{"pull_read"}
	for _, mode := range []string{"pull", "http"} {
		repo.p.Mode = mode
		repo.p.Enabled = false
		if _, err := svc.PullPlugin(t.Context(), "briefing", PullRequest{}); err == nil {
			t.Fatal("disabled/non-http allowed")
		}
	}
	repo.p.Enabled = true
	list, err := svc.ActivePullPlugins(t.Context())
	if err != nil || len(list) != 1 || list[0].Online {
		t.Fatal(list, err)
	}
	response, err := svc.PullPlugin(t.Context(), "briefing", PullRequest{Limit: 2})
	if err != nil || len(response.Items) != 2 {
		t.Fatal(response, err)
	}
	first := response.Items[0]
	if len([]rune(first.Text)) != 2000 || strings.ContainsRune(first.Title, 0) || len(first.Images) != 1 || first.IdempotencyKey == "" {
		t.Fatal("sanitization")
	}
	for i := 0; i < 2; i++ {
		n, err := svc.ImportPulledItems(t.Context(), "briefing", response.Items)
		if err != nil || n != 2*(1-i) {
			t.Fatal(n, err)
		}
	}
	if len(repo.feeds) != 2 || !repo.feeds[first.IdempotencyKey].TriggerEvent {
		t.Fatal("not reused as shareable life feed")
	}
	repo.p.GrantedCapabilities = nil
	if _, err = svc.ImportPulledItems(t.Context(), "briefing", response.Items); !errors.Is(err, ErrPullReadDenied) {
		t.Fatal("revocation ignored")
	}
	if ValidateCapabilities([]string{"pull_read"}) != nil || slices.Contains(repo.p.GrantedCapabilities, "life_feed") {
		t.Fatal("grant handling")
	}
}
func TestPullPluginResponseLimitAndSafeOfflineErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(strings.Repeat("x", (1<<20)+1))) }))
	repo := &pullRepo{p: store.ExternalPlugin{ExternalManifest: store.ExternalManifest{Mode: "http", EndpointURL: server.URL}, Enabled: true, GrantedCapabilities: []string{"pull_read"}}}
	svc := &ExternalService{HTTPClient: server.Client(), Open: func(context.Context) (ExternalRepository, error) { return repo, nil }}
	if _, err := svc.PullPlugin(t.Context(), "test", PullRequest{}); err == nil {
		t.Fatal("oversize response accepted")
	}
	server.Close()
	if _, err := svc.PullPlugin(t.Context(), "test", PullRequest{}); err == nil || strings.Contains(err.Error(), server.URL) {
		t.Fatal("offline error", err)
	}
}

func TestPullPluginCandidatePoolDefaultAndThirtyLimit(t *testing.T) {
	var requested atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req PullRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		requested.Store(int32(req.Limit))
		out := PullResponse{}
		for i := 0; i < 35; i++ {
			out.Items = append(out.Items, PullItem{Title: fmt.Sprintf("素材%d", i), URL: fmt.Sprintf("https://source.test/%d", i)})
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer server.Close()
	repo := &pullRepo{p: store.ExternalPlugin{ExternalManifest: store.ExternalManifest{Mode: "http", EndpointURL: server.URL}, Enabled: true, GrantedCapabilities: []string{"pull_read"}}}
	svc := ExternalService{HTTPClient: server.Client(), Open: func(context.Context) (ExternalRepository, error) { return repo, nil }}
	for _, tc := range []struct{ input, want int }{{0, 8}, {24, 24}, {100, 30}} {
		out, err := svc.PullPlugin(t.Context(), "news", PullRequest{Limit: tc.input})
		if err != nil || int(requested.Load()) != tc.want || len(out.Items) != tc.want {
			t.Fatal(tc, len(out.Items), requested.Load(), err)
		}
	}
}
