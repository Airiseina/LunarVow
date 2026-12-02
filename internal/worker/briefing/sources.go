package briefing

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"lunarvow/internal/task"
)

type SearchSource struct {
	Lookup task.Lookup
	Topic  string
}

func (s SearchSource) Collect(ctx context.Context) ([]Candidate, error) {
	hits, err := s.Lookup.Search(ctx, s.Topic)
	var out []Candidate
	for i, h := range task.ValidHits(hits) {
		if i >= 5 {
			break
		}
		out = append(out, Candidate{Title: h.Title, URL: h.URL, Snippet: h.Snippet, SourceName: "搜索/" + h.Engine, SourceKind: "search", Rank: i + 1, Topics: []string{s.Topic}})
	}
	return out, err
}

type FeedSource struct {
	Config SourceConfig
	Client *http.Client
}

func (s FeedSource) Collect(ctx context.Context) ([]Candidate, error) {
	if err := s.Config.Validate(); err != nil {
		return nil, err
	}
	ctx, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.Config.URL, nil)
	if err != nil {
		return nil, errors.New("信源请求无效")
	}
	req.Header.Set("User-Agent", "LunarVow/briefing")
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	// Operator-configured URLs may intentionally point at internal services.
	copyClient := *client
	copyClient.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return ValidateURL(r.URL.String())
	}
	res, err := copyClient.Do(req)
	if err != nil {
		return nil, errors.New("信源抓取失败或超时")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, errors.New("信源返回 HTTP " + strconv.Itoa(res.StatusCode))
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, (512<<10)+1))
	if err != nil || len(raw) > 512<<10 {
		return nil, errors.New("信源响应读取失败或超过 512 KiB")
	}
	var out []Candidate
	if s.Config.Kind == "rss" {
		out, err = ParseFeed(raw)
	} else {
		out, err = ParseHotJSON(raw)
	}
	valid := out[:0]
	for i := range out {
		out[i].SourceName = s.Config.Name
		out[i].SourceKind = s.Config.Kind
		out[i].SourceKey = s.Config.Kind + ":" + strconv.FormatInt(s.Config.ID, 10) + ":" + s.Config.URL
		if s.Config.TopicHint != "" {
			out[i].Topics = []string{s.Config.TopicHint}
		}
		if u, e := url.Parse(out[i].URL); e == nil {
			out[i].URL = res.Request.URL.ResolveReference(u).String()
		}
		if len(out[i].URL) <= 4096 && ValidateURL(out[i].URL) == nil {
			valid = append(valid, out[i])
		}
	}
	return valid, err
}

// Both escaped HTML/CDATA and Atom's XHTML text constructs are valid feed text.
type feedText struct {
	Inner string `xml:",innerxml"`
}

func (f feedText) plain() string {
	raw := strings.ReplaceAll(strings.ReplaceAll(f.Inner, "<![CDATA[", ""), "]]>", "")
	return PlainText(html.UnescapeString(raw))
}
func ParseFeed(raw []byte) ([]Candidate, error) {
	type entry struct {
		Title       feedText `xml:"title"`
		Link        string   `xml:"link"`
		Description feedText `xml:"description"`
		Summary     string   `xml:"summary"`
		Content     string   `xml:"content"`
		PubDate     string   `xml:"pubDate"`
		Published   string   `xml:"published"`
		Updated     string   `xml:"updated"`
	}
	var doc struct {
		XMLName xml.Name
		Channel struct {
			Items []entry `xml:"item"`
		} `xml:"channel"`
		Entries []struct {
			Title feedText `xml:"title"`
			Links []struct {
				Href string `xml:"href,attr"`
				Rel  string `xml:"rel,attr"`
			} `xml:"link"`
			Summary   feedText `xml:"summary"`
			Content   feedText `xml:"content"`
			Published string   `xml:"published"`
			Updated   string   `xml:"updated"`
		} `xml:"entry"`
	}
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return nil, errors.New("RSS/Atom XML 无效")
	}
	if doc.XMLName.Local != "rss" && doc.XMLName.Local != "feed" {
		return nil, errors.New("需要 RSS 2.0 或 Atom 1.0")
	}
	out := []Candidate{}
	for i, v := range doc.Channel.Items {
		if i >= 100 {
			break
		}
		out = append(out, Candidate{Title: v.Title.plain(), URL: strings.TrimSpace(v.Link), Snippet: Clip(v.Description.plain(), 400), Rank: i + 1, PublishedAt: parseTime(v.PubDate)})
	}
	for i, v := range doc.Entries {
		if i >= 100 {
			break
		}
		link := ""
		for _, l := range v.Links {
			if l.Rel == "alternate" || l.Rel == "" {
				link = l.Href
				break
			}
		}
		body := v.Summary
		if body.Inner == "" {
			body = v.Content
		}
		date := v.Published
		if date == "" {
			date = v.Updated
		}
		out = append(out, Candidate{Title: v.Title.plain(), URL: link, Snippet: Clip(body.plain(), 400), Rank: i + 1, PublishedAt: parseTime(date)})
	}
	return out, nil
}
func parseTime(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339, time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822, "2006-01-02 15:04:05"} {
		if t, e := time.Parse(layout, s); e == nil {
			return t
		}
	}
	return time.Time{}
}
func ParseHotJSON(raw []byte) ([]Candidate, error) {
	var value any
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	if d.Decode(&value) != nil {
		return nil, errors.New("热榜 JSON 无效")
	}
	out := []Candidate{}
	heats := map[string]float64{}
	hasRank := false
	var walk func(any, int)
	walk = func(v any, depth int) {
		if depth > 8 || len(out) >= 100 {
			return
		}
		switch x := v.(type) {
		case []any:
			for _, v := range x {
				walk(v, depth+1)
			}
		case map[string]any:
			str := func(keys ...string) string {
				for _, k := range keys {
					if s, ok := x[k].(string); ok && s != "" {
						return s
					}
				}
				return ""
			}
			if title, link := str("title"), str("url", "mobileUrl", "link"); title != "" && link != "" {
				rank := len(out) + 1
				if n, ok := x["rank"].(json.Number); ok {
					if r, e := n.Int64(); e == nil && r > 0 && r < 100000 {
						rank = int(r)
						hasRank = true
					}
				}
				if hot, ok := x["hot"]; ok {
					value := fmtHot(hot)
					heats[link] = value
				}
				out = append(out, Candidate{Title: PlainText(title), URL: link, Snippet: Clip(PlainText(str("desc", "summary", "description")), 400), Rank: rank, PublishedAt: parseTime(str("publishedAt", "pubDate", "published"))})
				return
			}
			for _, key := range []string{"data", "items", "results"} {
				if child, ok := x[key]; ok {
					walk(child, depth+1)
				}
			}
		}
	}
	walk(value, 0)
	if len(heats) > 0 && !hasRank {
		sort.SliceStable(out, func(i, j int) bool { return heats[out[i].URL] > heats[out[j].URL] })
		for i := range out {
			out[i].Rank = i + 1
		}
	}
	if len(out) == 0 {
		return nil, errors.New("热榜未包含 title 与 url/mobileUrl/link 条目")
	}
	return out, nil
}

func fmtHot(value any) float64 {
	s := ""
	switch v := value.(type) {
	case json.Number:
		s = v.String()
	case string:
		s = v
	}
	factor := 1.0
	if strings.HasSuffix(s, "万") {
		factor = 10000
		s = strings.TrimSuffix(s, "万")
	}
	if strings.HasSuffix(s, "亿") {
		factor = 100000000
		s = strings.TrimSuffix(s, "亿")
	}
	n, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return n * factor
}
