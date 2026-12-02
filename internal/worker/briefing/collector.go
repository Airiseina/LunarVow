package briefing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"lunarvow/internal/task"
)

type Collector struct {
	Lookup task.Lookup
	Client *http.Client
}

func CanonicalURL(raw string) string {
	if ValidateURL(raw) != nil {
		return ""
	}
	u, _ := url.Parse(raw)
	u.Fragment = ""
	u.Host = strings.ToLower(u.Host)
	q := u.Query()
	for k := range q {
		l := strings.ToLower(k)
		if strings.HasPrefix(l, "utm_") || slices.Contains([]string{"spm", "fbclid", "ref", "gclid"}, l) {
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode()
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String()
}
func normalizedTitle(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, s)
}
func Fingerprint(s string) string { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:]) }
func Keys(c Candidate) []string {
	return []string{Fingerprint("url:" + c.CanonicalURL), Fingerprint("title:" + normalizedTitle(c.Title))}
}
func (c Collector) Collect(ctx context.Context, p QueryPlan) (Collection, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if p.Now.IsZero() {
		p.Now = time.Now()
	}
	type job struct {
		name   string
		source Source
	}
	jobs := []job{}
	if c.Lookup != nil {
		for _, topic := range p.Topics[:min(8, len(p.Topics))] {
			jobs = append(jobs, job{"搜索主题", SearchSource{c.Lookup, topic}})
		}
	}
	for _, s := range p.Sources {
		if s.Enabled {
			jobs = append(jobs, job{s.Name, FeedSource{s, c.Client}})
		}
	}
	results := make([][]Candidate, len(jobs))
	warnings := make([]string, len(jobs))
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			v, e := j.source.Collect(ctx)
			results[i] = v
			if e != nil {
				warnings[i] = fmt.Sprintf("%s：%s", j.name, e)
			}
		})
	}
	wg.Wait()
	out := Collection{Warnings: []string{}}
	var candidates []Candidate
	for i, v := range results {
		candidates = append(candidates, v...)
		if warnings[i] != "" {
			out.Warnings = append(out.Warnings, warnings[i])
		}
	}
	out.Candidates = Rank(candidates, p)
	if p.FetchArticleBody {
		enrichArticles(ctx, out.Candidates)
	}
	if ctx.Err() != nil {
		out.Warnings = append(out.Warnings, "采集时间预算已耗尽，保留已获取候选")
	}
	return out, nil
}
func Rank(input []Candidate, p QueryPlan) []Candidate {
	// Union-find merges bridge matches as well as direct URL/title duplicates.
	items := []Candidate{}
	parent := []int{}
	keys := map[string]int{}
	sources := []map[string]bool{}
	var root func(int) int
	root = func(i int) int {
		if parent[i] != i {
			parent[i] = root(parent[i])
		}
		return parent[i]
	}
	for _, c := range input {
		c.Title = Clip(c.Title, 160)
		c.Snippet = Clip(c.Snippet, 400)
		c.CanonicalURL = CanonicalURL(c.URL)
		if c.CanonicalURL == "" || len(c.URL) > 4096 || normalizedTitle(c.Title) == "" {
			continue
		}
		c.Fingerprints = Keys(c)
		idx := len(items)
		items = append(items, c)
		parent = append(parent, idx)
		sourceKey := c.SourceKey
		if sourceKey == "" {
			sourceKey = c.SourceKind + ":" + c.SourceName
		}
		sources = append(sources, map[string]bool{sourceKey: true})
		for _, k := range c.Fingerprints {
			if previous, ok := keys[k]; ok {
				a, b := root(idx), root(previous)
				if a != b {
					parent[a] = b
				}
			}
			keys[k] = idx
		}
	}
	merged := map[int]Candidate{}
	hit := map[int]map[string]bool{}
	for i, c := range items {
		r := root(i)
		m, exists := merged[r]
		if !exists {
			m = c
			hit[r] = map[string]bool{}
		} else {
			if len([]rune(c.Snippet)) > len([]rune(m.Snippet)) {
				m.Snippet = c.Snippet
			}
			if c.Rank > 0 && (m.Rank == 0 || c.Rank < m.Rank) {
				m.Rank = c.Rank
			}
			if c.PublishedAt.After(m.PublishedAt) {
				m.PublishedAt = c.PublishedAt
			}
			m.Topics = append(m.Topics, c.Topics...)
			m.Fingerprints = append(m.Fingerprints, c.Fingerprints...)
		}
		for s := range sources[i] {
			hit[r][s] = true
		}
		merged[r] = m
	}
	out := []Candidate{}
	for r, c := range merged {
		seen := false
		for _, k := range c.Fingerprints {
			if p.Seen[k] {
				seen = true
			}
		}
		if seen {
			continue
		}
		c.HitSources = len(hit[r])
		slices.Sort(c.Topics)
		c.Topics = slices.Compact(c.Topics)
		out = append(out, c)
	}
	now := p.Now
	if now.IsZero() {
		now = time.Now()
	}
	score := func(c Candidate) float64 {
		s := float64(c.HitSources)*5 + 6/float64(max(1, c.Rank))
		if !c.PublishedAt.IsZero() {
			hours := max(0, now.Sub(c.PublishedAt).Hours())
			s += 3 / (1 + hours/12)
		}
		for _, topic := range p.Topics {
			if slices.Contains(c.Topics, topic) || strings.Contains(strings.ToLower(c.Title+" "+c.Snippet), strings.ToLower(topic)) {
				s += 2
			}
		}
		return s
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := score(out[i]), score(out[j])
		if a == b {
			return out[i].CanonicalURL < out[j].CanonicalURL
		}
		return a > b
	})
	return out[:min(30, len(out))]
}
