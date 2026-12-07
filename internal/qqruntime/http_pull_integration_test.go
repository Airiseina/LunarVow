//go:build integration

package qqruntime_test

import (
	"context"
	"encoding/json"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/scheduler"
	"lunarvow/internal/store"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHTTPPullReusesLifeFeedDedupAndBrain(t *testing.T) {
	f := phaseOneDB(t, "93611")
	repo := store.ExternalPlugins{Pool: f.pool, SourceID: f.s.SourceID, AdminID: f.admin}
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest":
			w.Write([]byte(`{"plugin_id":"v22-http-fixture","name":"HTTP news","version":"2.2","capabilities":["pull_read"]}`))
		case "/config":
			w.Write([]byte(`{"saved":true}`))
		case "/pull":
			// This update would block if the Bot held a row lock across plugin IO.
			work, cancel := context.WithTimeout(r.Context(), time.Second)
			defer cancel()
			if _, err := f.pool.Exec(work, `UPDATE external_plugins SET description='read outside transaction' WHERE plugin_id='v22-http-fixture'`); err != nil {
				t.Error("DB locked during plugin IO", err)
			}
			_ = json.NewEncoder(w).Encode(pluginhost.PullResponse{Items: []pluginhost.PullItem{{IdempotencyKey: "article:one", Kind: "article", Title: "公开星河资讯", URL: "http://example.test/news", Text: "原始公开事实", Source: "fixture", Section: "科技"}}})
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer remote.Close()
	service := &pluginhost.ExternalService{Open: func(context.Context) (pluginhost.ExternalRepository, error) { return repo, nil }, HTTPClient: remote.Client()}
	grants := []string{"pull_read"}
	_, _, err := service.Connect(f.ctx, pluginhost.PluginConnect{ExternalManifest: store.ExternalManifest{Mode: "http", EndpointURL: remote.URL}, GrantedCapabilities: &grants})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		response, e := service.PullPlugin(f.ctx, "v22-http-fixture", pluginhost.PullRequest{})
		if e != nil {
			t.Fatal(e)
		}
		n, e := service.ImportPulledItems(f.ctx, "v22-http-fixture", response.Items)
		if e != nil || n != 1-i {
			t.Fatal(n, e)
		}
	}
	var count int
	if err = f.pool.QueryRow(f.ctx, `SELECT count(*) FROM bot_life_feeds WHERE source_id=$1 AND plugin_id='v22-http-fixture'`, f.s.SourceID).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	ok, err := scheduler.ProcessLifeFeed(f.ctx, repo, func(_ context.Context, input string, _ []string) (string, error) {
		return `{"interest_score":8,"summary":"星河资讯很有意思","tags":["科技"],"memory_worthy":false}`, nil
	})
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	var state string
	if err = f.pool.QueryRow(f.ctx, `SELECT state FROM bot_life_feeds WHERE source_id=$1 AND plugin_id='v22-http-fixture'`, f.s.SourceID).Scan(&state); err != nil || state != "ready" {
		t.Fatal(state, err)
	}
}
