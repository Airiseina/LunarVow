package briefing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"lunarvow/internal/task"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

type collectionActivity struct{ calls, active, max atomic.Int32 }

func (a *collectionActivity) enter() func() {
	n := a.active.Add(1)
	for {
		old := a.max.Load()
		if old >= n || a.max.CompareAndSwap(old, n) {
			break
		}
	}
	return func() { a.active.Add(-1) }
}
func (a *collectionActivity) Search(ctx context.Context, _ string) ([]task.Hit, error) {
	defer a.enter()()
	a.calls.Add(1)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(10 * time.Millisecond):
	}
	return []task.Hit{{Title: "同一事件", URL: "https://example.org/event", Snippet: "原始摘要", Engine: "test"}}, nil
}
func TestCollectorBoundsQueriesAndCountsDistinctFeeds(t *testing.T) {
	activity := &collectionActivity{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer activity.enter()()
		time.Sleep(10 * time.Millisecond)
		io.WriteString(w, `<rss><channel><item><title>同一事件</title><link>https://example.org/event?utm_source=rss</link></item></channel></rss>`)
	}))
	defer server.Close()
	topics := []string{}
	for i := range 12 {
		topics = append(topics, fmt.Sprintf("主题%d", i))
	}
	plan := QueryPlan{Topics: topics, Sources: []SourceConfig{{ID: 1, Kind: "rss", Name: "相同显示名", URL: server.URL + "/one", Enabled: true}, {ID: 2, Kind: "rss", Name: "相同显示名", URL: server.URL + "/two", Enabled: true}}}
	out, err := (Collector{Lookup: activity}).Collect(context.Background(), plan)
	if err != nil || len(out.Candidates) != 1 || out.Candidates[0].HitSources != 3 || activity.calls.Load() != 8 || activity.max.Load() > 3 {
		t.Fatal(out, err, activity.calls.Load(), activity.max.Load())
	}
}

func TestTextFallbackStaysBoundedAndPreservesLinks(t *testing.T) {
	edition := Edition{}
	for i := range 30 {
		edition.Items = append(edition.Items, Item{Topic: "主题", Title: strings.Repeat("标题", 60), Summary: strings.Repeat("摘要", 120), Source: "来源", URL: "https://example.org/" + strings.Repeat("a", 2000) + fmt.Sprint(i)})
	}
	_, _, text := Forward("10001", Recipient{Kind: "dm", TargetID: "20001"}, edition, time.Now())
	if utf8.RuneCountInString(text) > 5000 || !strings.Contains(text, edition.Items[0].URL) || !strings.Contains(text, "完整内容见管理面板归档") {
		t.Fatal("unbounded or damaged fallback")
	}
}

func TestFeedsAndHotShapes(t *testing.T) {
	for _, tc := range []struct{ raw, title, link string }{
		{`<rss version="2.0"><channel><item><title>A &amp; B</title><link>https://example.org/a</link><description><![CDATA[<p>摘要<script>bad()</script></p>]]></description><pubDate>Wed, 02 Dec 2026 09:00:00 +0800</pubDate></item></channel></rss>`, "A & B", "https://example.org/a"},
		{`<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>Atom</title><link rel="self" href="/feed"/><link rel="alternate" href="https://example.org/b"/><summary>摘要</summary><updated>2026-12-02T09:00:00+08:00</updated></entry></feed>`, "Atom", "https://example.org/b"},
		{`<feed xmlns="http://www.w3.org/2005/Atom"><entry><title type="xhtml"><div xmlns="http://www.w3.org/1999/xhtml">XHTML</div></title><link href="https://example.org/c"/><content type="xhtml"><div xmlns="http://www.w3.org/1999/xhtml"><p>摘要</p><script>bad()</script></div></content><updated>2026-12-02T09:00:00+08:00</updated></entry></feed>`, "XHTML", "https://example.org/c"},
	} {
		items, e := ParseFeed([]byte(tc.raw))
		if e != nil || len(items) != 1 || items[0].Title != tc.title || items[0].URL != tc.link || items[0].Snippet != "摘要" || items[0].PublishedAt.IsZero() {
			t.Fatalf("feed: %+v %v", items, e)
		}
	}
	for _, raw := range []string{`[{"title":"热点","url":"https://example.org/a","hot":234}]`, `{"data":[{"title":"热点","mobileUrl":"https://example.org/a","desc":"摘要"}]}`, `{"items":[{"title":"热点","link":"https://example.org/a","rank":2}]}`, `{"results":{"items":[{"title":"热点","url":"https://example.org/a"}]}}`, `[{"data":{"items":[{"title":"热点","url":"https://example.org/a"}]}}]`} {
		items, e := ParseHotJSON([]byte(raw))
		if e != nil || len(items) != 1 || items[0].URL != "https://example.org/a" {
			t.Fatal(raw, items, e)
		}
	}
}
func TestOperatorInternalSourcesAndArticleBoundary(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("topic") != "游戏" {
			t.Error("lost query")
		}
		if r.URL.Path == "/rss" {
			io.WriteString(w, `<rss><channel><item><title>内部订阅</title><link>/article?a=1</link></item></channel></rss>`)
		} else {
			io.WriteString(w, `{"data":[{"title":"内部热榜","url":"https://example.org/a"}]}`)
		}
	}))
	defer server.Close()
	for _, kind := range []string{"rss", "hot_json"} {
		items, e := (FeedSource{Config: SourceConfig{Name: "内部源", Kind: kind, URL: server.URL + "/" + kind + "?topic=游戏", Enabled: true}}).Collect(context.Background())
		if e != nil || len(items) != 1 {
			t.Fatal(items, e)
		}
	}
	if _, e := FetchArticle(context.Background(), server.URL+"/rss?topic=游戏"); e == nil {
		t.Fatal("article reached loopback")
	}
	if calls != 2 {
		t.Fatal("article request escaped SSRF boundary")
	}
	for _, ip := range []string{"127.0.0.1", "10.0.0.1", "192.168.0.1", "169.254.169.254", "::1", "fc00::1", "::ffff:127.0.0.1", "fe80::1", "0.0.0.0"} {
		if publicIP(net.ParseIP(ip)) {
			t.Fatal("accepted private IP", ip)
		}
	}
	for _, raw := range []string{"file:///tmp/a", "http://user:pass@example.org/", "gopher://example.org/"} {
		if ValidateURL(raw) == nil {
			t.Fatal("accepted invalid operator URL")
		}
	}
	if got := PlainText(`<main>正文<p>新闻</p><nav>导航</nav><script>凭据</script><style>css</style></main>`); got != "正文 新闻" {
		t.Fatal(got)
	}
}

func TestFetchArticleLargePrefixAndHeaders(t *testing.T) {
	const headline = "大页面中仍然可用的新闻正文"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "LunarVow/briefing" || r.Header.Get("Accept") != "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8" {
			t.Error("missing article request headers", r.Header)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// The useful text is beyond the old 128 KiB cap; the final HTML is cut
		// inside an element at 256 KiB and must still parse successfully.
		io.WriteString(w, "<html><script>"+strings.Repeat("x", 160<<10)+"</script><main>"+headline+"<p>"+strings.Repeat("后文", 150<<10))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	text, err := fetchArticle(ctx, server.Client(), server.URL)
	if err != nil || !strings.Contains(text, headline) {
		t.Fatal("large page discarded", text, err)
	}
	// The public entry point still enforces dialPublic, even for the same page.
	if _, err = FetchArticle(ctx, server.URL); err == nil {
		t.Fatal("public article fetch allowed loopback")
	}
}
func TestCanonicalMergeResonanceSeenAndDeterminism(t *testing.T) {
	const clean = "https://example.org/a?id=7"
	if got := CanonicalURL("https://EXAMPLE.org/a?utm_source=test&spm=2&fbclid=3&ref=x&id=7#part"); got != clean {
		t.Fatal(got)
	}
	now := time.Now()
	candidates := []Candidate{
		{Title: "事件 A！", URL: clean, SourceName: "搜索", SourceKind: "search", Rank: 5, Snippet: "短"},
		{Title: "事件 A", URL: "https://mirror.org/a", SourceName: "RSS", SourceKind: "rss", Rank: 8, Snippet: "较长的摘要", PublishedAt: now},
		{Title: "事件不同标题", URL: "https://mirror.org/a?utm_medium=x", SourceName: "热榜", SourceKind: "hot_json", Rank: 4},
		{Title: "单源第一名", URL: "https://example.org/b", SourceName: "热榜", SourceKind: "hot_json", Rank: 1},
	}
	out := Rank(candidates, QueryPlan{Now: now})
	if len(out) != 2 || out[0].HitSources != 3 || out[0].Snippet != "较长的摘要" {
		t.Fatalf("merge/rank %+v", out)
	}
	if len(Rank(candidates, QueryPlan{Now: now, Seen: map[string]bool{Fingerprint("url:https://mirror.org/a"): true}})) != 1 {
		t.Fatal("seen alias wasn't filtered")
	}
	for range 20 {
		if !reflect.DeepEqual(out, Rank(candidates, QueryPlan{Now: now})) {
			t.Fatal("ranking is nondeterministic")
		}
	}
}

func TestHotHeatRanking(t *testing.T) {
	items, err := ParseHotJSON([]byte(`{"data":[{"title":"低热度","url":"https://example.org/low","hot":90},{"title":"高热度","url":"https://example.org/high","hot":"2万"}]}`))
	if err != nil || items[0].Title != "高热度" || items[0].Rank != 1 {
		t.Fatal(items, err)
	}
}
func TestSummaryLinksFencesAndGracefulFallback(t *testing.T) {
	c := Candidate{Title: "新闻", URL: "https://example.org/a", SourceName: "真实源", Snippet: "事实摘录", Fingerprints: []string{"hash"}}
	raw := "<think>分析</think>\n```json\n" + `{"items":[{"topic":"科技","title":"新消息","summary":"结论","source":"编造来源","url":"https://example.org/a"}]}` + "\n```"
	items, e := ParseSummary(raw, []Candidate{c}, 3)
	if e != nil || len(items) != 1 || items[0].Source != "真实源" {
		t.Fatal(items, e)
	}
	if _, e = ParseSummary(strings.ReplaceAll(raw, "example.org/a", "fake.org/fabricated"), []Candidate{c}, 3); e == nil {
		t.Fatal("fabricated URL accepted")
	}
	consumer := BriefingConsumer{Summarize: func(context.Context, []Candidate, int) ([]Item, error) { return nil, errors.New("timeout") }}
	edition, e := consumer.Consume(context.Background(), Collection{Candidates: []Candidate{c}}, 3)
	if e != nil || len(edition.Warnings) != 1 || len(edition.Items) != 1 || edition.Items[0].Summary != "事实摘录" || len(edition.Fingerprints) != 1 {
		t.Fatal(edition, e)
	}
	_, e = consumer.Consume(context.Background(), Collection{}, 3)
	if e != nil {
		t.Fatal(e)
	}
}

func TestSummaryKeepsValidItemsAndRestoresCandidateURLs(t *testing.T) {
	candidates := []Candidate{
		{Title: "一", URL: "https://example.org/article/?id=7&utm_source=rss", SourceName: "真实来源一"},
		{Title: "二", URL: "https://example.org/two", SourceName: "真实来源二"},
		{Title: "三", URL: "https://example.org/three", SourceName: "真实来源三"},
	}
	valid := func(i int) Item {
		return Item{Topic: "科技", Title: candidates[i].Title, Summary: "总结", Source: "模型自填来源", URL: candidates[i].URL}
	}
	first, second, third := valid(0), valid(1), valid(2)
	equivalent := first
	equivalent.URL = "https://EXAMPLE.org/article?id=7#section"
	fabricated := first
	fabricated.URL = "https://fake.org/article"
	emptyTitle := first
	emptyTitle.Title = " \t"
	emptySummary := first
	emptySummary.Summary = ""
	emptyTopic := first
	emptyTopic.Topic = "\n"
	for _, tc := range []struct {
		name  string
		items []Item
		limit int
		want  []Item
	}{
		{"over limit", []Item{first, second, third}, 2, []Item{first, second}},
		{"mixed invalid and duplicate", []Item{fabricated, emptyTitle, first, equivalent, emptySummary, emptyTopic, second, third}, 2, []Item{first, second}},
		{"canonical match", []Item{equivalent, second}, 3, []Item{first, second}},
		{"intentional empty", []Item{}, 3, []Item{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]any{"items": tc.items})
			got, err := ParseSummary("<think>分析</think>\n```json\n"+string(raw)+"\n```", candidates, tc.limit)
			want := append([]Item{}, tc.want...)
			for i := range want {
				for _, c := range candidates {
					if want[i].URL == c.URL {
						want[i].Source = c.SourceName
					}
				}
			}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v, want %+v, err %v", got, want, err)
			}
		})
	}
	for _, raw := range []string{`{"items":[{"topic":"科技","title":"标题","summary":"总结","url":"https://fake.org/article"}]}`, `{"items":null}`, `{}`, `{"items":`, "no JSON"} {
		if _, err := ParseSummary(raw, candidates, 3); err == nil {
			t.Fatal("invalid summary accepted", raw)
		}
	}
	// An escaped slash is part of a path, not an omitted terminal separator.
	encoded := []Candidate{{URL: "https://example.org/article%2F", SourceName: "来源"}}
	raw, _ := json.Marshal(map[string]any{"items": []Item{{Topic: "科技", Title: "标题", Summary: "总结", URL: "https://example.org/article"}}})
	if _, err := ParseSummary(string(raw), encoded, 3); err == nil {
		t.Fatal("different path matched candidate")
	}
}
func TestForwardNodeAndFallbackProtocol(t *testing.T) {
	edition := Edition{Items: []Item{{"科技", "标题", "摘要", "来源", "https://example.org/a"}}}
	for _, kind := range []string{"dm", "group"} {
		op, params, text := Forward("10001", Recipient{Kind: kind, TargetID: "20001"}, edition, time.Now())
		if !strings.Contains(op, "forward_msg") || !strings.Contains(text, "https://example.org/a") {
			t.Fatal(op, text)
		}
		raw, e := json.Marshal(params)
		if e != nil {
			t.Fatal(e)
		}
		var payload struct {
			Messages []struct {
				Type string
				Data struct {
					UIN     json.Number `json:"uin"`
					Name    string
					Content []struct {
						Type string
						Data map[string]string
					}
				}
			}
		}
		if json.Unmarshal(raw, &payload) != nil || len(payload.Messages) != 2 || payload.Messages[1].Type != "node" || payload.Messages[1].Data.UIN != "10001" || payload.Messages[1].Data.Content[0].Type != "text" {
			t.Fatalf("invalid node %s", raw)
		}
		fallback, p := TextParams(Recipient{Kind: kind, TargetID: "20001"}, text)
		if strings.Contains(fallback, "forward") || p["messages"] != nil || p["message"] == nil {
			t.Fatal(fallback, p)
		}
	}
	if !ProtocolRejected(1404) || !ProtocolRejected(100) || ProtocolRejected(0) {
		t.Fatal("protocol classification")
	}
}
