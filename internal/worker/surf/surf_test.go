package surf

import (
	"context"
	"errors"
	"lunarvow/internal/task"
	"net/netip"
	"strings"
	"testing"
)

type lookupFunc func(context.Context, string) ([]task.Hit, error)

func (f lookupFunc) Search(c context.Context, q string) ([]task.Hit, error) { return f(c, q) }
func TestDisabledSurfHasZeroRemoteCalls(t *testing.T) {
	calls := 0
	w := Worker{Lookup: lookupFunc(func(context.Context, string) ([]task.Hit, error) { calls++; return nil, nil }), Queries: func(context.Context, task.SurfContext) ([]string, error) { calls++; return nil, nil }}
	if _, e := w.Run(t.Context(), false, task.SurfContext{}); e != nil || calls != 0 {
		t.Fatal(calls, e)
	}
}
func TestSurfBoundsAndSnippetFallback(t *testing.T) {
	calls := 0
	w := Worker{Lookup: lookupFunc(func(c context.Context, q string) ([]task.Hit, error) {
		calls++
		if _, ok := c.Deadline(); !ok {
			t.Fatal("missing deadline")
		}
		return []task.Hit{{Title: "公开资料", URL: "http://127.0.0.1/article", Snippet: "原始摘要"}}, nil
	}), Queries: func(context.Context, task.SurfContext) ([]string, error) {
		return []string{"兴趣1", "兴趣2", "忽略第三条"}, nil
	}}
	h, e := w.Run(t.Context(), true, task.SurfContext{})
	if e != nil || calls != 2 || len(h) != 1 || h[0].Snippet != "原始摘要" {
		t.Fatal(h, e, calls)
	}
	w.Queries = func(context.Context, task.SurfContext) ([]string, error) { return nil, errors.New("fake") }
	if _, e = w.Run(t.Context(), true, task.SurfContext{}); e == nil {
		t.Fatal("missing query failure")
	}
}
func TestSurfConfigurableItemLimit(t *testing.T) {
	w := Worker{Lookup: lookupFunc(func(c context.Context, q string) ([]task.Hit, error) {
		return []task.Hit{
			{Title: q + "-1", URL: "http://127.0.0.1/" + q + "/1", Snippet: "摘要1"},
			{Title: q + "-2", URL: "http://127.0.0.1/" + q + "/2", Snippet: "摘要2"},
			{Title: q + "-3", URL: "http://127.0.0.1/" + q + "/3", Snippet: "摘要3"},
		}, nil
	}), Queries: func(context.Context, task.SurfContext) ([]string, error) {
		return []string{"q1", "q2"}, nil
	}}
	h, e := w.Run(t.Context(), true, task.SurfContext{}, 5)
	if e != nil || len(h) != 5 {
		t.Fatalf("expected 5 hits, got %d err=%v", len(h), e)
	}
	h, e = w.Run(t.Context(), true, task.SurfContext{}, 1)
	if e != nil || len(h) != 1 {
		t.Fatalf("expected 1 hit, got %d err=%v", len(h), e)
	}
}
func TestPublicFetchAndBodyBound(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.1.2.3", "169.254.169.254", "100.64.1.1", "::1", "::ffff:192.168.1.1"} {
		if PublicIP(netip.MustParseAddr(ip)) {
			t.Fatal(ip)
		}
	}
	if !PublicIP(netip.MustParseAddr("1.1.1.1")) {
		t.Fatal("public IP denied")
	}
	text := Extract([]byte("<script>SECRET</script><style>SECRET</style><p>公开正文</p>" + strings.Repeat("中", 900)))
	if strings.Contains(text, "SECRET") || len([]rune(text)) != 700 {
		t.Fatal(text)
	}
}
