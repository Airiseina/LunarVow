package transport

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/app"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

func TestAdminPullForwardUsesPullGrantAndExtendedDeadline(t *testing.T) {
	repo := &platformFake{plugins: map[string]store.ExternalPlugin{"news": {ExternalManifest: store.ExternalManifest{PluginID: "news", Mode: "http", Capabilities: []string{"pull_read"}}, Enabled: true}}}
	pulls := 0
	var lastPull pluginhost.PullRequest
	plugin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pulls++
		if r.URL.Path != "/pull" || r.Header.Get("Authorization") != "" {
			t.Error(r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&lastPull)
		_ = json.NewEncoder(w).Encode(pluginhost.PullResponse{Items: []pluginhost.PullItem{{Title: "新闻", URL: "https://source.test/a", Text: "公开事实"}}})
	}))
	defer plugin.Close()
	p := repo.plugins["news"]
	p.EndpointURL = plugin.URL
	repo.plugins["news"] = p
	var lastOptions pluginhost.PullForwardOptions
	s := &pluginhost.ExternalService{HTTPClient: plugin.Client(), AdminID: "10001", Open: func(context.Context) (pluginhost.ExternalRepository, error) { return repo, nil }, SummarizeBriefingWithOptions: func(ctx context.Context, _ []pluginhost.PullItem, opts pluginhost.PullForwardOptions) ([]qq.ForwardNode, json.RawMessage, string, error) {
		lastOptions = opts
		deadline, ok := ctx.Deadline()
		remaining := time.Until(deadline)
		if !ok || remaining < 7*time.Minute+50*time.Second || remaining > 8*time.Minute {
			t.Error("request timeout should reserve 2m for forward send", remaining)
		}
		return []qq.ForwardNode{{Text: "中文资讯\nhttps://source.test/a"}}, json.RawMessage(`{"title":"中文资讯"}`), "中文资讯", nil
	}, Send: func(context.Context, qq.ForwardRequest) qq.ForwardResult {
		return qq.ForwardResult{State: "confirmed", Receipt: "receipt"}
	}}
	h := NewHTTP(app.StatusService{}, "admin", "test-password", slog.New(slog.NewTextHandler(io.Discard, nil)), Options{ExternalPlugins: s})
	csrf := ""
	request := func(method, path string, bodies ...string) *deadlineRecorder {
		body := `{}`
		if len(bodies) > 0 {
			body = bodies[0]
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.SetBasicAuth("admin", "test-password")
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("Content-Type", "application/json")
		w := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		h.ServeHTTP(w, r)
		return w
	}
	w := request("GET", "/api/auth/session")
	var session struct {
		Token string `json:"csrf_token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &session)
	csrf = session.Token
	w = request("POST", "/api/admin/plugins/news/pull-forward")
	if w.Code != 403 || pulls != 0 || !strings.Contains(w.Body.String(), "pull_read") {
		t.Fatal(w.Code, w.Body.String(), pulls)
	}
	p.GrantedCapabilities = []string{"pull_read"}
	p.ConfigValues = map[string]any{"topics": []string{"插件主题"}}
	repo.plugins["news"] = p
	w = request("POST", "/api/admin/plugins/news/pull-forward")
	if w.Code != 200 || pulls != 1 || time.Until(w.deadline) < 175*time.Second {
		t.Fatal(w.Code, w.Body.String(), w.deadline)
	}
	var result struct {
		Run store.ExternalRun `json:"run"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	if result.Run.State != "completed" || result.Run.ID == 0 || len(result.Run.Report) != 1 || len(repo.runs["news"]) != 1 {
		t.Fatal(result)
	}
	if lastOptions.MaxItems != 10 || lastOptions.DedupHours != 24 || lastPull.Limit != 30 {
		t.Fatal(lastOptions, lastPull)
	}
	if len(lastOptions.Topics) != 1 || lastOptions.Topics[0] != "插件主题" {
		t.Fatal("missing topics should inherit", lastOptions)
	}
	w = request("POST", "/api/admin/plugins/news/pull-forward", `{"max_items":3,"topics":["动漫","游戏"],"dedup_hours":-1}`)
	if w.Code != 200 || lastOptions.MaxItems != 3 || lastOptions.DedupHours != -1 || len(lastOptions.Topics) != 2 || lastPull.Limit != 20 || len(lastPull.Keywords) != 2 {
		t.Fatal(w.Code, w.Body.String(), lastOptions, lastPull)
	}
	w = request("POST", "/api/admin/plugins/news/pull-forward", "")
	if w.Code != 200 || lastOptions.MaxItems != 10 {
		t.Fatal(w.Code, w.Body.String(), lastOptions)
	}
	w = request("POST", "/api/admin/plugins/news/pull-forward", `{"topics":[]}`)
	if w.Code != 200 || lastOptions.Topics == nil || len(lastOptions.Topics) != 0 || lastPull.Keywords == nil || len(lastPull.Keywords) != 0 {
		t.Fatal("explicit empty topics should select general material", w.Code, lastOptions, lastPull)
	}
	before := pulls
	w = request("POST", "/api/admin/plugins/news/pull-forward", `{"max_items":"invalid"}`)
	if w.Code != 400 || pulls != before {
		t.Fatal(w.Code, w.Body.String())
	}
}
