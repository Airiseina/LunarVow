package pluginhost

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"lunarvow/internal/telemetry"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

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

func reserveForwardSendBudget(ctx context.Context, reserve time.Duration) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok {
		if time.Until(deadline) > reserve+30*time.Second {
			return context.WithDeadline(ctx, deadline.Add(-reserve))
		}
	}
	return ctx, func() {}
}

// PullAndForward is a bot-owned operation: it needs pull_read, not the plugin's
// push_forward grant or scoped token. Push reuses the existing run ledger.
func (s *ExternalService) PullAndForward(ctx context.Context, id, triggerKind string, options ...PullForwardOptions) (run store.ExternalRun, err error) {
	ctx, span := telemetry.Root(ctx, "scheduler.plugin_forward", "plugin", attribute.String("plugin_id", id), attribute.String("trigger_kind", triggerKind))
	defer func() { telemetry.End(span, err, "plugin_forward_failed") }()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	prepCtx, prepCancel := reserveForwardSendBudget(ctx, 2*time.Minute)
	defer prepCancel()
	if triggerKind != "manual" && triggerKind != "scheduled" {
		return store.ExternalRun{}, store.InputError("trigger_kind 须为 scheduled/manual")
	}
	p, err := s.pullPluginState(prepCtx, id)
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
	response, err := s.PullPlugin(prepCtx, id, PullRequest{Keywords: opts.Topics, Limit: min(30, max(opts.MaxItems*3, 20)), FetchArticle: true})
	if err != nil {
		return store.ExternalRun{}, err
	}
	if len(response.Items) == 0 {
		return store.ExternalRun{}, store.InputError("插件未返回可推送的公开素材")
	}
	if opts.DedupHours > 0 {
		repo, err := s.Open(prepCtx)
		if err != nil {
			return store.ExternalRun{}, err
		}
		runs, err := repo.Runs(prepCtx, id)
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
		nodes, summary, fallback, err = s.SummarizeBriefingWithOptions(prepCtx, response.Items, opts)
	} else if s.SummarizeBriefing != nil {
		nodes, summary, fallback, err = s.SummarizeBriefing(prepCtx, response.Items)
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
// Large candidate pools are split into balanced batches, summarized concurrently,
// then consolidated globally (with a pure-Go topic-priority + similarity fallback)
// so focus_topics ranking and cross-platform deduplication hold across batches.
func BriefingSummarizerWithOptions(generate func(context.Context, string) (string, error)) func(context.Context, []PullItem, PullForwardOptions) ([]qq.ForwardNode, json.RawMessage, string, error) {
	const (
		batchSize      = 10
		maxConcurrency = 3
	)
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
		type batchSpec struct {
			target int
			items  []source
		}
		var batches []batchSpec
		if len(sources) <= batchSize {
			batches = []batchSpec{{target: targetCount, items: sources}}
		} else {
			// Group items with matching sections together before slicing so related
			// items are more likely to be merged in the same batch while keeping IDs.
			ordered := make([]source, len(sources))
			copy(ordered, sources)
			sort.SliceStable(ordered, func(i, j int) bool {
				return strings.TrimSpace(ordered[i].Section) < strings.TrimSpace(ordered[j].Section)
			})
			n := (len(ordered) + batchSize - 1) / batchSize
			start := 0
			for i := range n {
				remaining := len(ordered) - start
				chunksLeft := n - i
				size := (remaining + chunksLeft - 1) / chunksLeft
				chunk := ordered[start : start+size]
				start += size
				// Give each batch a slight buffer (+1) so global consolidation can pick the best.
				batchTarget := (targetCount*len(chunk) + len(ordered) - 1) / len(ordered)
				if n > 1 {
					batchTarget++
				}
				batchTarget = min(min(targetCount, len(chunk)), max(2, batchTarget))
				batches = append(batches, batchSpec{target: batchTarget, items: chunk})
			}
		}
		type batchOutcome struct {
			cards     []briefingCard
			callErr   error
			formatErr bool
		}
		callModel := func(target int, batchItems []source) ([]briefingCard, error, bool) {
			input, _ := json.Marshal(struct {
				TargetCount int      `json:"target_count"`
				FocusTopics []string `json:"focus_topics"`
				Items       []source `json:"items"`
			}{target, append([]string{}, opts.Topics...), batchItems})
			raw, err := generate(ctx, string(input))
			if err != nil {
				return nil, err, false
			}
			var result struct {
				Cards []briefingCard `json:"cards"`
			}
			extracted, err := jsonobject.Extract(raw)
			if err != nil || json.Unmarshal([]byte(extracted), &result) != nil || len(result.Cards) == 0 {
				return nil, nil, true
			}
			return result.Cards, nil, false
		}
		outcomes := make([]batchOutcome, len(batches))
		if len(batches) == 1 {
			c, err, fmtErr := callModel(batches[0].target, batches[0].items)
			outcomes[0] = batchOutcome{cards: c, callErr: err, formatErr: fmtErr}
		} else {
			sem := make(chan struct{}, maxConcurrency)
			var wg sync.WaitGroup
			for i, spec := range batches {
				wg.Add(1)
				go func(idx int, b batchSpec) {
					defer wg.Done()
					select {
					case sem <- struct{}{}:
						defer func() { <-sem }()
					case <-ctx.Done():
						outcomes[idx] = batchOutcome{callErr: ctx.Err()}
						return
					}
					c, err, fmtErr := callModel(b.target, b.items)
					outcomes[idx] = batchOutcome{cards: c, callErr: err, formatErr: fmtErr}
				}(i, spec)
			}
			wg.Wait()
		}
		type mappedCard struct {
			batch int
			pos   int
			card  briefingCard
		}
		var mapped []mappedCard
		var firstCallErr error
		anyFormatErr := false
		rawCount := 0
		for bIdx, o := range outcomes {
			if o.callErr != nil && firstCallErr == nil {
				firstCallErr = o.callErr
			}
			if o.formatErr {
				anyFormatErr = true
			}
			rawCount += len(o.cards)
			for pos, rawCard := range o.cards {
				if validCard, ok := resolveBriefingCard(rawCard, items); ok {
					mapped = append(mapped, mappedCard{batch: bIdx, pos: pos, card: validCard})
				}
			}
		}
		if rawCount == 0 {
			if firstCallErr != nil {
				return nil, nil, "", firstCallErr
			}
			if anyFormatErr {
				return nil, nil, "", errors.New("模型需返回含 cards 的合法 JSON")
			}
			return nil, nil, "", errors.New("模型需返回含 cards 的合法 JSON")
		}
		if len(mapped) == 0 {
			return nil, nil, "", errors.New("模型未返回含标题、导语、事实详情和有效来源的资讯")
		}
		var chosen []briefingCard
		if len(batches) == 1 {
			for _, m := range mapped {
				if len(chosen) >= targetCount {
					break
				}
				chosen = append(chosen, m.card)
			}
		} else {
			// Global reduce pass: let the model rank by focus_topics and merge
			// cross-batch duplicate events when budget allows.
			canReduce := len(mapped) > 1
			if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= 35*time.Second {
				canReduce = false
			}
			if canReduce {
				reduceItems := make([]source, len(mapped))
				for i, m := range mapped {
					text := m.card.Lead
					if len(m.card.Facts) > 0 {
						text += "\n" + strings.Join(m.card.Facts, "\n")
					}
					reduceItems[i] = source{
						ID:      i + 1,
						Title:   m.card.Title,
						Source:  strings.Join(m.card.SourceNames, "、"),
						Section: m.card.Section,
						Text:    pullText(text, 600),
					}
				}
				if reduced, err, fmtErr := callModel(targetCount, reduceItems); err == nil && !fmtErr {
					for _, rc := range reduced {
						if len(chosen) >= targetCount {
							break
						}
						expandedRefs := []int{}
						valid := len(rc.Sources) > 0
						for _, ref := range rc.Sources {
							if ref < 1 || ref > len(mapped) {
								valid = false
								break
							}
							expandedRefs = append(expandedRefs, mapped[ref-1].card.Sources...)
						}
						if !valid {
							continue
						}
						rc.Sources = expandedRefs
						if resolved, ok := resolveBriefingCard(rc, items); ok {
							chosen = append(chosen, resolved)
						}
					}
				}
			}
			// Fallback when reduce was skipped, timed out, or returned no valid cards:
			// rank globally by focus_topics, interleave batches round-robin, and
			// deduplicate near-duplicate cross-batch headlines.
			if len(chosen) == 0 {
				ranked := make([]mappedCard, len(mapped))
				copy(ranked, mapped)
				sort.SliceStable(ranked, func(i, j int) bool {
					ri := topicMatchRank(ranked[i].card, opts.Topics)
					rj := topicMatchRank(ranked[j].card, opts.Topics)
					if ri != rj {
						return ri < rj
					}
					if ranked[i].pos != ranked[j].pos {
						return ranked[i].pos < ranked[j].pos
					}
					return ranked[i].batch < ranked[j].batch
				})
				seenTitles := map[string]bool{}
				seenBatchURLs := map[string]int{}
				chosenTitles := []string{}
				for _, m := range ranked {
					if len(chosen) >= targetCount {
						break
					}
					titleKey := strings.ToLower(m.card.Title)
					if seenTitles[titleKey] || isNearDuplicateTitle(m.card.Title, chosenTitles) {
						continue
					}
					hasFreshURL := false
					for _, u := range m.card.URLs {
						if prevBatch, ok := seenBatchURLs[u]; !ok || prevBatch == m.batch {
							hasFreshURL = true
						}
					}
					if !hasFreshURL {
						continue
					}
					seenTitles[titleKey] = true
					chosenTitles = append(chosenTitles, m.card.Title)
					for _, u := range m.card.URLs {
						if _, exists := seenBatchURLs[u]; !exists {
							seenBatchURLs[u] = m.batch
						}
					}
					chosen = append(chosen, m.card)
				}
			}
		}
		sections := []string{}
		groups := map[string][]briefingCard{}
		for _, card := range chosen {
			if _, exists := groups[card.Section]; !exists {
				sections = append(sections, card.Section)
			}
			groups[card.Section] = append(groups[card.Section], card)
		}
		if len(batches) > 1 && len(opts.Topics) > 0 && len(sections) > 1 {
			sort.SliceStable(sections, func(i, j int) bool {
				return textTopicRank(sections[i], opts.Topics) < textTopicRank(sections[j], opts.Topics)
			})
		}
		count := len(chosen)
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

func resolveBriefingCard(card briefingCard, items []PullItem) (briefingCard, bool) {
	card.Title, card.Lead, card.Section = strings.TrimSpace(card.Title), strings.TrimSpace(card.Lead), strings.TrimSpace(card.Section)
	if card.Title == "" || card.Lead == "" || len(card.Facts) == 0 || len(card.Sources) == 0 {
		return briefingCard{}, false
	}
	if card.Section == "" {
		card.Section = "要闻"
	}
	refs := []int{}
	card.URLs, card.SourceNames = []string{}, []string{}
	seenRefs, names := map[int]bool{}, map[string]bool{}
	for _, ref := range card.Sources {
		if ref < 1 || ref > len(items) {
			return briefingCard{}, false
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
	if len(refs) == 0 {
		return briefingCard{}, false
	}
	card.Sources = refs
	return card, true
}

func topicMatchRank(card briefingCard, topics []string) int {
	if len(topics) == 0 {
		return 0
	}
	if r := textTopicRank(card.Section, topics); r < len(topics) {
		return r
	}
	return textTopicRank(card.Title+" "+card.Lead, topics)
}

func textTopicRank(text string, topics []string) int {
	if len(topics) == 0 {
		return 0
	}
	haystack := strings.ToLower(strings.TrimSpace(text))
	for i, topic := range topics {
		t := strings.ToLower(strings.TrimSpace(topic))
		if t == "" {
			continue
		}
		if strings.Contains(haystack, t) || strings.Contains(t, haystack) && haystack != "" {
			return i
		}
		for _, tok := range topicTokens(t) {
			if strings.Contains(haystack, tok) {
				return i
			}
		}
	}
	return len(topics)
}

func topicTokens(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) || r == '与' || r == '和' || r == '及' || r == '、'
	})
	var out []string
	for _, p := range parts {
		if len([]rune(p)) >= 2 {
			out = append(out, p)
		}
	}
	return out
}

func isNearDuplicateTitle(title string, existing []string) bool {
	a := titleBigrams(title)
	if len(a) < 3 {
		return false
	}
	for _, prev := range existing {
		b := titleBigrams(prev)
		if len(b) < 3 {
			continue
		}
		inter := 0
		for gram := range a {
			if b[gram] {
				inter++
			}
		}
		union := len(a) + len(b) - inter
		if union > 0 && float64(inter)/float64(union) >= 0.55 {
			return true
		}
	}
	return false
}

func titleBigrams(s string) map[string]bool {
	var runes []rune
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			runes = append(runes, r)
		}
	}
	grams := map[string]bool{}
	for i := 0; i+1 < len(runes); i++ {
		grams[string(runes[i:i+2])] = true
	}
	return grams
}
