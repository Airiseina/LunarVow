package storage

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type blobTransport func(*http.Request) (*http.Response, error)

func (f blobTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSeaweedReadTenMiBLimit(t *testing.T) {
	for _, declared := range []bool{true, false} {
		for _, size := range []int{5<<20 + 1, 10 << 20, 10<<20 + 1} {
			s := SeaweedFSBlobStore{FilerURL: "http://filer:8888", Client: &http.Client{Transport: blobTransport(func(*http.Request) (*http.Response, error) {
				length := int64(-1)
				if declared {
					length = int64(size)
				}
				return &http.Response{StatusCode: 200, ContentLength: length, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", size)))}, nil
			})}}
			raw, err := s.Get(context.Background(), "/sticker.gif")
			if size <= 10<<20 {
				if err != nil || len(raw) != size {
					t.Fatal(size, len(raw), err)
				}
			} else if err == nil || err.Error() != "SeaweedFS 图片读取失败或超过 10 MiB" {
				t.Fatal("oversize accepted", err)
			}
		}
	}
}
