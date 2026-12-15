package pluginhost

import (
	"lunarvow/internal/store"
	"strings"
	"testing"
)

func TestCallbackURLPrecedenceAndListenFallback(t *testing.T) {
	t.Setenv("LUNARVOW_PLUGIN_CALLBACK_URL", "")
	svc := &ExternalService{CallbackListen: "0.0.0.0:9090"}
	if got := svc.PluginCallbackURL(""); got != "http://127.0.0.1:9090" {
		t.Fatal(got)
	}
	if got := svc.PluginCallbackURL("http://public.test/prefix?tenant=a"); got != "http://public.test/prefix?tenant=a" {
		t.Fatal(got)
	}
	t.Setenv("LUNARVOW_PLUGIN_CALLBACK_URL", "http://bot:8080")
	if got := svc.PluginCallbackURL("http://public.test"); got != "http://bot:8080" {
		t.Fatal(got)
	}
}

func TestComposeInstallCreatesScopedCallbackSlot(t *testing.T) {
	s, regs, repo := fixtureStore()
	p := fixtureEntry()
	p.Runtime = "docker_compose"
	p.DockerImage = "example/plugin:latest"
	p.Capabilities = []string{"llm_digest", "push_forward"}
	p.RecommendedGrants = p.Capabilities
	r := regs.regs[1]
	r.CachedIndex = entryIndex(p)
	regs.regs[1] = r
	s.External.CallbackURL = "http://bot:8080/prefix?tenant=a"
	preview, e := s.PrepareStoreInstall(t.Context(), PrepareInstall{RegistryID: 1, PluginID: p.PluginID})
	if e != nil {
		t.Fatal(e)
	}
	out, e := s.ConfirmStoreInstall(t.Context(), ConfirmInstall{StageToken: preview.StageToken, GrantedCapabilities: p.Capabilities})
	if e != nil {
		t.Fatal(e)
	}
	if out.PluginToken == "" || store.PluginTokenHash(out.PluginToken) != repo.tokenHash {
		t.Fatal("compose token hash mismatch")
	}
	for _, v := range []string{"LUNARVOW_BASE_URL", "LUNARVOW_PLUGIN_ID", "LUNARVOW_PLUGIN_TOKEN", out.PluginToken, s.External.CallbackURL} {
		if !strings.Contains(out.Compose, v) {
			t.Fatal("missing callback environment")
		}
	}
	got, e := repo.Plugin(t.Context(), p.PluginID)
	if e != nil || got.EndpointURL != out.EndpointURL || got.InstalledRuntime != "docker_compose" || got.Mode != "http" {
		t.Fatal(got, e)
	}
}
