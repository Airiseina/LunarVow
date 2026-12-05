package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

var ErrLifeFeedDisabled = errors.New("见闻收集已在管理后台停用")

type LifeRepository interface {
	AddLifeFeed(context.Context, string, store.LifeFeed) (int64, bool, error)
	LifeConfig(context.Context) (store.LifeFeedConfig, error)
	SaveLifeConfig(context.Context, store.LifeFeedConfig) error
	LifeFeeds(context.Context) ([]store.LifeFeed, error)
	LifeFeed(context.Context, int64) (store.LifeFeed, error)
	LifeFeedAction(context.Context, int64, string) error
}

func CleanFeedText(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
	if len(s) > limit {
		s = s[:limit]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}
func (s *ExternalService) ReportLifeFeed(ctx context.Context, id string, f store.LifeFeed) (int64, bool, error) {
	switch f.Kind {
	case "video", "anime", "music", "article", "event", "other":
	default:
		return 0, false, store.InputError("见闻 kind 无效")
	}
	if len(f.Images) > 6 {
		return 0, false, store.InputError("见闻最多 6 张图")
	}
	if f.URL != "" {
		u, e := url.Parse(f.URL)
		if e != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
			return 0, false, store.InputError("来源须为无内嵌凭据的 HTTP(S) URL")
		}
	}
	f.Text = CleanFeedText(f.Text, 16384)
	f.Title = CleanFeedText(f.Title, 1000)
	if len(f.IdempotencyKey) > 128 || strings.ContainsFunc(f.IdempotencyKey, unicode.IsControl) {
		return 0, false, store.InputError("幂等键最多 128 字节且不能含控制字符")
	}
	nodes := []qq.ForwardNode{{Text: "见闻", Images: f.Images}}
	if err := (qq.ForwardRequest{Kind: "dm", TargetID: "1", Nodes: nodes}).Validate(); err != nil {
		return 0, false, store.InputError(err.Error())
	}
	if f.Meta == nil {
		f.Meta = []byte(`{}`)
	}
	var meta any
	if json.Unmarshal(f.Meta, &meta) != nil {
		return 0, false, store.InputError("见闻 meta 无效")
	}
	f.Meta, _ = json.Marshal(cleanFeedMeta(meta))
	if f.Images == nil {
		f.Images = []string{}
	}
	repo, err := s.Platform(ctx)
	if err != nil {
		return 0, false, err
	}
	life := repo.(LifeRepository)
	p, err := repo.Plugin(ctx, id)
	if err != nil {
		return 0, false, err
	}
	cfg, err := life.LifeConfig(ctx)
	if err != nil {
		return 0, false, err
	}
	if !cfg.Enabled {
		return 0, false, ErrLifeFeedDisabled
	}
	if !p.Enabled {
		return 0, false, store.ErrPluginDisabled
	}
	if s.Prepare != nil && len(f.Images) > 0 {
		nodes, err = s.Prepare(ctx, nodes)
		if err != nil {
			return 0, false, err
		}
		f.Images = nodes[0].Images
	}
	return life.AddLifeFeed(ctx, id, f)
}

func cleanFeedMeta(value any) any {
	switch v := value.(type) {
	case string:
		return CleanFeedText(v, len(v))
	case []any:
		for i, x := range v {
			v[i] = cleanFeedMeta(x)
		}
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, x := range v {
			out[CleanFeedText(k, len(k))] = cleanFeedMeta(x)
		}
		return out
	}
	return value
}
