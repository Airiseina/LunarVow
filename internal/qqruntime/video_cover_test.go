package qqruntime

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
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
		if r.URL.Path == "/spi" {
			io.WriteString(w, `{"code":0,"data":{"b_3":"a","b_4":"b"}}`)
			return
		}
		if r.Header.Get("Cookie") != "buvid3=a; buvid4=b" {
			t.Error("missing cookie")
		}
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
	resolver.spiEndpoint = server.URL + "/spi"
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
			if r.URL.Path == "/spi" {
				io.WriteString(w, `{"code":0,"data":{"b_3":"a","b_4":"b"}}`)
				return
			}
			if r.Header.Get("Cookie") != "buvid3=a; buvid4=b" {
				t.Error("missing cookie")
			}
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
		resolver.spiEndpoint = server.URL + "/spi"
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

func TestSPIRefreshAndExpiry(t *testing.T) {
	var spi, views atomic.Int32
	both := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/spi" {
			fmt.Fprintf(w, `{"code":0,"data":{"b_3":"secret%d","b_4":"device"}}`, spi.Add(1))
			return
		}
		n := views.Add(1)
		switch r.Header.Get("Cookie") {
		case "buvid3=secret1; buvid4=device":
			if n == 2 {
				close(both)
			}
			select {
			case <-both:
			case <-r.Context().Done():
				return
			}
			w.WriteHeader(412)
		case "buvid3=secret2; buvid4=device", "buvid3=secret3; buvid4=device":
			io.WriteString(w, `{"code":0,"data":{"pic":"//cdn.example/a"}}`)
		default:
			t.Error("unexpected cookie")
		}
	}))
	defer server.Close()
	r := newCoverResolver(server.URL, server.Client())
	r.spiEndpoint = server.URL + "/spi"
	lookup := func(i int) {
		if r.lookup(t.Context(), fmt.Sprintf("aid=%d", i)) != "https://cdn.example/a" {
			t.Error(i)
		}
	}
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Go(func() { lookup(i) })
	}
	wg.Wait()
	lookup(3)
	if spi.Load() != 2 || views.Load() != 5 || time.Until(r.spi.expires) < 6*time.Hour-time.Minute {
		t.Fatal(spi.Load(), views.Load())
	}
	r.spi.expires = time.Now().Add(-time.Minute)
	lookup(4)
	if spi.Load() != 3 || views.Load() != 6 {
		t.Fatal(spi.Load(), views.Load())
	}
}

func TestCoverFailureLogAndRetryLimit(t *testing.T) {
	var log bytes.Buffer
	old := slog.Default()
	defer slog.SetDefault(old)
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	var views atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/spi" {
			io.WriteString(w, `{"code":0,"data":{"b_3":"secret","b_4":"device"}}`)
			return
		}
		if views.Add(1) > 2 {
			<-r.Context().Done()
			return
		}
		w.WriteHeader(412)
		io.WriteString(w, "sensitive")
	}))
	defer server.Close()
	r := newCoverResolver(server.URL, server.Client())
	r.spiEndpoint = server.URL + "/spi"
	if r.lookup(t.Context(), "aid=1") != qq.DefaultBilibiliIcon || views.Load() != 2 {
		t.Fatal(views.Load())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if r.lookup(ctx, "aid=2") != qq.DefaultBilibiliIcon {
		t.Fatal("missing fallback")
	}
	for _, field := range []string{"stage=view", "reason=", "http_status=412", "duration_ms=", "deadline exceeded"} {
		if !strings.Contains(log.String(), field) {
			t.Fatal(field, log.String())
		}
	}
	if strings.Contains(log.String(), "secret") || strings.Contains(log.String(), "sensitive") {
		t.Fatal("sensitive log")
	}
}
