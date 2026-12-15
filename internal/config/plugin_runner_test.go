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

func TestOptionalPluginCallbackURL(t *testing.T) {
	for _, endpoint := range []string{"", "http://bot:8080/prefix?tenant=a", "https://bot.example"} {
		t.Setenv("LUNARVOW_PLUGIN_CALLBACK_URL", endpoint)
		c, err := Load("")
		if err != nil || c.PluginCallbackURL != endpoint {
			t.Fatal(endpoint, err)
		}
	}
	for _, endpoint := range []string{"file:///data", "http://user:pass@bot", "gopher://bot"} {
		t.Setenv("LUNARVOW_PLUGIN_CALLBACK_URL", endpoint)
		if _, err := Load(""); err == nil {
			t.Fatal(endpoint)
		}
	}
}
