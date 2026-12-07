package pluginhost

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type githubLocalTransport struct {
	target    *url.URL
	transport http.RoundTripper
}

func (t githubLocalTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	copy := r.Clone(r.Context())
	u := *r.URL
	copy.URL = &u
	copy.URL.Scheme = t.target.Scheme
	copy.URL.Host = t.target.Host
	return t.transport.RoundTrip(copy)
}
func TestGitHubDefaultBranchReleaseAndMonorepoDiscovery(t *testing.T) {
	sum := strings.Repeat("a", 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/single", "/repos/acme/mono":
			w.Write([]byte(`{"default_branch":"trunk"}`))
		case "/repos/acme/single/releases/latest":
			json.NewEncoder(w).Encode(map[string]any{"tag_name": "v1.2.3", "assets": []any{map[string]any{"name": "demo_1.2.3_linux_amd64.tar.gz", "browser_download_url": "https://github.com/assets/demo.tar.gz", "size": 10}, map[string]any{"name": "demo_1.2.3_linux_amd64.tar.gz.sha256", "browser_download_url": "https://github.com/assets/demo.sha256"}}})
		case "/acme/single/trunk/plugin.yaml":
			w.Write([]byte("schema_version: 1\nplugin_id: demo\nname: Demo\nversion: 9.0.0\nruntime: managed_binary\ncapabilities: [pull_read]\nrecommended_grants: [pull_read]\nentrypoint:\n  binary: demo\n"))
		case "/assets/demo.sha256":
			w.Write([]byte(sum + "  demo.tar.gz\n"))
		case "/repos/acme/mono/releases/latest":
			w.Write([]byte(`{"tag_name":"v1.0.0","assets":[{"name":"plugins.json","browser_download_url":"https://github.com/assets/plugins.json"}]}`))
		case "/acme/mono/trunk/plugin.yaml":
			w.WriteHeader(404)
		case "/assets/plugins.json":
			http.Redirect(w, r, "/cdn/plugins.json", 302)
		case "/cdn/plugins.json":
			entry := fixtureEntry()
			entry.Artifacts = map[string]StoreArtifact{"linux/amd64": {URL: "https://github.com/assets/demo.tar.gz", SHA256: sum, Size: 10}}
			w.Write(entryIndex(entry))
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	target, _ := url.Parse(srv.URL)
	s, _, _ := fixtureStore()
	s.HTTPClient = &http.Client{Transport: githubLocalTransport{target, http.DefaultTransport}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	preview, e := s.PrepareStoreInstall(t.Context(), PrepareInstall{RepoURL: "https://github.com/acme/single"})
	if e != nil {
		t.Fatal(e)
	}
	p := preview.Entry
	if p.Version != "1.2.3" || p.Artifacts["linux/amd64"].SHA256 != sum || p.Entrypoint.Binary != "demo" {
		t.Fatal(p)
	}
	mono, e := s.PrepareStoreInstall(t.Context(), PrepareInstall{RepoURL: "acme/mono", PluginID: "demo"})
	if e != nil {
		t.Fatal("release index redirect/monorepo", e)
	}
	if mono.Entry.Artifacts["linux/amd64"].SHA256 != p.Artifacts["linux/amd64"].SHA256 {
		t.Fatal("release filenames and plugins.json use different platform keys")
	}
}
