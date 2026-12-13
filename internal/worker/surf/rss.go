package surf

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"lunarvow/internal/task"
)

type feedText struct {
	Text  string `xml:",chardata"`
	Inner string `xml:",innerxml"`
}

func (t feedText) plain() string {
	v := t.Text
	if strings.TrimSpace(v) == "" {
		v = t.Inner
	}
	return strings.Join(strings.Fields(html.UnescapeString(feedMarkup.ReplaceAllString(v, " "))), " ")
}

var feedMarkup = regexp.MustCompile(`<[^>]*>`)

type rssItem struct {
	Title       string   `xml:"title"`
	Link        string   `xml:"link"`
	PubDate     string   `xml:"pubDate"`
	Description feedText `xml:"description"`
	Encoded     feedText `xml:"encoded"`
}
type atomEntry struct {
	Title     string   `xml:"title"`
	Summary   feedText `xml:"summary"`
	Content   feedText `xml:"content"`
	Published string   `xml:"published"`
	Updated   string   `xml:"updated"`
	Links     []struct {
		Href string `xml:"href,attr"`
		Rel  string `xml:"rel,attr"`
	} `xml:"link"`
}

func ParseFeed(body []byte, base string) ([]task.Hit, error) {
	var doc struct {
		XMLName xml.Name
		Items   []rssItem   `xml:"channel>item"`
		Entries []atomEntry `xml:"entry"`
	}
	if e := xml.NewDecoder(bytes.NewReader(body)).Decode(&doc); e != nil {
		return nil, e
	}
	if doc.XMLName.Local != "rss" && doc.XMLName.Local != "feed" {
		return nil, errors.New("unsupported feed")
	}
	var hits []task.Hit
	add := func(title, link, text, published string) {
		if strings.TrimSpace(title) == "" || strings.TrimSpace(text) == "" || strings.TrimSpace(link) == "" {
			return
		}
		b, e := url.Parse(base)
		if e != nil {
			return
		}
		u, e := url.Parse(strings.TrimSpace(link))
		if e != nil {
			return
		}
		link = b.ResolveReference(u).String()
		if !publicURL(link) {
			return
		}
		h := task.Hit{Title: strings.TrimSpace(title), URL: link, Snippet: text}
		for _, layout := range []string{time.RFC3339, time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822} {
			if p, e := time.Parse(layout, published); e == nil {
				h.PublishedAt = &p
				break
			}
		}
		hits = append(hits, h)
	}
	for _, i := range doc.Items {
		text := i.Encoded.plain()
		if text == "" {
			text = i.Description.plain()
		}
		add(i.Title, i.Link, text, i.PubDate)
	}
	for _, i := range doc.Entries {
		text := i.Content.plain()
		if text == "" {
			text = i.Summary.plain()
		}
		link := ""
		for _, l := range i.Links {
			if l.Rel == "" || l.Rel == "alternate" {
				link = l.Href
				break
			}
		}
		p := i.Published
		if p == "" {
			p = i.Updated
		}
		add(i.Title, link, text, p)
	}
	return hits, nil
}

type rssValidator struct {
	etag, modified string
	hits           []task.Hit
}

const rssEmittedLimit = 512

type RSSFetcher struct {
	Client       *http.Client
	MaxBytes     int64
	mu           sync.Mutex
	validators   map[string]rssValidator
	emitted      map[string]bool
	emittedOrder []string
	nextSource   int
}

// Fetch returns fresh candidates. Run marks only candidates it actually emits,
// so a quota never consumes the rest of a feed, including after a 304 response.
func (f *RSSFetcher) Fetch(ctx context.Context, raw string) ([]task.Hit, error) {
	if !publicURL(raw) {
		return nil, errors.New("invalid feed URL")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	f.mu.Lock()
	v := f.validators[raw]
	f.mu.Unlock()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if e != nil {
		return nil, e
	}
	if v.etag != "" {
		req.Header.Set("If-None-Match", v.etag)
	}
	if v.modified != "" {
		req.Header.Set("If-Modified-Since", v.modified)
	}
	setBrowserHeaders(req, "application/rss+xml, application/atom+xml, application/xml, text/xml;q=0.9", "")
	client := f.Client
	if client == nil {
		var tr *http.Transport
		client, tr = publicClient()
		defer tr.CloseIdleConnections()
	}
	r, e := client.Do(req)
	if e != nil {
		return nil, e
	}
	defer r.Body.Close()
	if r.StatusCode == http.StatusNotModified {
		return f.fresh(v.hits), nil
	}
	if r.StatusCode != 200 {
		return nil, errors.New("feed HTTP " + r.Status)
	}
	limit := f.MaxBytes
	if limit <= 0 {
		limit = 1 << 20
	}
	body, e := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if e != nil {
		return nil, e
	}
	if int64(len(body)) > limit {
		return nil, errors.New("feed too large")
	}
	hits, e := ParseFeed(body, r.Request.URL.String())
	if e != nil {
		return nil, e
	}
	f.mu.Lock()
	if f.validators == nil {
		f.validators = map[string]rssValidator{}
	}
	f.validators[raw] = rssValidator{r.Header.Get("ETag"), r.Header.Get("Last-Modified"), hits}
	f.mu.Unlock()
	return f.fresh(hits), nil
}

func (f *RSSFetcher) fresh(hits []task.Hit) []task.Hit {
	f.mu.Lock()
	defer f.mu.Unlock()
	var fresh []task.Hit
	for _, h := range hits {
		if !f.emitted[h.URL] {
			fresh = append(fresh, h)
		}
	}
	return fresh
}

func (f *RSSFetcher) claim(raw string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.emitted[raw] {
		return false
	}
	if f.emitted == nil {
		f.emitted = map[string]bool{}
	}
	if len(f.emittedOrder) >= rssEmittedLimit {
		delete(f.emitted, f.emittedOrder[0])
		f.emittedOrder = f.emittedOrder[1:]
	}
	f.emitted[raw] = true
	f.emittedOrder = append(f.emittedOrder, raw)
	return true
}

func (f *RSSFetcher) sourceStart(count int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	start := f.nextSource % count
	f.nextSource = (start + 1) % count
	return start
}
