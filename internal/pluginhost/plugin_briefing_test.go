package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

type forwardRepo struct {
	*pullRepo
	ledger       *fakeExternal
	history      []store.ExternalRun
	historyReads int
	historyErr   error
}

func (r *forwardRepo) Runs(context.Context, string) ([]store.ExternalRun, error) {
	r.historyReads++
	return r.history, r.historyErr
}

func (r *forwardRepo) Begin(c context.Context, id string, run store.ExternalRun) (store.ExternalRun, bool, error) {
	return r.ledger.Begin(c, id, run)
}
func (r *forwardRepo) Finish(c context.Context, id string, run store.ExternalRun) error {
	return r.ledger.Finish(c, id, run)
}
func (r *forwardRepo) Recipients(c context.Context, id string) ([]qq.PushRecipient, error) {
	return r.ledger.Recipients(c, id)
}

func TestPullAndForwardUsesBotModelAndExistingRunLedger(t *testing.T) {
	for _, scenario := range []string{"denied", "empty", "invalid_json", "model_failed", "success"} {
		t.Run(scenario, func(t *testing.T) {
			calls, summaries := 0, 0
			repo := &forwardRepo{pullRepo: &pullRepo{p: store.ExternalPlugin{ExternalManifest: store.ExternalManifest{PluginID: "news", Mode: "http", Capabilities: []string{"pull_read"}}, Enabled: true, GrantedCapabilities: []string{"pull_read"}}}, ledger: &fakeExternal{enabled: true, runs: map[string]store.ExternalRun{}}}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != "/pull" || r.Header.Get("Authorization") != "" {
					t.Error("plugin token required", r.URL.Path)
				}
				var req PullRequest
				if json.NewDecoder(r.Body).Decode(&req) != nil || !req.FetchArticle || req.Limit != 30 {
					t.Error(req)
				}
				out := PullResponse{}
				if scenario != "empty" {
					out.Items = []PullItem{{Title: "公开标题", URL: "https://source.test/story", Text: "完整正文", Images: []string{"https://source.test/a.gif"}}}
				}
				_ = json.NewEncoder(w).Encode(out)
			}))
			defer server.Close()
			repo.p.EndpointURL = server.URL
			if scenario == "denied" {
				repo.p.GrantedCapabilities = nil
			}
			var sent []string
			svc := ExternalService{AdminID: "10001", HTTPClient: server.Client(), Open: func(context.Context) (ExternalRepository, error) { return repo, nil },
				SummarizeBriefing: BriefingSummarizer(func(_ context.Context, input string) (string, error) {
					summaries++
					if !strings.Contains(input, "完整正文") {
						t.Error(input)
					}
					if scenario == "invalid_json" {
						return "not JSON", nil
					}
					if scenario == "model_failed" {
						return "", errors.New("model unavailable")
					}
					return `{"cards":[{"title":"中文标题","lead":"导语","facts":["事实详情"],"sources":[1]}]}`, nil
				}), Send: func(_ context.Context, r qq.ForwardRequest) qq.ForwardResult {
					if len(repo.ledger.runs) != 1 {
						t.Error("run not reserved before QQ IO")
					}
					if len(r.Nodes) != 3 || !strings.Contains(r.Nodes[2].Text, "https://source.test/story") || len(r.Nodes[2].Images) != 1 || r.FallbackText == "" {
						t.Error(r)
					}
					sent = append(sent, r.TargetID)
					return qq.ForwardResult{State: "confirmed", Receipt: "fixture-receipt"}
				}}
			run, err := svc.PullAndForward(t.Context(), "news", "manual")
			if scenario == "success" {
				if err != nil || run.State != "completed" || run.ItemCount != 1 || !json.Valid(run.Summary) || run.IdempotencyKey == "" || len(run.Report) != 2 || !reflect.DeepEqual(sent, []string{"10001", "20001"}) || repo.ledger.finish.ID != run.ID {
					t.Fatal(run, err, sent)
				}
				return
			}
			if err == nil || len(sent) != 0 {
				t.Fatal(run, err, sent)
			}
			if scenario == "denied" {
				if len(repo.ledger.runs) != 0 {
					t.Fatal(repo.ledger.runs)
				}
			} else if run.State != "failed" || run.Error == "" || len(repo.ledger.runs) != 1 {
				t.Fatal(run, repo.ledger.runs)
			}
			if scenario == "denied" && (!errors.Is(err, ErrPullReadDenied) || calls != 0 || summaries != 0) {
				t.Fatal(err, calls, summaries)
			}
			if scenario == "empty" && (summaries != 0 || !strings.Contains(err.Error(), "未返回")) {
				t.Fatal(err, summaries)
			}
		})
	}
}

func TestBriefingSummarizerUsesSourceReferencesAndLimitsImages(t *testing.T) {
	items := make([]PullItem, 9)
	for i := range items {
		items[i] = PullItem{URL: fmt.Sprintf("https://source.test/%d", i)}
		for j := 0; j < 6; j++ {
			items[i].Images = append(items[i].Images, fmt.Sprintf("https://images.test/%d/%d.gif", i, j))
		}
	}
	for _, refs := range []string{"[1,2,3]", "[0]", "[10]"} {
		summarize := BriefingSummarizer(func(context.Context, string) (string, error) {
			return "<think>整理一下素材</think>\n```json\n{\"cards\":[{\"title\":\"标题\",\"lead\":\"导语\",\"facts\":[\"事实\"],\"sources\":" + refs + ",\"url\":\"https://invented.test\"}]}\n```", nil
		})
		nodes, _, fallback, err := summarize(t.Context(), items)
		if refs != "[1,2,3]" {
			if err == nil {
				t.Fatal("invalid reference accepted")
			}
			continue
		}
		if err != nil || len(nodes[2].Images) != 2 || strings.Contains(fallback, "invented.test") || !strings.Contains(fallback, items[2].URL) {
			t.Fatal(nodes, err)
		}
	}
	// Total images across multiple cards must still respect the 15-image cap while giving each card up to 2.
	cards := make([]string, len(items))
	for i := range items {
		cards[i] = fmt.Sprintf(`{"title":"标题%d","lead":"导语","facts":["事实"],"sources":[%d]}`, i+1, i+1)
	}
	summarize := BriefingSummarizer(func(context.Context, string) (string, error) {
		return `{"cards":[` + strings.Join(cards, ",") + `]}`, nil
	})
	nodes, _, _, err := summarize(t.Context(), items)
	if err != nil || len(nodes) != len(items)+2 {
		t.Fatal(nodes, err)
	}
	totalImages := 0
	for _, n := range nodes {
		if len(n.Images) > 2 {
			t.Fatalf("card exceeded 2 images: %d", len(n.Images))
		}
		totalImages += len(n.Images)
	}
	if totalImages != 15 {
		t.Fatalf("expected 15 total images across cards, got %d", totalImages)
	}
}

func TestBriefingThreePartLayoutTopicsAndCount(t *testing.T) {
	items := []PullItem{
		{Title: "作品新PV", Source: "知乎热榜", Section: "娱乐", URL: "https://zhihu.test/a", Text: strings.Repeat("原文", 600), Images: []string{"https://images.test/a", "https://images.test/b", "https://images.test/c"}},
		{Title: "作品新PV补充", Source: "百度热搜", URL: "https://baidu.test/a"},
		{Title: "版本更新", Source: "知乎热榜", URL: "https://zhihu.test/b"},
	}
	summarize := BriefingSummarizerWithOptions(func(_ context.Context, input string) (string, error) {
		var payload struct {
			TargetCount int      `json:"target_count"`
			FocusTopics []string `json:"focus_topics"`
			Items       []struct {
				ID                           int `json:"id"`
				Title, Source, Section, Text string
			} `json:"items"`
		}
		if err := json.Unmarshal([]byte(input), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.TargetCount != 3 || !reflect.DeepEqual(payload.FocusTopics, []string{"动漫", "游戏"}) || len(payload.Items) != 3 || payload.Items[0].Section != "娱乐" || len([]rune(payload.Items[0].Text)) != 500 || payload.Items[0].ID != 1 {
			t.Fatal(payload)
		}
		return "<think>归类</think>\n```json\n" + `{"cards":[{"section":"动漫与游戏","title":"第一条","lead":"导语一","facts":["事实一","背景一"],"sources":[1,2,1],"source_names":["伪造来源"],"urls":["https://invented.test"]},{"section":"要闻","title":"第二条","lead":"导语二","facts":["事实二"],"sources":[2]},{"section":"动漫与游戏","title":"第三条","lead":"导语三","facts":["事实三"],"sources":[3]},{"section":"要闻","title":"超过条数","lead":"不应出现","facts":["事实"],"sources":[1]}]}` + "\n```", nil
	})
	nodes, summary, fallback, err := summarize(t.Context(), items, PullForwardOptions{MaxItems: 3, Topics: []string{"动漫", "游戏"}})
	if err != nil || len(nodes) != 6 {
		t.Fatal(len(nodes), err)
	}
	date := time.Now().In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02")
	expected := []string{
		"📰 概览\nLunarVow 热点简报 · " + date + "\n精选 3 条 · 2 个板块",
		"【动漫与游戏】\n#1 第一条\n#2 第三条",
		"【要闻】\n#3 第二条",
		"#1 【动漫与游戏】第一条\n\n导语一\n\n事实一\n\n背景一\n\n来源：知乎热榜、百度热搜\n\nhttps://zhihu.test/a\nhttps://baidu.test/a",
		"#2 【动漫与游戏】第三条\n\n导语三\n\n事实三\n\n来源：知乎热榜\n\nhttps://zhihu.test/b",
		"#3 【要闻】第二条\n\n导语二\n\n事实二\n\n来源：百度热搜\n\nhttps://baidu.test/a",
	}
	for i, want := range expected {
		if nodes[i].Text != want {
			t.Fatalf("node %d: got %q want %q", i, nodes[i].Text, want)
		}
	}
	if len(nodes[3].Images) != 2 || fallback != strings.Join(expected, "\n\n") || strings.Contains(string(summary), "invented.test") || strings.Contains(string(summary), "伪造来源") {
		t.Fatal(nodes[3], string(summary))
	}
	var saved struct {
		Cards []briefingCard `json:"cards"`
	}
	_ = json.Unmarshal(summary, &saved)
	if len(saved.Cards) != 3 || !reflect.DeepEqual(saved.Cards[0].Sources, []int{1, 2}) || !reflect.DeepEqual(saved.Cards[0].SourceNames, []string{"知乎热榜", "百度热搜"}) || saved.Cards[1].Section != "动漫与游戏" || !reflect.DeepEqual(saved.Cards[0].URLs, []string{items[0].URL, items[1].URL}) {
		t.Fatal(saved)
	}
}

func TestPullForwardResolvesPluginOptions(t *testing.T) {
	p := store.ExternalPlugin{ConfigValues: map[string]any{"max_items": float64(7), "topics": []any{"动漫", "游戏"}}}
	resolved := resolvePullForwardOptions(p, PullForwardOptions{})
	if resolved.MaxItems != 7 || resolved.DedupHours != 24 || !reflect.DeepEqual(resolved.Topics, []string{"动漫", "游戏"}) {
		t.Fatal(resolved)
	}
	for _, tc := range []struct{ input, want int }{{1, 3}, {20, 20}, {50, 20}} {
		got := resolvePullForwardOptions(p, PullForwardOptions{MaxItems: tc.input, Topics: []string{"科技"}, DedupHours: -1})
		if got.MaxItems != tc.want || got.DedupHours != -1 || !reflect.DeepEqual(got.Topics, []string{"科技"}) {
			t.Fatal(got)
		}
	}
	if got := resolvePullForwardOptions(store.ExternalPlugin{}, PullForwardOptions{}); got.MaxItems != 10 {
		t.Fatal(got)
	}
	general := resolvePullForwardOptions(p, PullForwardOptions{Topics: []string{}})
	if general.Topics == nil || len(general.Topics) != 0 {
		t.Fatal("explicit empty topics inherited config", general)
	}
	raw, err := json.Marshal(PullForwardOptions{Topics: []string{}})
	if err != nil || !strings.Contains(string(raw), `"topics":[]`) {
		t.Fatal(string(raw), err)
	}
}

func TestRecentForwardURLsSupportsOldSummaryAndTimeWindow(t *testing.T) {
	now := time.Now()
	recent := now.Add(-time.Hour)
	runs := []store.ExternalRun{
		{State: "completed", CreatedAt: recent, Summary: json.RawMessage(`{"cards":[{"urls":["recent"]}]}`)},
		{State: "completed", CreatedAt: recent, Summary: json.RawMessage(`{"items":[{"links":["legacy"]}]}`)},
		{State: "completed", CreatedAt: now.Add(-30 * time.Hour), Summary: json.RawMessage(`{"cards":[{"urls":["expired"]}]}`)},
		{State: "completed", CreatedAt: now.Add(-30 * time.Hour), FinishedAt: &recent, Summary: json.RawMessage(`{"cards":[{"urls":["just-finished"]}]}`)},
		{State: "partial", CreatedAt: recent, Summary: json.RawMessage(`{"cards":[{"urls":["partial"]}]}`)},
		{State: "failed", CreatedAt: recent, Summary: json.RawMessage(`{"cards":[{"urls":["failed"]}]}`)},
		{State: "completed", CreatedAt: recent, Summary: json.RawMessage(`not JSON`)},
	}
	got := recentlyForwardedURLs(runs, now.Add(-24*time.Hour))
	if !reflect.DeepEqual(got, map[string]bool{"recent": true, "legacy": true, "just-finished": true}) {
		t.Fatal(got)
	}
}

func TestPullAndForwardHistoryDedupOptionsAndActualCardCount(t *testing.T) {
	for _, hours := range []int{0, 6, 72, -1} {
		t.Run(fmt.Sprint(hours), func(t *testing.T) {
			repo := &forwardRepo{pullRepo: &pullRepo{p: store.ExternalPlugin{ExternalManifest: store.ExternalManifest{PluginID: "news", Mode: "http"}, Enabled: true, GrantedCapabilities: []string{"pull_read"}, ConfigValues: map[string]any{"max_items": 5, "topics": []string{"动漫", "游戏"}}}}, ledger: &fakeExternal{enabled: true, runs: map[string]store.ExternalRun{}}, history: []store.ExternalRun{{State: "completed", CreatedAt: time.Now().Add(-8 * time.Hour), Summary: json.RawMessage(`{"cards":[{"urls":["https://source.test/old"]}]}`)}}}
			plugin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req PullRequest
				_ = json.NewDecoder(r.Body).Decode(&req)
				wantLimit := 20
				if hours == 6 {
					wantLimit = 21
				}
				if req.Limit != wantLimit || !req.FetchArticle || !reflect.DeepEqual(req.Keywords, []string{"动漫", "游戏"}) {
					t.Error(req)
				}
				_ = json.NewEncoder(w).Encode(PullResponse{Items: []PullItem{{Title: "旧闻", URL: "https://source.test/old"}, {Title: "新热点", URL: "https://source.test/new"}}})
			}))
			defer plugin.Close()
			repo.p.EndpointURL = plugin.URL
			svc := ExternalService{HTTPClient: plugin.Client(), AdminID: "10001", Open: func(context.Context) (ExternalRepository, error) { return repo, nil }, Send: func(context.Context, qq.ForwardRequest) qq.ForwardResult { return qq.ForwardResult{State: "confirmed"} }, SummarizeBriefingWithOptions: BriefingSummarizerWithOptions(func(_ context.Context, input string) (string, error) {
				var payload struct {
					TargetCount int               `json:"target_count"`
					Items       []json.RawMessage `json:"items"`
				}
				_ = json.Unmarshal([]byte(input), &payload)
				want := 1
				if hours == 6 || hours < 0 {
					want = 2
				}
				wantTarget := 3
				if hours == 6 {
					wantTarget = 7
				}
				if payload.TargetCount != wantTarget || len(payload.Items) != want {
					t.Fatal(input)
				}
				return `{"cards":[{"section":"动漫与游戏","title":"精选内容","lead":"导语","facts":["事实详情"],"sources":[1]}]}`, nil
			})}
			opts := PullForwardOptions{MaxItems: 3, DedupHours: hours}
			if hours == 6 {
				opts.MaxItems = 0
				repo.p.ConfigValues["max_items"] = 7
			}
			run, err := svc.PullAndForward(t.Context(), "news", "manual", opts)
			if err != nil || run.ItemCount != 1 || run.State != "completed" {
				t.Fatal(run, err)
			}
			if (hours < 0 && repo.historyReads != 0) || (hours >= 0 && repo.historyReads != 1) {
				t.Fatal(repo.historyReads)
			}
		})
	}
}

func TestPullAndForwardAllRecentAndHistoryFailureDoNotSend(t *testing.T) {
	for _, fail := range []bool{false, true} {
		repo := &forwardRepo{pullRepo: &pullRepo{p: store.ExternalPlugin{ExternalManifest: store.ExternalManifest{PluginID: "news", Mode: "http"}, Enabled: true, GrantedCapabilities: []string{"pull_read"}}}, ledger: &fakeExternal{enabled: true, runs: map[string]store.ExternalRun{}}, history: []store.ExternalRun{{State: "completed", CreatedAt: time.Now().Add(-time.Hour), Summary: json.RawMessage(`{"items":[{"links":["https://source.test/a"]}]}`)}}}
		if fail {
			repo.historyErr = errors.New("fixture database failure")
		}
		plugin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(PullResponse{Items: []PullItem{{Title: "已推内容", URL: "https://source.test/a"}}})
		}))
		repo.p.EndpointURL = plugin.URL
		svc := ExternalService{HTTPClient: plugin.Client(), Open: func(context.Context) (ExternalRepository, error) { return repo, nil }, SummarizeBriefing: func(context.Context, []PullItem) ([]qq.ForwardNode, json.RawMessage, string, error) {
			t.Error("summarized duplicate content")
			return nil, nil, "", nil
		}}
		_, err := svc.PullAndForward(t.Context(), "news", "manual")
		plugin.Close()
		if err == nil || len(repo.ledger.runs) != 1 || repo.ledger.finish.State != "failed" {
			t.Fatal(err, repo.ledger.finish)
		}
		if !fail && err.Error() != "近期已推内容去重后暂无新热点，可稍后再试或在面板将去重窗口改为「不去重」" {
			t.Fatal(err)
		}
	}
}
