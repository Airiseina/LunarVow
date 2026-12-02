package briefing

import (
	"encoding/json"
	"errors"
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
	if json.Unmarshal([]byte(obj), &parsed) != nil || parsed.Items == nil || len(parsed.Items) > limit {
		return nil, errors.New("简报 JSON 条目结构或数量无效")
	}
	allowed := map[string]Candidate{}
	for _, c := range candidates {
		allowed[c.URL] = c
	}
	seen := map[string]bool{}
	for i := range parsed.Items {
		v := &parsed.Items[i]
		c, ok := allowed[v.URL]
		if !ok || seen[v.URL] || strings.TrimSpace(v.Title) == "" || strings.TrimSpace(v.Summary) == "" || strings.TrimSpace(v.Topic) == "" {
			return nil, errors.New("简报条目无效或 URL 不来自候选")
		}
		seen[v.URL] = true
		v.Title = Clip(v.Title, 120)
		v.Summary = Clip(v.Summary, 240)
		v.Topic = Clip(v.Topic, 80)
		v.Source = c.SourceName
	}
	return parsed.Items, nil
}
