// Package briefing collects public information independently of its consumers.
// A future persona-learning consumer can reuse Collector without sending QQ messages.
package briefing

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
)

type Config struct {
	Mode             string   `json:"mode"`
	Enabled          bool     `json:"enabled"`
	PushTimeBJ       string   `json:"push_time_bj"`
	Topics           []string `json:"topics"`
	MaxItems         int      `json:"max_items"`
	FetchArticleBody bool     `json:"fetch_article_body"`
	LastScheduledDay string   `json:"last_scheduled_day"`
}

func (c Config) Validate() error {
	if c.Mode != "" && c.Mode != "off" && c.Mode != "cloud_only" && c.Mode != "cloud_fallback" {
		return errors.New("简报模式无效")
	}
	t, err := time.Parse("15:04", c.PushTimeBJ)
	if err != nil || t.Format("15:04") != c.PushTimeBJ {
		return errors.New("推送时间须为 HH:MM")
	}
	if c.MaxItems < 3 || c.MaxItems > 30 {
		return errors.New("精选上限须为 3–30")
	}
	if len(c.Topics) > 24 {
		return errors.New("最多配置 24 个主题")
	}
	for _, s := range c.Topics {
		if strings.TrimSpace(s) == "" || len([]rune(s)) > 120 || strings.ContainsFunc(s, unicode.IsControl) {
			return errors.New("主题须为 1–120 字")
		}
	}
	return nil
}

func (c Config) EffectiveMode() string {
	if c.Mode != "" {
		return c.Mode
	}
	if c.Enabled {
		return "cloud_fallback"
	}
	return "off"
}

func (c Config) CloudDue(now time.Time) bool {
	bj := now.In(time.FixedZone("Asia/Shanghai", 8*3600))
	return c.EffectiveMode() != "off" && c.LastScheduledDay < bj.Format("2006-01-02") && bj.Format("15:04") >= c.PushTimeBJ
}

type SourceConfig struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	URL       string `json:"url"`
	TopicHint string `json:"topic_hint"`
	Enabled   bool   `json:"enabled"`
}

func ValidateURL(raw string) error {
	u, e := url.Parse(raw)
	if e != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return errors.New("地址须为无内嵌凭据的 HTTP/HTTPS URL")
	}
	return nil
}
func (s SourceConfig) Validate() error {
	if s.Kind != "rss" && s.Kind != "hot_json" {
		return errors.New("信源类型须为 rss 或 hot_json")
	}
	if strings.TrimSpace(s.Name) == "" || len([]rune(s.Name)) > 120 || len(s.URL) > 4096 || len([]rune(s.TopicHint)) > 120 {
		return errors.New("请填写有效的信源名称、地址和主题提示")
	}
	return ValidateURL(s.URL)
}

type Recipient struct {
	ID       int64  `json:"id"`
	Kind     string `json:"kind"`
	TargetID string `json:"target_id"`
	Enabled  bool   `json:"enabled"`
}
type Candidate struct {
	Title        string    `json:"title"`
	URL          string    `json:"url"`
	CanonicalURL string    `json:"canonical_url"`
	Snippet      string    `json:"snippet"`
	SourceName   string    `json:"source_name"`
	SourceKind   string    `json:"source_kind"`
	Rank         int       `json:"rank"`
	PublishedAt  time.Time `json:"published_at"`
	Topics       []string  `json:"topics"`
	HitSources   int       `json:"hit_sources"`
	Fingerprints []string  `json:"-"`
	SourceKey    string    `json:"-"`
}
type Source interface {
	Collect(context.Context) ([]Candidate, error)
}
type QueryPlan struct {
	Topics           []string
	Sources          []SourceConfig
	Seen             map[string]bool
	FetchArticleBody bool
	Now              time.Time
}
type Collection struct {
	Candidates []Candidate
	Warnings   []string
}
type Item struct {
	Topic   string `json:"topic"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
	Source  string `json:"source"`
	URL     string `json:"url"`
}
type Edition struct {
	Items        []Item     `json:"items"`
	Warnings     []string   `json:"warnings"`
	Fingerprints []string   `json:"fingerprints"`
	SeenItems    []SeenItem `json:"seen_items"`
}
type SeenItem struct {
	Hash         string `json:"hash"`
	CanonicalURL string `json:"canonical_url"`
	Title        string `json:"title"`
}
type Consumer interface {
	Consume(context.Context, Collection, int) (Edition, error)
}
type SummaryFunc func(context.Context, []Candidate, int) ([]Item, error)
type BriefingConsumer struct{ Summarize SummaryFunc }

func (b BriefingConsumer) Consume(ctx context.Context, c Collection, limit int) (Edition, error) {
	out := Edition{Warnings: append([]string{}, c.Warnings...), Items: []Item{}, Fingerprints: []string{}}
	if len(c.Candidates) == 0 {
		return out, nil
	}
	var err error
	if b.Summarize != nil {
		out.Items, err = b.Summarize(ctx, c.Candidates, limit)
	} else {
		err = errors.New("summary 未配置")
	}
	if err != nil {
		out.Items = []Item{}
		out.Warnings = append(out.Warnings, fmt.Sprintf("总结失败，降级为标题与摘录：%s", err))
		for _, v := range c.Candidates[:min(limit, len(c.Candidates))] {
			topic := "热点"
			if len(v.Topics) > 0 {
				topic = v.Topics[0]
			}
			out.Items = append(out.Items, Item{topic, v.Title, Clip(v.Snippet, 200), v.SourceName, v.URL})
		}
	}
	for _, item := range out.Items {
		for _, v := range c.Candidates {
			if item.URL == v.URL {
				out.Fingerprints = append(out.Fingerprints, v.Fingerprints...)
				for _, key := range v.Fingerprints {
					out.SeenItems = append(out.SeenItems, SeenItem{key, v.CanonicalURL, v.Title})
				}
			}
		}
	}
	return out, nil
}
func Clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		return string(r[:n])
	}
	return string(r)
}
