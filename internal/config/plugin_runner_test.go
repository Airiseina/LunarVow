package config

import "testing"

func TestOptionalPluginRunnerURL(t *testing.T) {
	for _, endpoint := range []string{"", "http://plugin-runner:8099/prefix?route=a", "https://runner.example"} {
		t.Setenv("LUNARVOW_PLUGIN_RUNNER_URL", endpoint)
		c, e := Load("")
		if e != nil || c.PluginRunnerURL != endpoint {
			t.Fatal(endpoint, e)
		}
	}
	for _, endpoint := range []string{"file:///data", "http://user:pass@runner", "gopher://runner"} {
		t.Setenv("LUNARVOW_PLUGIN_RUNNER_URL", endpoint)
		if _, e := Load(""); e == nil {
			t.Fatal(endpoint)
		}
	}
}
