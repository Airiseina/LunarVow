// Package task defines the bounded read-only capability used by conversational routing.
package task

import (
	"context"
	"encoding/json"
	"io"
	"lunarvow/internal/jsonobject"
	"net/url"
	"strings"
	"time"
	"unicode"
)

type Lookup interface {
	Search(context.Context, string) ([]Hit, error)
}
type Hit struct {
	Title, URL, Snippet, Engine string
	Images                      []string
	PublishedAt                 *time.Time
}
type SurfContext struct {
	Interests  []string `json:"admin_interests"`
	Mode       string   `json:"interest_mode"`
	Exclude    []string `json:"exclude_topics"`
	RecentTags []string `json:"recent_searched_tags"`
}

// SearchEvidence is the bounded, public part of a lookup that may enter a chat turn.
type SearchEvidence struct {
	Excerpts string   `json:"excerpts"`
	Links    []string `json:"links,omitempty"`
	Engines  []string `json:"engines,omitempty"`
	Hits     int      `json:"hits,omitempty"`
}

type Decision struct {
	Feed  string
	Kind  string
	Query string
}

// Only candidate requests need the optional model decision. Plain conversation
// goes straight to its thread even when a search provider is configured.
func MayNeedLookup(text string) bool {
	text = strings.ToLower(text)
	for _, cue := range []string{"搜索", "查一下", "查一查", "帮我查", "查资料", "搜一下", "查查", "搜搜", "联网", "最新消息", "最近发布", "实时", "新闻", "天气预报", "票价", "哪里能查", "官网", "search", "look up", "current price", "weather forecast"} {
		if strings.Contains(text, cue) {
			return true
		}
	}
	for _, subject := range []string{"天气", "展览", "航班", "赛程", "演出", "价格", "电影上映", "预警", "汇率"} {
		if strings.Contains(text, subject) {
			for _, cue := range []string{"昨天", "今天", "明天", "本周", "周末", "今年", "最近", "最新", "现在", "有哪些", "多少", "预报", "什么时候", "如何", "怎样"} {
				if strings.Contains(text, cue) {
					return true
				}
			}
		}
	}
	question := false
	for _, cue := range []string{"?", "？", "吗", "么", "谁", "什么", "哪", "几", "多少", "如何", "怎样", "怎么", "是否"} {
		question = question || strings.Contains(text, cue)
	}
	if !question {
		return false
	}
	for _, subjective := range []string{"你喜欢", "你今年喜欢", "你觉得", "你开心", "让你开心", "要不要一起", "什么时候再聊", "你最近怎么样", "你最近好吗", "你最近在忙什么"} {
		if strings.Contains(text, subjective) {
			return false
		}
	}
	for _, cue := range []string{"最近", "近期", "今天", "这周", "本周", "今年", "现在", "当前", "新版", "版本", "更新", "发布", "上映", "获奖", "奖项", "比赛", "赛事", "新闻", "消息", "进展"} {
		if strings.Contains(text, cue) {
			return true
		}
	}
	return false
}

func ValidateDecision(raw string, allowFeed, external bool) (Decision, bool) {
	object, err := jsonobject.Extract(raw)
	if err != nil {
		return Decision{}, false
	}
	d := json.NewDecoder(strings.NewReader(object))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return Decision{}, false
	}
	var out Decision
	seen := map[string]bool{}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return Decision{}, false
		}
		name, ok := key.(string)
		if !ok || seen[name] {
			return Decision{}, false
		}
		seen[name] = true
		if name != "kind" && name != "query" && name != "feed" {
			var extra json.RawMessage
			if d.Decode(&extra) != nil {
				return Decision{}, false
			}
			continue
		}
		var value string
		if err = d.Decode(&value); err != nil {
			return Decision{}, false
		}
		switch name {
		case "kind":
			out.Kind = value
		case "feed":
			out.Feed = value
		case "query":
			out.Query = value
		}
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return Decision{}, false
	}
	if out.Kind == "video_feed" && allowFeed && (out.Feed == "popular" || out.Feed == "recommend") {
		return Decision{Kind: out.Kind, Feed: out.Feed}, true
	}
	if out.Kind == "video_forward" && external {
		return Decision{Kind: out.Kind}, true
	}
	if out.Kind == "chat" && out.Query == "" {
		return out, true
	}
	if strings.ContainsFunc(out.Query, unicode.IsControl) {
		return Decision{}, false
	}
	out.Query = strings.TrimSpace(out.Query)
	return out, out.Kind == "lookup" && out.Query != "" && len([]rune(out.Query)) <= 100 &&
		!strings.ContainsFunc(out.Query, unicode.IsControl)
}

// ValidHits applies the same source boundary as the excerpts handed to chat.
func ValidHits(hits []Hit) []Hit {
	var valid []Hit
	for _, h := range hits {
		u, err := url.Parse(h.URL)
		if err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil && len(u.String()) <= 320 {
			valid = append(valid, h)
		}
	}
	return valid
}
func Text(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	r := []rune(s)
	if len(r) > 500 {
		return string(r[:500])
	}
	return s
}

// Evidence returns excerpts and their source URLs from the same validated hits.
func Evidence(hits []Hit) (string, []string) {
	var parts, links []string
	for _, h := range ValidHits(hits) {
		if len(parts) == 3 {
			break
		}
		u, err := url.Parse(h.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || len(u.String()) > 320 {
			continue
		}
		title := Text(h.Title)
		if title == "" {
			title = u.Hostname()
		}
		snippet := Text(h.Snippet)
		r := []rune(title)
		if len(r) > 60 {
			title = string(r[:60])
		}
		r = []rune(snippet)
		if len(r) > 280 {
			snippet = string(r[:280])
		}
		item := title + "\n" + u.String()
		if snippet != "" {
			item += "\n" + snippet
		}
		parts = append(parts, item)
		links = append(links, u.String())
	}
	return strings.Join(parts, "\n\n"), links
}

func MayNeedVideoFeed(text string) bool {
	text = strings.ToLower(strings.Join(strings.Fields(text), ""))
	if !strings.Contains(text, "b站") && !strings.Contains(text, "哔哩哔哩") && !strings.Contains(text, "bilibili") {
		return false
	}
	for _, cue := range []string{"热门", "推荐", "首页", "有什么好看", "有什么视频", "看点什么", "有啥好看", "热榜", "排行榜", "刷到什么"} {
		if strings.Contains(text, cue) {
			return true
		}
	}
	return false
}
