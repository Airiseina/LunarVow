package pluginhost

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"lunarvow/internal/jsonobject"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"lunarvow/internal/trace"
)

type PullForwardOptions = store.PluginForwardOptions

func resolvePullForwardOptions(p store.ExternalPlugin, opts PullForwardOptions) PullForwardOptions {
	if opts.MaxItems <= 0 {
		opts.MaxItems = 10
		// ConfigValues comes from JSON in production; marshaling also handles
		// typed values supplied by existing in-process integrations.
		if raw, err := json.Marshal(p.ConfigValues["max_items"]); err == nil {
			var value *int
			if json.Unmarshal(raw, &value) == nil && value != nil {
				opts.MaxItems = *value
			}
		}
	}
	opts.MaxItems = min(20, max(3, opts.MaxItems))
	if opts.Topics == nil {
		if raw, err := json.Marshal(p.ConfigValues["topics"]); err == nil {
			_ = json.Unmarshal(raw, &opts.Topics)
		}
	}
	if opts.DedupHours == 0 {
		opts.DedupHours = 24
	}
	return opts
}

// PullAndForward is a bot-owned operation: it needs pull_read, not the plugin's
// push_forward grant or scoped token. Push reuses the existing run ledger.
func (s *ExternalService) PullAndForward(ctx context.Context, id, triggerKind string, options ...PullForwardOptions) (run store.ExternalRun, err error) {
	ctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()
	if triggerKind != "manual" && triggerKind != "scheduled" {
		return store.ExternalRun{}, store.InputError("trigger_kind 须为 scheduled/manual")
	}
	p, err := s.pullPluginState(ctx, id)
	if err != nil {
		return store.ExternalRun{}, err
	}
	registerConfigSecrets(p.ConfigSchema, p.ConfigValues)
	if p.EndpointToken != "" {
		trace.RegisterSecret(p.EndpointToken)
	}
	defer func() {
		if err == nil || run.ID != 0 {
			return
		}
		var saveErr error
		run, saveErr = s.recordPullForwardFailure(ctx, id, triggerKind, err)
		if saveErr != nil {
			err = store.InputError(pluginDiagnostic(err.Error()) + "；失败历史保存失败")
			return
		}
	}()
	var opts PullForwardOptions
	if len(options) > 0 {
		opts = options[0]
	}
	opts = resolvePullForwardOptions(p, opts)
	response, err := s.PullPlugin(ctx, id, PullRequest{Keywords: opts.Topics, Limit: min(30, max(opts.MaxItems*3, 20)), FetchArticle: true})
	if err != nil {
		return store.ExternalRun{}, err
	}
	if len(response.Items) == 0 {
		return store.ExternalRun{}, store.InputError("插件未返回可推送的公开素材")
	}
	if opts.DedupHours > 0 {
		repo, err := s.Open(ctx)
		if err != nil {
			return store.ExternalRun{}, err
		}
		runs, err := repo.Runs(ctx, id)
		if err != nil {
			return store.ExternalRun{}, err
		}
		seen := recentlyForwardedURLs(runs, time.Now().Add(-time.Duration(opts.DedupHours)*time.Hour))
		fresh := make([]PullItem, 0, len(response.Items))
		for _, item := range response.Items {
			if !seen[item.URL] {
				fresh = append(fresh, item)
			}
		}
		response.Items = fresh
		if len(fresh) == 0 {
			return store.ExternalRun{}, store.InputError("近期已推内容去重后暂无新热点，可稍后再试或在面板将去重窗口改为「不去重」")
		}
	}
	var nodes []qq.ForwardNode
	var summary json.RawMessage
	var fallback string
	if s.SummarizeBriefingWithOptions != nil {
		nodes, summary, fallback, err = s.SummarizeBriefingWithOptions(ctx, response.Items, opts)
	} else if s.SummarizeBriefing != nil {
		nodes, summary, fallback, err = s.SummarizeBriefing(ctx, response.Items)
	} else {
		return store.ExternalRun{}, store.InputError("主程序素材总结模型不可用，请检查面板模型配置")
	}
	if err != nil {
		return store.ExternalRun{}, store.InputError("主程序素材总结失败：" + pluginDiagnostic(err.Error()))
	}
	if len(nodes) == 0 || !json.Valid(summary) {
		return store.ExternalRun{}, store.InputError("主程序素材总结未返回有效 JSON 图文节点")
	}
	// Recheck the grant after model IO, so a panel change takes effect before send.
	if _, err := s.pullPluginState(ctx, id); err != nil {
		return store.ExternalRun{}, err
	}
	var selected struct {
		Cards []json.RawMessage `json:"cards"`
	}
	_ = json.Unmarshal(summary, &selected)
	count := len(selected.Cards)
	if count == 0 {
		count = len(nodes)
	} // Original injected callbacks may use another summary shape.
	title := time.Now().In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("01月02日 资讯简报")
	run, _, err = s.push(ctx, id, PluginPush{IdempotencyKey: "pull-forward:" + rand.Text(), TriggerKind: triggerKind, Title: title, ItemCount: count, Nodes: nodes, FallbackText: fallback, Summary: summary})
	return run, err
}

func recentlyForwardedURLs(runs []store.ExternalRun, cutoff time.Time) map[string]bool {
	seen := map[string]bool{}
	for _, run := range runs {
		pushedAt := run.CreatedAt
		if run.FinishedAt != nil {
			pushedAt = *run.FinishedAt
		}
		if run.State != "completed" || pushedAt.Before(cutoff) {
			continue
		}
		var summary struct {
			Cards []struct {
				URLs []string `json:"urls"`
			} `json:"cards"`
			Items []struct {
				Links []string `json:"links"`
			} `json:"items"`
		}
		if json.Unmarshal(run.Summary, &summary) != nil {
			continue
		}
		for _, card := range summary.Cards {
			for _, u := range card.URLs {
				seen[u] = true
			}
		}
		for _, item := range summary.Items {
			for _, u := range item.Links {
				seen[u] = true
			}
		}
	}
	return seen
}

type briefingCard struct {
	Section     string   `json:"section"`
	Title       string   `json:"title"`
	Lead        string   `json:"lead"`
	Facts       []string `json:"facts"`
	Sources     []int    `json:"sources"`
	SourceNames []string `json:"source_names"`
	URLs        []string `json:"urls"`
}

// BriefingSummarizer preserves the original callback signature for integrations.
func BriefingSummarizer(generate func(context.Context, string) (string, error)) func(context.Context, []PullItem) ([]qq.ForwardNode, json.RawMessage, string, error) {
	summarize := BriefingSummarizerWithOptions(generate)
	return func(ctx context.Context, items []PullItem) ([]qq.ForwardNode, json.RawMessage, string, error) {
		return summarize(ctx, items, PullForwardOptions{MaxItems: 10})
	}
}

// The model selects numbered sources; only code attaches real names/links/images.
func BriefingSummarizerWithOptions(generate func(context.Context, string) (string, error)) func(context.Context, []PullItem, PullForwardOptions) ([]qq.ForwardNode, json.RawMessage, string, error) {
	return func(ctx context.Context, items []PullItem, opts PullForwardOptions) ([]qq.ForwardNode, json.RawMessage, string, error) {
		targetCount := opts.MaxItems
		if targetCount <= 0 {
			targetCount = 10
		}
		targetCount = min(20, max(3, targetCount))
		type source struct {
			ID      int    `json:"id"`
			Title   string `json:"title"`
			Source  string `json:"source"`
			Section string `json:"section"`
			Text    string `json:"text"`
		}
		sources := make([]source, len(items))
		for i, item := range items {
			sources[i] = source{i + 1, item.Title, item.Source, item.Section, pullText(item.Text, 500)}
		}
		input, _ := json.Marshal(struct {
			TargetCount int      `json:"target_count"`
			FocusTopics []string `json:"focus_topics"`
			Items       []source `json:"items"`
		}{targetCount, append([]string{}, opts.Topics...), sources})
		raw, err := generate(ctx, string(input))
		if err != nil {
			return nil, nil, "", err
		}
		var result struct {
			Cards []briefingCard `json:"cards"`
		}
		extracted, err := jsonobject.Extract(raw)
		if err != nil || json.Unmarshal([]byte(extracted), &result) != nil || len(result.Cards) == 0 {
			return nil, nil, "", errors.New("模型需返回含 cards 的合法 JSON")
		}
		sections := []string{}
		groups := map[string][]briefingCard{}
		count := 0
		for _, card := range result.Cards {
			if count >= targetCount {
				break
			}
			card.Title, card.Lead, card.Section = strings.TrimSpace(card.Title), strings.TrimSpace(card.Lead), strings.TrimSpace(card.Section)
			if card.Title == "" || card.Lead == "" || len(card.Facts) == 0 || len(card.Sources) == 0 {
				continue
			}
			if card.Section == "" {
				card.Section = "要闻"
			} // Older responses did not include section.
			refs := []int{}
			card.URLs, card.SourceNames = []string{}, []string{}
			seenRefs, names := map[int]bool{}, map[string]bool{}
			valid := true
			for _, ref := range card.Sources {
				if ref < 1 || ref > len(items) {
					valid = false
					break
				}
				if seenRefs[ref] {
					continue
				}
				seenRefs[ref] = true
				item := items[ref-1]
				refs = append(refs, ref)
				card.URLs = append(card.URLs, item.URL)
				name := strings.TrimSpace(item.Source)
				if name != "" && !names[name] {
					card.SourceNames = append(card.SourceNames, name)
					names[name] = true
				}
			}
			if !valid {
				continue
			}
			card.Sources = refs
			if _, exists := groups[card.Section]; !exists {
				sections = append(sections, card.Section)
			}
			groups[card.Section] = append(groups[card.Section], card)
			count++
		}
		if count == 0 {
			return nil, nil, "", errors.New("模型未返回含标题、导语、事实详情和有效来源的资讯")
		}
		cards := make([]briefingCard, 0, count)
		nodes := []qq.ForwardNode{{Name: "LunarVow 素材推送", Text: fmt.Sprintf("📰 概览\nLunarVow 热点简报 · %s\n精选 %d 条 · %d 个板块", time.Now().In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02"), count, len(sections))}}
		for _, section := range sections {
			lines := []string{"【" + section + "】"}
			for _, card := range groups[section] {
				cards = append(cards, card)
				lines = append(lines, fmt.Sprintf("#%d %s", len(cards), card.Title))
			}
			nodes = append(nodes, qq.ForwardNode{Name: "LunarVow 素材推送", Text: strings.Join(lines, "\n")})
		}
		images := map[string]bool{}
		for i, card := range cards {
			names := strings.Join(card.SourceNames, "、")
			if names == "" {
				names = "原文"
			}
			node := qq.ForwardNode{Name: "LunarVow 素材推送", Text: fmt.Sprintf("#%d 【%s】%s\n\n%s\n\n%s\n\n来源：%s\n\n%s", i+1, card.Section, card.Title, card.Lead, strings.Join(card.Facts, "\n\n"), names, strings.Join(card.URLs, "\n"))}
			for _, ref := range card.Sources {
				for _, img := range items[ref-1].Images {
					if len(node.Images) < 2 && len(images) < 15 && !images[img] && validPullURL(img) {
						node.Images = append(node.Images, img)
						images[img] = true
					}
				}
			}
			nodes = append(nodes, node)
		}
		texts := make([]string, len(nodes))
		for i, node := range nodes {
			texts[i] = node.Text
		}
		summary, _ := json.Marshal(struct {
			Cards []briefingCard `json:"cards"`
		}{cards})
		return nodes, summary, strings.Join(texts, "\n\n"), nil
	}
}

func (s *ExternalService) recordPullForwardFailure(ctx context.Context, id, kind string, cause error) (store.ExternalRun, error) {
	save, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer stop()
	repo, e := s.Open(save)
	if e != nil {
		return store.ExternalRun{}, e
	}
	failed := store.ExternalRun{TriggerKind: kind, IdempotencyKey: "pull-forward:" + rand.Text(), Title: time.Now().In(time.FixedZone("Asia/Shanghai", 8*3600)).Format("01月02日 资讯简报"), Summary: json.RawMessage(`{}`), Report: []store.PluginDelivery{}, State: "failed", Error: pluginDiagnostic(cause.Error())}
	if recorder, ok := repo.(interface {
		RecordFailedPluginRun(context.Context, string, store.ExternalRun) (store.ExternalRun, error)
	}); ok {
		return recorder.RecordFailedPluginRun(save, id, failed)
	}
	run, _, e := repo.Begin(save, id, failed)
	if e != nil {
		return run, e
	}
	run.State = "failed"
	run.Error = pluginDiagnostic(cause.Error())
	run.Report = []store.PluginDelivery{}
	return run, repo.Finish(save, id, run)
}
