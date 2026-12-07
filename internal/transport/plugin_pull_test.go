package transport

import (
	"context"
	"encoding/json"
	"errors"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/store"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHTTPDiscoveryDoesNotGrantPullReadAndSendsInitialConfig(t *testing.T) {
	configs := 0
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest":
			w.Write([]byte(`{"plugin_id":"briefing","name":"briefing","version":"2.2","capabilities":["pull_read"],"granted_capabilities":["pull_read"]}`))
		case "/config":
			configs++
			var cfg pluginhost.PluginSync
			if json.NewDecoder(r.Body).Decode(&cfg) != nil || !cfg.Enabled || len(cfg.GrantedCapabilities) != 1 || cfg.GrantedCapabilities[0] != "push_forward" {
				t.Error("initial config self-authorized", cfg)
			}
			w.Write([]byte(`{"saved":true}`))
		default:
			t.Error("unauthorized outbound request", r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer remote.Close()
	repo := &platformFake{plugins: map[string]store.ExternalPlugin{}, tokens: map[string]string{}, commands: map[string][]store.PluginCommand{}}
	service := &pluginhost.ExternalService{Open: func(context.Context) (pluginhost.ExternalRepository, error) { return repo, nil }, HTTPClient: remote.Client()}
	_, state, err := service.Connect(t.Context(), pluginhost.PluginConnect{ExternalManifest: store.ExternalManifest{Mode: "http", EndpointURL: remote.URL}})
	if err != nil || configs != 1 || len(state.GrantedCapabilities) != 1 || state.GrantedCapabilities[0] != "push_forward" {
		t.Fatal(state, err, configs)
	}
	if _, err = service.PullPlugin(t.Context(), "briefing", pluginhost.PullRequest{}); !errors.Is(err, pluginhost.ErrPullReadDenied) {
		t.Fatal("manifest self-authorized", err)
	}
}
