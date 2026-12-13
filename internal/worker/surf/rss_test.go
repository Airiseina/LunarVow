package surf

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"lunarvow/internal/task"
)

func TestRSSJoinsSurfWithoutSearchAndDisabledHasZeroCalls(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Write([]byte(`<rss><channel><item><title>标题</title><link>https://example.com/1</link><description>真实正文</description></item></channel></rss>`))
	}))
	defer server.Close()
	worker := Worker{RSSURLs: []string{server.URL}, RSS: &RSSFetcher{Client: server.Client()}}
	if hits, e := worker.Run(t.Context(), false, task.SurfContext{}); e != nil || len(hits) != 0 || calls != 0 {
		t.Fatal(hits, e, calls)
	}
	if hits, e := worker.Run(t.Context(), true, task.SurfContext{}); e != nil || len(hits) != 1 || calls != 1 {
		t.Fatal(hits, e, calls)
	}
}

func TestRSSAndAtomRequireRealSummary(t *testing.T) {
	feeds := []string{
		`<rss version="2.0"><channel><item><title>一个细节</title><link>https://example.com/1</link><description><![CDATA[<p>正文 &amp; 细节</p>]]></description><pubDate>Sun, 13 Dec 2026 10:00:00 +0800</pubDate></item><item><title>只有标题</title><link>https://example.com/2</link></item></channel></rss>`,
		`<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>一个细节</title><link href="/1"/><content type="xhtml"><div xmlns="http://www.w3.org/1999/xhtml"><p>正文 &amp; 细节</p></div></content><published>2026-12-13T10:00:00+08:00</published></entry><entry><title>只有标题</title><link href="/2"/></entry></feed>`,
	}
	for _, raw := range feeds {
		hits, e := ParseFeed([]byte(raw), "https://example.com/feed")
		if e != nil || len(hits) != 1 {
			t.Fatal(hits, e)
		}
		if hits[0].Snippet != "正文 & 细节" || hits[0].PublishedAt == nil || hits[0].URL != "https://example.com/1" {
			t.Fatal(hits[0])
		}
	}
}
func TestRSSConditionalAndBoundedFetch(t *testing.T) {
	count := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count++
		if count == 1 {
			if _, ok := r.Header["If-None-Match"]; ok {
				t.Error("initial empty ETag header sent")
			}
			if _, ok := r.Header["If-Modified-Since"]; ok {
				t.Error("initial empty modified header sent")
			}
			if r.UserAgent() == "" || r.UserAgent() == "Go-http-client/1.1" {
				t.Error("missing feed user agent")
			}
			if r.Header.Get("Accept") != "application/rss+xml, application/atom+xml, application/xml, text/xml;q=0.9" {
				t.Error("missing feed Accept")
			}
		}
		if count > 1 {
			if r.Header.Get("If-None-Match") != `"feed-v1"` || r.Header.Get("If-Modified-Since") != "Sun, 13 Dec 2026 02:00:00 GMT" {
				t.Error("validators not sent")
			}
			w.WriteHeader(304)
			return
		}
		w.Header().Set("ETag", `"feed-v1"`)
		w.Header().Set("Last-Modified", "Sun, 13 Dec 2026 02:00:00 GMT")
		w.Write([]byte(`<rss><channel><item><title>标题</title><link>https://example.com/1</link><description>正文</description></item></channel></rss>`))
	}))
	defer server.Close()
	f := &RSSFetcher{Client: server.Client()}
	if hits, e := f.Fetch(t.Context(), server.URL); e != nil || len(hits) != 1 {
		t.Fatal(hits, e)
	} else {
		f.claim(hits[0].URL)
	}
	if hits, e := f.Fetch(t.Context(), server.URL); e != nil || len(hits) != 0 {
		t.Fatal(hits, e)
	}
	count = 0
	f = &RSSFetcher{Client: server.Client(), MaxBytes: 10}
	if _, e := f.Fetch(t.Context(), server.URL); e == nil {
		t.Fatal("oversized feed accepted")
	}
}

func TestRSSRunsProgressWithoutValidatorsAndShareQuotaWithSearch(t *testing.T) {
	for _, limit := range []int{2, 4} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			var requests, searches atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				for _, header := range []string{"If-None-Match", "If-Modified-Since"} {
					if _, ok := r.Header[header]; ok {
						t.Errorf("empty header without validators: %s", header)
					}
				}
				fmt.Fprint(w, "<rss><channel>")
				for i := 1; i <= 4; i++ {
					fmt.Fprintf(w, `<item><title>条目 %d</title><link>https://example.com%s/%d</link><description>真实摘要</description></item>`, i, r.URL.Path, i)
				}
				fmt.Fprint(w, "</channel></rss>")
			}))
			defer server.Close()
			worker := Worker{RSSURLs: []string{server.URL + "/a", server.URL + "/b"}, RSS: &RSSFetcher{Client: server.Client()}, Queries: func(context.Context, task.SurfContext) ([]string, error) { return []string{"search"}, nil }, Lookup: lookupFunc(func(context.Context, string) ([]task.Hit, error) {
				searches.Add(1)
				return []task.Hit{{Title: "搜索1", URL: "http://127.0.0.1/search/1", Snippet: "搜索摘要1"}, {Title: "搜索2", URL: "http://127.0.0.1/search/2", Snippet: "搜索摘要2"}}, nil
			})}
			seen := map[string]bool{}
			for run := 0; run < 2; run++ {
				hits, e := worker.Run(t.Context(), true, task.SurfContext{}, limit)
				if e != nil || len(hits) != limit {
					t.Fatal(hits, e)
				}
				rss, search := 0, 0
				for _, h := range hits {
					if strings.HasPrefix(h.URL, "https://example.com/") {
						rss++
						if seen[h.URL] {
							t.Fatal("RSS repeated", h.URL)
						}
						seen[h.URL] = true
					} else {
						search++
					}
				}
				if rss != limit/2 || search != limit-limit/2 {
					t.Fatal(rss, search)
				}
			}
			if searches.Load() != 2 || requests.Load() != 4 {
				t.Fatal(searches.Load(), requests.Load())
			}
			if !seen["https://example.com/a/1"] || !seen["https://example.com/b/1"] {
				t.Fatal("source rotation starved a source", seen)
			}
		})
	}
}

func TestRSSOnlyUsesFullQuotaAndKeepsUnselectedItemsAfter304(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(304)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		fmt.Fprint(w, "<rss><channel>")
		for i := 1; i <= 4; i++ {
			fmt.Fprintf(w, `<item><title>条目</title><link>https://example.com/%d</link><description>摘要</description></item>`, i)
		}
		fmt.Fprint(w, "</channel></rss>")
	}))
	defer server.Close()
	worker := Worker{RSSURLs: []string{server.URL}, RSS: &RSSFetcher{Client: server.Client()}}
	for run := 0; run < 2; run++ {
		hits, e := worker.Run(t.Context(), true, task.SurfContext{})
		if e != nil || len(hits) != 2 {
			t.Fatal(hits, e)
		}
		for i, h := range hits {
			if h.URL != fmt.Sprintf("https://example.com/%d", run*2+i+1) {
				t.Fatal("unselected item lost or repeated", hits)
			}
		}
	}
	if hits, e := worker.Run(t.Context(), true, task.SurfContext{}); e != nil || len(hits) != 0 {
		t.Fatal(hits, e)
	}
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
}

func TestRSSEmittedSetBoundedAndClaimsAtomic(t *testing.T) {
	f := &RSSFetcher{}
	for i := 0; i <= rssEmittedLimit; i++ {
		f.claim(fmt.Sprint(i))
	}
	if len(f.emitted) != rssEmittedLimit || len(f.emittedOrder) != rssEmittedLimit || f.emitted["0"] {
		t.Fatal("emitted set not bounded")
	}
	var claims atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if f.claim("same") {
				claims.Add(1)
			}
		})
	}
	wg.Wait()
	if claims.Load() != 1 {
		t.Fatal("concurrent duplicate", claims.Load())
	}
}
