package compression

import (
	"context"
	"testing"
	"time"
)

func TestSelectRetainsOldConfirmedFactsAndExpiresCandidates(t *testing.T) {
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	items := []Item{
		{ID: 1, Body: "对花生严重过敏", Created: now.AddDate(0, 0, -120), Kind: "semantic", Format: "json_card"},
		{ID: 2, Body: "生日3月5日", Created: now.AddDate(0, -8, 0), TrajectoryState: "consolidated", Kind: "semantic"},
		{ID: 3, Body: "STALE_FRAGMENT", Created: now.AddDate(-3, 0, 0), TrajectoryState: "candidate"},
	}
	kept, dropped := Select(items, now)
	if len(kept) != 2 || kept[0].ID != 1 || kept[1].ID != 2 || len(dropped) != 1 || dropped[0] != 3 {
		t.Fatalf("retained=%v discarded=%v", kept, dropped)
	}
}

func TestGraphKeepsSemanticEdgesAndSkipsBadItems(t *testing.T) {
	analyze := func(context.Context, string, string) (string, error) {
		return `[{"head":"小张","relation":"参与","tail":"星河项目"},{"head":"","relation":"坏边","tail":"X"},{"head":"小张","relation":"无效","tail":"小张"},{"head":3,"relation":"字段有误","tail":"X"}]`, nil
	}
	edges, err := Graph(context.Background(), []Node{{Body: "他现在做的是那个星河的项目", Evidence: []int64{3}}}, analyze)
	if err != nil || len(edges) != 1 || edges[0].Head != "小张" {
		t.Fatal(edges, err)
	}
	empty := func(context.Context, string, string) (string, error) { return "[]", nil }
	if edges, err = Graph(context.Background(), []Node{{Body: "普通话题", Evidence: []int64{3}}}, empty); err != nil || len(edges) != 0 {
		t.Fatal(edges, err)
	}
}
