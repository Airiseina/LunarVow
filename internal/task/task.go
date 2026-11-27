// Package task defines the bounded read-only capability used by conversational routing.
package task

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"strings"
	"unicode"
)

type Lookup interface {
	Search(context.Context, string) ([]Hit, error)
}
type Hit struct{ Title, URL, Snippet string }

// SearchEvidence is the bounded, public part of a lookup that may enter a chat turn.
type SearchEvidence struct {
	Excerpts string   `json:"excerpts"`
	Links    []string `json:"links,omitempty"`
}

type Decision struct {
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
	return false
}

func ValidateDecision(raw string) (Decision, bool) {
	d := json.NewDecoder(strings.NewReader(raw))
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
		var value string
		if err = d.Decode(&value); err != nil {
			return Decision{}, false
		}
		switch name {
		case "kind":
			out.Kind = value
		case "query":
			out.Query = value
		default:
			return Decision{}, false
		}
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return Decision{}, false
	}
	if out.Kind == "chat" && out.Query == "" {
		return out, true
	}
	out.Query = strings.TrimSpace(out.Query)
	// Queries are search terms, not URLs, endpoints or arbitrary payloads.
	return out, out.Kind == "lookup" && out.Query != "" && len([]rune(out.Query)) <= 100 &&
		strings.IndexFunc(out.Query, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != ' ' && r != '-' && r != '.' && r != '+' && r != '#' && r != '_'
		}) < 0 && !strings.Contains(out.Query, "@") && strings.IndexFunc(out.Query, unicode.IsLetter) >= 0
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
	for _, h := range hits {
		if len(parts) == 3 {
			break
		}
		u, err := url.Parse(h.URL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || len(u.String()) > 320 {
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
		if len(r) > 115 {
			snippet = string(r[:115])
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
