package diagnostics

import (
	"net/http"
	"net/url"
	"testing"
)

func TestNewProxyClientConfiguresProxyWithoutAffectingDefaultClient(t *testing.T) {
	base := NewClient()
	if tr, ok := base.Transport.(*http.Transport); !ok || tr.Proxy != nil {
		t.Fatal("default client must keep Proxy == nil")
	}
	for _, raw := range []string{"http://127.0.0.1:7890", "https://proxy.example:8443", "socks5://127.0.0.1:7891", "socks5h://user:pass@127.0.0.1:7891"} {
		c, err := NewProxyClient(raw)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		tr, ok := c.Transport.(*http.Transport)
		if !ok || tr.Proxy == nil {
			t.Fatalf("%s: missing proxy transport", raw)
		}
		req := &http.Request{URL: &url.URL{Scheme: "https", Host: "api.search.brave.com"}}
		got, err := tr.Proxy(req)
		if err != nil || got == nil || got.String() != raw {
			t.Fatalf("%s: got %v (%v)", raw, got, err)
		}
	}
	for _, bad := range []string{"", "ftp://127.0.0.1:21", "http://", "socks5://127.0.0.1:7891#frag"} {
		if _, err := NewProxyClient(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}
