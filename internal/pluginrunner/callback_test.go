package pluginrunner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestManagedCallbackInjectionRotationAndPersistence(t *testing.T) {
	m := testManager(t)
	in := requestFor(t, nil)
	in.BotBaseURL = "http://bot:8080"
	in.PluginToken = "first-scoped-fixture"
	if _, err := m.Install(t.Context(), "demo", in); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(m)
	defer srv.Close()
	check := func(want string) {
		t.Helper()
		res, e := http.Get(srv.URL + "/p/demo/callback-env")
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		var out CallbackRequest
		if e = json.NewDecoder(res.Body).Decode(&out); e != nil || out.BotBaseURL != in.BotBaseURL || out.PluginToken != want {
			t.Fatal("callback environment mismatch", e)
		}
	}
	check(in.PluginToken)
	raw := `{"bot_base_url":"http://bot:8080","plugin_token":"rotated-scoped-fixture"}`
	req, _ := http.NewRequestWithContext(t.Context(), "POST", srv.URL+"/runner/v1/plugins/demo/callback", strings.NewReader(raw))
	req.Header.Set("Authorization", "Bearer control-test-secret")
	res, e := srv.Client().Do(req)
	if e != nil {
		t.Fatal(e)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	check("rotated-scoped-fixture")
	p, _ := m.get("demo", false)
	for _, line := range p.logs.snapshot() {
		if strings.Contains(line, "scoped-fixture") {
			t.Fatal("callback token leaked")
		}
	}
	if e = m.Stop("demo"); e != nil {
		t.Fatal(e)
	}
	if e = m.UpdateCallback(context.Background(), "demo", CallbackRequest{BotBaseURL: in.BotBaseURL, PluginToken: "stopped-scoped-fixture"}); e != nil {
		t.Fatal(e)
	}
	p.mu.Lock()
	status := p.status
	p.mu.Unlock()
	if status != "stopped" {
		t.Fatal(status)
	}
	restored, e := New(m.dir, "control-test-secret")
	if e != nil {
		t.Fatal(e)
	}
	defer restored.Close()
	rp, _ := restored.get("demo", false)
	if rp.state.PluginToken != "stopped-scoped-fixture" {
		t.Fatal("callback not persisted")
	}
}
