package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
)

func TestBriefingMapReduceConsolidatesTopicsAndCrossBatchDuplicates(t *testing.T) {
	items := make([]PullItem, 24)
	for i := range items {
		items[i] = PullItem{
			Title:   fmt.Sprintf("热点标题%d", i+1),
			Source:  fmt.Sprintf("平台%d", (i%3)+1),
			Section: fmt.Sprintf("分类%d", i/8),
			URL:     fmt.Sprintf("https://example.test/item/%d", i+1),
			Text:    fmt.Sprintf("热点详情内容%d", i+1),
		}
	}
	var calls atomic.Int32
	summarize := BriefingSummarizerWithOptions(func(_ context.Context, input string) (string, error) {
		n := calls.Add(1)
		var payload struct {
			TargetCount int      `json:"target_count"`
			FocusTopics []string `json:"focus_topics"`
			Items       []struct {
				ID      int    `json:"id"`
				Title   string `json:"title"`
				Section string `json:"section"`
			} `json:"items"`
		}
		if err := json.Unmarshal([]byte(input), &payload); err != nil {
			return "", err
		}
		// 4th call is global reduce pass over the mapped batch cards.
		if n == 4 {
			if payload.TargetCount != 3 || len(payload.Items) != 4 {
				return "", fmt.Errorf("unexpected reduce payload: target=%d items=%d", payload.TargetCount, len(payload.Items))
			}
			// Merge cards 1 & 3 (cross-batch duplicate event) and prioritize anime topic card 4 first.
			return `{"cards":[
				{"section":"动漫资讯","title":"动漫焦点","lead":"聚焦主题优先","facts":["跨批置顶"],"sources":[4]},
				{"section":"科技","title":"合并后的同事件","lead":"多平台合并","facts":["来自不同批次"],"sources":[1,3]}
			]}`, nil
		}
		if len(payload.Items) > 10 || len(payload.Items) == 0 {
			return "", fmt.Errorf("unexpected batch size %d", len(payload.Items))
		}
		// Simulate one map batch failing while other two succeed.
		if n == 2 {
			return "", errors.New("upstream timeout")
		}
		firstID := payload.Items[0].ID
		secondID := payload.Items[1].ID
		section2 := "科技"
		if n == 3 {
			section2 = "动漫资讯"
		}
		return fmt.Sprintf(`{"cards":[
			{"section":"科技","title":"精选%d","lead":"导语%d","facts":["事实%d"],"sources":[%d]},
			{"section":"%s","title":"精选%d","lead":"导语%d","facts":["事实%d"],"sources":[%d]}
		]}`, firstID, firstID, firstID, firstID, section2, secondID, secondID, secondID, secondID), nil
	})
	nodes, summary, _, err := summarize(t.Context(), items, PullForwardOptions{MaxItems: 3, Topics: []string{"动漫资讯"}})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 4 {
		t.Fatalf("expected 3 map + 1 reduce calls, got %d", calls.Load())
	}
	var saved struct {
		Cards []briefingCard `json:"cards"`
	}
	if err := json.Unmarshal(summary, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Cards) != 2 || saved.Cards[0].Section != "动漫资讯" || len(saved.Cards[1].URLs) != 2 || len(nodes) != 5 {
		t.Fatalf("cards=%+v nodes=%d", saved.Cards, len(nodes))
	}
}

func TestBriefingReduceFallbackPrioritizesTopicsAndDeduplicatesSimilarTitles(t *testing.T) {
	items := make([]PullItem, 21)
	for i := range items {
		items[i] = PullItem{
			Title:   fmt.Sprintf("素材%d", i+1),
			Source:  "测试源",
			Section: fmt.Sprintf("分组%d", i/7),
			URL:     fmt.Sprintf("https://example.test/f/%d", i+1),
		}
	}
	var calls atomic.Int32
	summarize := BriefingSummarizerWithOptions(func(_ context.Context, input string) (string, error) {
		n := calls.Add(1)
		var payload struct {
			Items []struct {
				ID int `json:"id"`
			} `json:"items"`
		}
		if err := json.Unmarshal([]byte(input), &payload); err != nil {
			return "", err
		}
		if n == 4 {
			return "", errors.New("reduce unavailable")
		}
		id1, id2 := payload.Items[0].ID, payload.Items[1].ID
		switch n {
		case 1:
			return fmt.Sprintf(`{"cards":[
				{"section":"要闻","title":"新主机2.0版本今日正式发布","lead":"导语","facts":["事实"],"sources":[%d]},
				{"section":"要闻","title":"普通新闻A","lead":"导语","facts":["事实"],"sources":[%d]}
			]}`, id1, id2), nil
		case 2:
			return fmt.Sprintf(`{"cards":[
				{"section":"要闻","title":"新主机2.0版本正式发布","lead":"导语","facts":["事实"],"sources":[%d]},
				{"section":"要闻","title":"普通新闻B","lead":"导语","facts":["事实"],"sources":[%d]}
			]}`, id1, id2), nil
		default:
			return fmt.Sprintf(`{"cards":[
				{"section":"动漫资讯","title":"热门新番剧场版定档","lead":"导语","facts":["事实"],"sources":[%d]}
			]}`, id1), nil
		}
	})
	_, summary, _, err := summarize(t.Context(), items, PullForwardOptions{MaxItems: 3, Topics: []string{"动漫资讯"}})
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		Cards []briefingCard `json:"cards"`
	}
	if err := json.Unmarshal(summary, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Cards) != 3 || saved.Cards[0].Section != "动漫资讯" {
		t.Fatalf("expected anime card prioritized first, got %+v", saved.Cards)
	}
	dupCount := 0
	for _, c := range saved.Cards {
		if c.Title == "新主机2.0版本今日正式发布" || c.Title == "新主机2.0版本正式发布" {
			dupCount++
		}
	}
	if dupCount > 1 {
		t.Fatalf("near-duplicate cross-batch headline was not deduplicated: %+v", saved.Cards)
	}
}
