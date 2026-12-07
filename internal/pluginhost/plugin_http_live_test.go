package pluginhost

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type pluginHTTPTransport func(*http.Request) (*http.Response, error)

func (f pluginHTTPTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestHTTPPluginTimeoutsAndDiagnostics(t *testing.T) {
	for _, path := range []string{"pull", "actions/run", "manifest"} {
		want := 20 * time.Second
		if path != "manifest" {
			want = 55 * time.Second
		}
		s := ExternalService{HTTPClient: &http.Client{Transport: pluginHTTPTransport(func(r *http.Request) (*http.Response, error) {
			d, ok := r.Context().Deadline()
			if !ok || time.Until(d) > want || time.Until(d) < want-time.Second {
				t.Fatal(path, time.Until(d))
			}
			return &http.Response{StatusCode: 502, Body: io.NopCloser(strings.NewReader(`{"error":"素材源故障 token=private-value"}`)), Header: make(http.Header)}, nil
		})}}
		e := s.httpPlugin(t.Context(), "http://plugin.local", "private-value", "POST", path, nil, nil)
		if e == nil || !strings.Contains(e.Error(), "素材源故障") || strings.Contains(e.Error(), "private-value") {
			t.Fatal(e)
		}
	}
	s := ExternalService{HTTPClient: &http.Client{Transport: pluginHTTPTransport(func(r *http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded })}}
	if e := s.httpPlugin(t.Context(), "http://plugin.local", "", "POST", "pull", nil, nil); e == nil || e.Error() != "插件响应超时" || !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	if got := pluginDiagnostic("Cookie: a=private-cookie; b=other-cookie"); strings.Contains(got, "private-cookie") || strings.Contains(got, "other-cookie") {
		t.Fatal(got)
	}
	plain := ExternalService{HTTPClient: &http.Client{Transport: pluginHTTPTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 500, Body: io.NopCloser(strings.NewReader("upstream unavailable")), Header: make(http.Header)}, nil
	})}}
	if e := plain.httpPlugin(t.Context(), "http://plugin.local", "", "POST", "pull", nil, nil); e == nil || !strings.Contains(e.Error(), "upstream unavailable") {
		t.Fatal(e)
	}
}
