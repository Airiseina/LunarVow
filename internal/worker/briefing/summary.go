package briefing

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"lunarvow/internal/jsonobject"
)

func ParseSummary(raw string, candidates []Candidate, limit int) ([]Item, error) {
	obj, e := jsonobject.Extract(raw)
	if e != nil {
		return nil, e
	}
	var parsed struct {
		Items []Item `json:"items"`
	}
	if json.Unmarshal([]byte(obj), &parsed) != nil || parsed.Items == nil {
		return nil, errors.New("简报 JSON 条目结构无效")
	}
	allowed := map[string]Candidate{}
	canonical := map[string]Candidate{}
	for _, c := range candidates {
		allowed[c.URL] = c
		if key := summaryURLKey(c.URL); key != "" {
			if _, exists := canonical[key]; !exists {
				canonical[key] = c
			}
		}
	}
	seen := map[string]bool{}
	items := []Item{}
	for _, v := range parsed.Items {
		if len(items) >= limit {
			break
		}
		c, ok := allowed[v.URL]
		if !ok {
			c, ok = canonical[summaryURLKey(v.URL)]
		}
		key := summaryURLKey(c.URL)
		if !ok || seen[key] || strings.TrimSpace(v.Title) == "" || strings.TrimSpace(v.Summary) == "" || strings.TrimSpace(v.Topic) == "" {
			continue
		}
		seen[key] = true
		v.Title = Clip(v.Title, 120)
		v.Summary = Clip(v.Summary, 240)
		v.Topic = Clip(v.Topic, 80)
		v.Source = c.SourceName
		v.URL = c.URL
		items = append(items, v)
	}
	if len(parsed.Items) > 0 && len(items) == 0 {
		return nil, errors.New("简报没有有效条目或 URL 不来自候选")
	}
	return items, nil
}

// Summary output may omit a terminal slash. Keep this tolerance local to model
// output matching, and always send the actual candidate URL afterwards.
func summaryURLKey(raw string) string {
	canonical := CanonicalURL(raw)
	if canonical == "" {
		return ""
	}
	u, _ := url.Parse(canonical)
	if strings.HasSuffix(u.EscapedPath(), "/") {
		u.Path = strings.TrimSuffix(u.Path, "/")
		u.RawPath = strings.TrimSuffix(u.RawPath, "/")
	}
	return u.String()
}
