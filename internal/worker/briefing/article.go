package briefing

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
)

func PlainText(raw string) string {
	n, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return ""
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "nav", "header", "footer", "noscript":
				return
			}
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			b.WriteByte(' ')
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}
func publicIP(ip net.IP) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast()
}
func dialPublic(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, errors.New("no public address")
	}
	for _, ip := range ips {
		if !publicIP(ip.IP) {
			return nil, errors.New("article address is not public")
		}
	}
	var last error
	for _, ip := range ips {
		conn, e := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if e == nil {
			return conn, nil
		}
		last = e
	}
	return nil, last
}
func FetchArticle(ctx context.Context, raw string) (string, error) {
	if e := ValidateURL(raw); e != nil {
		return "", e
	}
	ctx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	tr := &http.Transport{DialContext: dialPublic, TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 4 * time.Second}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("too many redirects")
		}
		return ValidateURL(r.URL.String())
	}}
	return fetchArticle(ctx, client, raw)
}

func fetchArticle(ctx context.Context, client *http.Client, raw string) (string, error) {
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if e != nil {
		return "", e
	}
	req.Header.Set("User-Agent", "LunarVow/briefing")
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")
	res, e := client.Do(req)
	if e != nil {
		return "", errors.New("文章抓取不可用")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", errors.New("article HTTP error")
	}
	// Parse a bounded prefix: a large page can still contain a useful article.
	data, e := io.ReadAll(io.LimitReader(res.Body, 256<<10))
	if e != nil {
		return "", errors.New("article body read failed")
	}
	return Clip(PlainText(string(data)), 700), nil
}
func enrichArticles(ctx context.Context, items []Candidate) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 2)
	count := 0
	for i := range items {
		if len([]rune(items[i].Snippet)) >= 60 {
			continue
		}
		if count >= 6 {
			break
		}
		count++
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			if text, e := FetchArticle(ctx, items[i].URL); e == nil && len([]rune(text)) > len([]rune(items[i].Snippet)) {
				items[i].Snippet = text
			}
		})
	}
	wg.Wait()
}
