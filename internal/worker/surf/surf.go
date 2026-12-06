// Package surf explores public interests in an isolated context, reusing the cloud search client.
package surf

import (
	"context"
	"errors"
	"golang.org/x/net/html"
	"io"
	"log/slog"
	"lunarvow/internal/task"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

type Worker struct {
	Lookup  task.Lookup
	Queries func(context.Context, []string) ([]string, error)
}

func (w Worker) Run(ctx context.Context, enabled bool, tags []string, maxItems ...int) ([]task.Hit, error) {
	if !enabled || w.Lookup == nil || w.Queries == nil {
		return nil, nil
	}
	limit := 2
	if len(maxItems) > 0 && maxItems[0] > 0 {
		limit = min(10, maxItems[0])
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(45+max(0, limit-2)*5)*time.Second)
	defer cancel()
	queries, err := w.Queries(ctx, tags)
	if err != nil {
		return nil, err
	}
	hits := []task.Hit{}
	seen := map[string]bool{}
	var lookupErr error
	searched := false
	slog.InfoContext(ctx, "自主搜索开始", "queries", min(2, len(queries)), "limit", limit)
	for _, q := range queries[:min(2, len(queries))] {
		q = strings.TrimSpace(q)
		if q == "" || len([]rune(q)) > 160 {
			continue
		}
		call, stop := context.WithTimeout(ctx, 10*time.Second)
		found, e := w.Lookup.Search(call, q)
		stop()
		if e != nil {
			lookupErr = e
			continue
		}
		searched = true
		for _, h := range task.ValidHits(found) {
			if seen[h.URL] {
				continue
			}
			seen[h.URL] = true
			if body, e := Fetch(ctx, h.URL); e == nil && body != "" {
				h.Snippet = body
			}
			hits = append(hits, h)
			if len(hits) == limit {
				return hits, nil
			}
		}
	}
	if !searched && lookupErr != nil {
		return nil, lookupErr
	}
	return hits, nil
}
func PublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !netip.MustParsePrefix("100.64.0.0/10").Contains(ip) && !netip.MustParsePrefix("192.0.0.0/24").Contains(ip)
}
func publicURL(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.User == nil && u.Hostname() != "" && (u.Scheme == "http" || u.Scheme == "https")
}
func Fetch(ctx context.Context, raw string) (string, error) {
	if !publicURL(raw) {
		return "", errors.New("not a public HTTP URL")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = func(c context.Context, network, address string) (net.Conn, error) {
		host, port, e := net.SplitHostPort(address)
		if e != nil {
			return nil, e
		}
		ips, e := net.DefaultResolver.LookupNetIP(c, "ip", host)
		if e != nil {
			return nil, e
		}
		if len(ips) == 0 {
			return nil, errors.New("no public address")
		}
		for _, ip := range ips {
			if !PublicIP(ip) {
				return nil, errors.New("non-public address")
			}
		}
		dial := net.Dialer{Timeout: 3 * time.Second}
		var last error
		for _, ip := range ips {
			conn, e := dial.DialContext(c, network, net.JoinHostPort(ip.String(), port))
			if e == nil {
				return conn, nil
			}
			last = e
		}
		return nil, last
	}
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, Timeout: 5 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 || !publicURL(req.URL.String()) {
			return errors.New("invalid redirect")
		}
		return nil
	}}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if e != nil {
		return "", e
	}
	response, e := client.Do(req)
	if e != nil {
		return "", e
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return "", errors.New("page unavailable")
	}
	rawBody, e := io.ReadAll(io.LimitReader(response.Body, 256<<10))
	if e != nil {
		return "", e
	}
	return Extract(rawBody), nil
}
func Extract(raw []byte) string {
	z := html.NewTokenizer(strings.NewReader(string(raw)))
	var b strings.Builder
	skip := 0
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		token := z.Token()
		switch kind {
		case html.StartTagToken:
			if token.Data == "script" || token.Data == "style" || token.Data == "noscript" {
				skip++
			}
		case html.EndTagToken:
			if (token.Data == "script" || token.Data == "style" || token.Data == "noscript") && skip > 0 {
				skip--
			}
		case html.TextToken:
			if skip == 0 {
				b.WriteString(token.Data)
				b.WriteByte(' ')
			}
		}
		if b.Len() > 16000 {
			break
		}
	}
	text := []rune(strings.Join(strings.Fields(b.String()), " "))
	return string(text[:min(700, len(text))])
}
