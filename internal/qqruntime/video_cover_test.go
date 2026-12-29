package qqruntime

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lunarvow/internal/qq"
)

func TestVideoCoverConcurrentCache(t *testing.T) {
	var requests atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "https://www.bilibili.com" || !strings.HasPrefix(r.UserAgent(), "Mozilla/") || r.URL.RawQuery != "bvid=BV1234567890" {
			t.Error(r.URL)
		}
		if requests.Add(1) == 1 {
			close(started)
		}
		<-release
		io.WriteString(w, `{"code":0,"data":{"pic":"http://cdn.example/image.jpg"}}`)
	}))
	defer server.Close()
	resolver := newCoverResolver(server.URL, server.Client())
	video := map[string]any{"jumpUrl": "pages/video/video?bvid=BV1234567890&p=2"}
	lookup := func() {
		if got := resolver.resolve(t.Context(), video); got != "https://cdn.example/image.jpg" {
			t.Error(got)
		}
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(lookup)
	}
	<-started
	close(release)
	wg.Wait()
	lookup()
	if requests.Load() != 1 {
		t.Fatal(requests.Load())
	}
	resolver.entries["bvid=BV1234567890"].expires = time.Now().Add(-time.Minute)
	lookup()
	if requests.Load() != 2 {
		t.Fatal("expired cache hit")
	}
}

func TestVideoCoverFallback(t *testing.T) {
	for _, body := range []string{"bad json", `{"code":-1,"data":{"pic":"https://img.example/a"}}`, `{"data":{"pic":"https://bad@img.example/a"}}`, strings.Repeat(" ", 256<<10) + `{}`, "timeout", "http error", `{"data":{"pic":"//img.example/a"}}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.RawQuery != "aid=73" {
				t.Error(r.URL)
			}
			if body == "timeout" {
				<-r.Context().Done()
				return
			}
			if body == "http error" {
				w.WriteHeader(502)
			}
			io.WriteString(w, body)
		}))
		resolver := newCoverResolver(server.URL, server.Client())
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		got := resolver.resolve(ctx, map[string]any{"webUrl": "https://www.bilibili.com/video/av73"})
		cancel()
		server.Close()
		want := qq.DefaultBilibiliIcon
		if strings.HasPrefix(body, `{"data":{"pic":"//`) {
			want = "https://img.example/a"
		}
		if got != want || got == qq.DefaultBilibiliIcon && len(resolver.entries) != 0 {
			t.Fatal(got)
		}
	}
}
