package scheduler

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/store"
	"lunarvow/internal/task"
	"lunarvow/internal/worker/surf"
	"testing"
	"testing/synctest"
	"time"
)

type surfPluginFake struct {
	pulls, imports int
	fail           bool
	limits         []int
	fetchArticles  []bool
}

type timedSurfPlugins struct {
	t                *testing.T
	firstTimeout     bool
	pulled, imported []string
	pullContexts     map[string]context.Context
}

func (f *timedSurfPlugins) ActivePullPlugins(context.Context) ([]store.ExternalPlugin, error) {
	return []store.ExternalPlugin{{ExternalManifest: store.ExternalManifest{PluginID: "first"}}, {ExternalManifest: store.ExternalManifest{PluginID: "second"}}}, nil
}
func (f *timedSurfPlugins) PullPlugin(ctx context.Context, id string, _ pluginhost.PullRequest) (pluginhost.PullResponse, error) {
	f.pulled = append(f.pulled, id)
	f.pullContexts[id] = ctx
	delay := 12 * time.Second
	if id == "first" && f.firstTimeout {
		delay = 30 * time.Second
	}
	select {
	case <-time.After(delay):
		return pluginhost.PullResponse{Items: []pluginhost.PullItem{{Title: id}}}, nil
	case <-ctx.Done():
		return pluginhost.PullResponse{}, ctx.Err()
	}
}
func (f *timedSurfPlugins) ImportPulledItems(ctx context.Context, id string, _ []pluginhost.PullItem) (int, error) {
	f.imported = append(f.imported, id)
	if f.pullContexts[id].Err() != context.Canceled {
		f.t.Error("pull context was not stopped before ingestion")
	}
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) != 15*time.Second {
		f.t.Error("ingestion did not receive its independent budget", time.Until(deadline))
	}
	select {
	case <-time.After(8 * time.Second):
		return 1, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func TestSurfPluginPullAndIngestBudgetsAreIndependent(t *testing.T) {
	for _, firstTimeout := range []bool{false, true} {
		name := "slow_pull_and_ingest"
		if firstTimeout {
			name = "first_timeout_then_second_succeeds"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
				defer cancel()
				f := &timedSurfPlugins{t: t, firstTimeout: firstTimeout, pullContexts: map[string]context.Context{}}
				var logs bytes.Buffer
				_, added, err := collectSurfMaterials(ctx, surf.Worker{}, f, task.SurfContext{}, 2, slog.New(slog.NewTextHandler(&logs, nil)))
				want := 2
				if firstTimeout {
					want = 1
				}
				if err != nil || added != want || len(f.pulled) != 2 || f.pulled[1] != "second" || len(f.imported) != want || ctx.Err() != nil {
					t.Fatal("a slow plugin or ingestion starved later work", f.pulled, f.imported, added, err, ctx.Err())
				}
			})
		})
	}
}

func (f *surfPluginFake) ActivePullPlugins(context.Context) ([]store.ExternalPlugin, error) {
	return []store.ExternalPlugin{{ExternalManifest: store.ExternalManifest{PluginID: "offline"}}, {ExternalManifest: store.ExternalManifest{PluginID: "news"}}}, nil
}
func (f *surfPluginFake) PullPlugin(_ context.Context, id string, r pluginhost.PullRequest) (pluginhost.PullResponse, error) {
	f.pulls++
	f.limits = append(f.limits, r.Limit)
	f.fetchArticles = append(f.fetchArticles, r.FetchArticle)
	if f.fail || id == "offline" {
		return pluginhost.PullResponse{}, errors.New("private_fixture_token")
	}
	return pluginhost.PullResponse{Items: []pluginhost.PullItem{{Title: "news"}}}, nil
}
func (f *surfPluginFake) ImportPulledItems(context.Context, string, []pluginhost.PullItem) (int, error) {
	f.imports++
	return 1, nil
}

type surfLookup func(context.Context, string) ([]task.Hit, error)

func (f surfLookup) Search(c context.Context, q string) ([]task.Hit, error) { return f(c, q) }
func TestSurfPluginOfflineFallsBackWithoutLeakingErrors(t *testing.T) {
	for _, fail := range []bool{true, false} {
		f := &surfPluginFake{fail: fail}
		var logs bytes.Buffer
		log := slog.New(slog.NewTextHandler(&logs, nil))
		searches := 0
		w := surf.Worker{Queries: func(context.Context, task.SurfContext) ([]string, error) { return []string{"AI"}, nil }, Lookup: surfLookup(func(context.Context, string) ([]task.Hit, error) {
			searches++
			return []task.Hit{{Title: "fallback", URL: "http://127.0.0.1/article", Snippet: "public"}}, nil
		})}
		hits, n, err := collectSurfMaterials(t.Context(), w, f, task.SurfContext{Interests: []string{"AI"}}, 2, log)
		want := 1
		if fail {
			want = 0
		}
		if err != nil || n != want || len(hits) != 1 || searches != 1 || f.pulls != 2 {
			t.Fatal(n, hits, searches, err)
		}
		for _, fetch := range f.fetchArticles {
			if !fetch {
				t.Fatal("plugin pull did not request article text and images")
			}
		}
		if bytes.Contains(logs.Bytes(), []byte("private_fixture_token")) {
			t.Fatal("raw failure leaked")
		}
	}
}
