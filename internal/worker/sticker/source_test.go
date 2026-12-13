package sticker

import (
	"context"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"lunarvow/internal/qq"
)

type imageTransport func(*http.Request) (*http.Response, error)

func (f imageTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestScopedQQImageReferences(t *testing.T) {
	for _, host := range []string{"multimedia.nt.qq.com", "p.qpic.cn", "img.qq.com.cn", "pic.gtimg.cn"} {
		if key, _ := Reference(qq.Segment{Type: "image", Data: map[string]string{"url": "https://" + host + "/a"}}); key == "" {
			t.Fatal("official subdomain rejected", host)
		}
	}
	for _, address := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "::1", "::ffff:127.0.0.1"} {
		if publicIP(netip.MustParseAddr(address).Unmap()) {
			t.Fatal("private destination accepted", address)
		}
	}
	for _, raw := range []string{"file:///tmp/private.png", "https://gchat.qpic.cn.example.org/x", "https://user@gchat.qpic.cn/x", "https://127.0.0.1/x"} {
		if k, _ := Reference(qq.Segment{Type: "image", Data: map[string]string{"url": raw}}); k != "" {
			t.Fatalf("accepted %s", raw)
		}
	}
	const file = "0123456789abcdef0123456789abcdef.png"
	key, ref := Reference(qq.Segment{Type: "image", Data: map[string]string{"file": file, "extra": "drop"}})
	if key == "" || len(ref.Data) != 1 {
		t.Fatal(key, ref)
	}
	client := &http.Client{Transport: imageTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://gchat.qpic.cn/test" {
			t.Fatal(r.URL)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("QQ image"))}, nil
	})}
	got, err := Download(context.Background(), client, ref, func(_ context.Context, id string) (string, error) {
		if id != file {
			t.Fatal(id)
		}
		return "http://gchat.qpic.cn/test", nil
	})
	if err != nil || string(got) != "QQ image" {
		t.Fatal(err, string(got))
	}
}

func TestDownloadWithIndependentLimits(t *testing.T) {
	ref := qq.Segment{Type: "image", Data: map[string]string{"url": "https://gchat.qpic.cn/test"}}
	for _, limit := range []int64{MaxBytes, MaxChatImageBytes} {
		for _, declared := range []bool{false, true} {
			for _, size := range []int64{limit, limit + 1} {
				client := &http.Client{Transport: imageTransport(func(*http.Request) (*http.Response, error) {
					length := int64(-1)
					if declared {
						length = size
					}
					return &http.Response{StatusCode: 200, Header: http.Header{}, ContentLength: length, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", int(size))))}, nil
				})}
				body, err := DownloadWithLimit(t.Context(), client, ref, nil, limit)
				if (err == nil) != (size <= limit) || (err == nil && int64(len(body)) != size) {
					t.Fatal(limit, size, declared, len(body), err)
				}
				if limit == MaxBytes && size == limit {
					if raw, err := Download(t.Context(), client, ref, nil); err != nil || int64(len(raw)) != limit {
						t.Fatal("sticker wrapper limit", len(raw), err)
					}
				}
			}
		}
	}
	for _, limit := range []int64{-1, 0, 1<<63 - 1} {
		if _, err := DownloadWithLimit(t.Context(), nil, ref, nil, limit); err == nil {
			t.Fatal("invalid limit accepted", limit)
		}
	}
}
