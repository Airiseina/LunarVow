// Package surf explores public interests in an isolated context, reusing the cloud search client.
package surf

import (
	"context"
	"errors"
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
	RSSURLs []string
	RSS     *RSSFetcher
	Lookup  task.Lookup
	Queries func(context.Context, task.SurfContext) ([]string, error)
}

func (w Worker) Run(ctx context.Context, enabled bool, tags task.SurfContext, maxItems ...int) ([]task.Hit, error) {
	if !enabled || ((w.Lookup == nil || w.Queries == nil) && len(w.RSSURLs) == 0) {
		return nil, nil
	}
	limit := 2
	if len(maxItems) > 0 && maxItems[0] > 0 {
		limit = min(10, maxItems[0])
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(45+max(0, limit-2)*5)*time.Second)
	defer cancel()
	hits := []task.Hit{}
	seen := map[string]bool{}
	hasSearch := w.Lookup != nil && w.Queries != nil
	if len(w.RSSURLs) > 0 {
		fetcher := w.RSS
		if fetcher == nil {
			fetcher = &RSSFetcher{}
		}
		rssLimit := limit
		if hasSearch && limit >= 2 {
			rssLimit = max(1, limit/2)
		}
		start := fetcher.sourceStart(len(w.RSSURLs))
		batches := make([][]task.Hit, len(w.RSSURLs))
		for i := range w.RSSURLs {
			raw := w.RSSURLs[(start+i)%len(w.RSSURLs)]
			found, e := fetcher.Fetch(ctx, raw)
			if e != nil {
				continue
			}
			batches[i] = found
		}
		// Take one fresh item per source per pass, rotating the first source each run.
		for len(hits) < rssLimit {
			added := false
			for i := range batches {
				for len(batches[i]) > 0 {
					h := batches[i][0]
					batches[i] = batches[i][1:]
					if seen[h.URL] || !fetcher.claim(h.URL) {
						continue
					}
					seen[h.URL] = true
					hits = append(hits, h)
					added = true
					break
				}
				if len(hits) >= rssLimit {
					break
				}
			}
			if !added {
				break
			}
		}
	}
	if !hasSearch || len(hits) >= limit {
		return hits, nil
	}
	queries, err := w.Queries(ctx, tags)
	if err != nil {
		if len(hits) > 0 {
			return hits, nil
		}
		return nil, err
	}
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
			if page, e := FetchPage(ctx, h.URL); e == nil {
				if page.Text != "" {
					h.Snippet = page.Text
				}
				h.Images = page.Images
				h.PublishedAt = page.PublishedAt
			} else {
				slog.WarnContext(ctx, "自主上网页面抓图跳过", "url", h.URL, "reason", e.Error())
			}
			hits = append(hits, h)
			if len(hits) == limit {
				return hits, nil
			}
		}
	}
	if !searched && lookupErr != nil && len(hits) == 0 {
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
	p, e := FetchPage(ctx, raw)
	return p.Text, e
}
func publicClient() (*http.Client, *http.Transport) {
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
	client := http.Client{Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 || !publicURL(req.URL.String()) {
			return errors.New("invalid redirect")
		}
		return nil
	}}

	return &client, tr
}

const browserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

func setBrowserHeaders(req *http.Request, accept, referer string) {
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept", accept)
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	if referer != "" && publicURL(referer) {
		req.Header.Set("Referer", referer)
	}
}

func FetchPage(ctx context.Context, raw string) (Page, error) {
	if !publicURL(raw) {
		return Page{}, errors.New("not a public HTTP URL")
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	client, tr := publicClient()
	defer tr.CloseIdleConnections()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if e != nil {
		return Page{}, e
	}
	setBrowserHeaders(req, "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8", "")
	response, e := client.Do(req)
	if e != nil {
		return Page{}, e
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return Page{}, errors.New("http " + response.Status)
	}
	body, e := io.ReadAll(io.LimitReader(response.Body, 512<<10))
	if e != nil {
		return Page{}, e
	}
	return ExtractPage(body, response.Request.URL.String()), nil
}
