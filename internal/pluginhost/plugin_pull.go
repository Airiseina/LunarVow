package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"lunarvow/internal/store"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
)

// PullRequest asks an HTTP plugin for raw public material, without plugin-side LLM work.
type PullRequest struct {
	Topic        string   `json:"topic,omitempty"`
	Keywords     []string `json:"keywords"` // Preserve [] so plugins can bypass configured topic hints.
	Limit        int      `json:"limit,omitempty"`
	FetchArticle bool     `json:"fetch_article,omitempty"`
}
type PullItem struct {
	IdempotencyKey string     `json:"idempotency_key"`
	Kind           string     `json:"kind"`
	Title          string     `json:"title"`
	URL            string     `json:"url"`
	Source         string     `json:"source"`
	Section        string     `json:"section"`
	Text           string     `json:"text"`
	Images         []string   `json:"images"`
	PublishedAt    *time.Time `json:"published_at,omitempty"`
}
type PullResponse struct {
	Items   []PullItem `json:"items"`
	Summary string     `json:"summary"`
}

var ErrPullReadDenied = errors.New("插件未获授 pull_read 能力")

func canPull(p store.ExternalPlugin) bool {
	return p.Mode == "http" && p.Enabled && slices.Contains(p.GrantedCapabilities, "pull_read")
}

// Eligibility intentionally does not depend on pull-mode heartbeat presence.
func (s *ExternalService) ActivePullPlugins(ctx context.Context) ([]store.ExternalPlugin, error) {
	repo, err := s.Open(ctx)
	if err != nil {
		return nil, err
	}
	all, err := repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := []store.ExternalPlugin{}
	for _, p := range all {
		if canPull(p) {
			out = append(out, p)
		}
	}
	return out, nil
}
func (s *ExternalService) pullPluginState(ctx context.Context, id string) (store.ExternalPlugin, error) {
	repo, err := s.Platform(ctx)
	if err != nil {
		return store.ExternalPlugin{}, err
	}
	p, err := repo.Plugin(ctx, id)
	if err != nil {
		return p, err
	}
	if p.Mode != "http" {
		return p, store.InputError("只支持 HTTP 插件拉取")
	}
	if !p.Enabled {
		return p, store.ErrPluginDisabled
	}
	if !slices.Contains(p.GrantedCapabilities, "pull_read") {
		return p, ErrPullReadDenied
	}
	return p, nil
}
func validPullURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Hostname() != "" && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil
}
func pullText(s string, n int) string {
	s = CleanFeedText(s, len(s))
	r := []rune(s)
	return string(r[:min(n, len(r))])
}
func cleanPullResponse(id string, in PullResponse, limit int) PullResponse {
	out := PullResponse{Items: []PullItem{}, Summary: pullText(in.Summary, 300)}
	seen := map[string]bool{}
	for _, it := range in.Items {
		it.URL = strings.TrimSpace(it.URL)
		if !validPullURL(it.URL) || seen[it.URL] {
			continue
		}
		it.Title = strings.TrimSpace(pullText(it.Title, 300))
		if it.Title == "" {
			continue
		}
		it.Text = pullText(it.Text, 2000)
		it.Source = pullText(it.Source, 120)
		it.Section = pullText(it.Section, 80)
		switch it.Kind {
		case "video", "anime", "music", "article", "event", "other":
		default:
			it.Kind = "other"
		}
		it.IdempotencyKey = CleanFeedText(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, it.IdempotencyKey), 128)
		if it.IdempotencyKey == "" {
			it.IdempotencyKey = fmt.Sprintf("pull:%x", sha256.Sum256([]byte(id+"\x00"+it.URL)))
		}
		images := []string{}
		for _, img := range it.Images {
			if validPullURL(img) {
				images = append(images, img)
				if len(images) == 6 {
					break
				}
			}
		}
		it.Images = images
		seen[it.URL] = true
		out.Items = append(out.Items, it)
		if len(out.Items) >= limit {
			break
		}
	}
	return out
}
func (s *ExternalService) PullPlugin(ctx context.Context, id string, req PullRequest) (PullResponse, error) {
	// Plugin reads finish before the outbound HTTP call; no DB transaction spans this IO.
	p, err := s.pullPluginState(ctx, id)
	if err != nil {
		return PullResponse{}, err
	}
	if req.Limit <= 0 {
		req.Limit = 8
	}
	req.Limit = min(req.Limit, 30)
	var out PullResponse
	if err = s.httpPlugin(ctx, p.EndpointURL, p.EndpointToken, http.MethodPost, "pull", req, &out); err != nil {
		return PullResponse{}, err
	}
	cleaned := cleanPullResponse(id, out, req.Limit)
	if repo, repoErr := s.Platform(ctx); repoErr == nil {
		save, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		_ = repo.HeartbeatPlugin(save, id, "已拉取", fmt.Sprintf("最近拉取 %d 条素材", len(cleaned.Items)), nil)
		stop()
	}
	return cleaned, nil
}

// ImportPulledItems reuses the life-feed validator, image preparation and persistent deduplication.
// pull_read authorizes this Bot-owned intake; it does not grant the plugin the /life-feed endpoint.
func (s *ExternalService) ImportPulledItems(ctx context.Context, id string, items []PullItem) (int, error) {
	if _, err := s.pullPluginState(ctx, id); err != nil {
		return 0, err
	}
	added := 0
	for _, it := range cleanPullResponse(id, PullResponse{Items: items}, 20).Items {
		meta, _ := json.Marshal(map[string]string{"source": it.Source, "section": it.Section})
		_, duplicate, err := s.ReportLifeFeed(ctx, id, store.LifeFeed{IdempotencyKey: it.IdempotencyKey, Kind: it.Kind, Title: it.Title, URL: it.URL, Text: it.Text, Images: it.Images, Meta: meta, OccurredAt: it.PublishedAt, TriggerEvent: true})
		if err != nil {
			return added, err
		}
		if !duplicate {
			added++
		}
	}
	return added, nil
}
