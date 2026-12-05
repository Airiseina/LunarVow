package compression

import (
	"context"
	"strings"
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

func TestGraphAcceptsModelJSONWrappersAndThinking(t *testing.T) {
	const triples = `[{"head":"小张","relation":"参与","tail":"星河项目"}]`
	for _, raw := range []string{
		triples,
		"<think>推理用的伪数组 [{\"head\":\"错误\"}]</think>" + triples,
		"<analysis>推理过程 [不是结果]</analysis>\n```json\n" + triples + "\n```",
		"```json\n" + triples + "\n```",
		"以下是提取结果：\n" + triples + "\n提取结束。",
		`{"triples":` + triples + `}`,
		`{"edges":` + triples + `}`,
		"<THINK>草稿</THINK><analysis>草稿</analysis>```json\n" + `{"relations":` + triples + `}` + "\n```",
	} {
		t.Run(raw, func(t *testing.T) {
			edges, err := Graph(t.Context(), []Node{{Body: "事实", Evidence: []int64{7}}}, func(context.Context, string, string) (string, error) { return raw, nil })
			if err != nil || len(edges) != 1 || edges[0].Head != "小张" || edges[0].Tail != "星河项目" || edges[0].Evidence[0] != 7 {
				t.Fatal(edges, err)
			}
		})
	}
}

func TestGraphRejectsNullAndInvalidJSON(t *testing.T) {
	for _, raw := range []string{"null", "```json\nnull\n```", `[`, `[invalid]`, `{"triples":null}`, `{"edges":{}}`, `{"relations":"not an array"}`, `{"other":[]}`, `{"triples":[],broken}`, "<think>[]</think>没有 JSON"} {
		_, err := Graph(t.Context(), []Node{{Body: "事实"}}, func(context.Context, string, string) (string, error) { return raw, nil })
		if err == nil || err.Error() != "invalid memory relation list" {
			t.Fatal("invalid relation output accepted", raw, err)
		}
	}
	for _, raw := range []string{`[]`, `{"triples":[]}`, `{"edges":[]}`, `{"relations":[]}`} {
		edges, err := Graph(t.Context(), []Node{{Body: "事实"}}, func(context.Context, string, string) (string, error) { return raw, nil })
		if err != nil || len(edges) != 0 {
			t.Fatal(raw, edges, err)
		}
	}
}

func TestGraphStillFiltersSelfLoopsAndOversizedFields(t *testing.T) {
	raw := `{"edges":[{"head":"甲","relation":"自己","tail":"甲"},{"head":"` + strings.Repeat("h", 97) + `","relation":"r","tail":"乙"},{"head":"甲","relation":"` + strings.Repeat("r", 65) + `","tail":"乙"},{"head":"甲","relation":"r","tail":"` + strings.Repeat("t", 97) + `"},{"head":"甲 [a]","relation":"引用","tail":"含有 ] 与 } 的文本"}]}`
	edges, err := Graph(t.Context(), []Node{{Body: "事实"}}, func(context.Context, string, string) (string, error) { return raw, nil })
	if err != nil || len(edges) != 1 || edges[0].Head != "甲 [a]" {
		t.Fatal(edges, err)
	}
}
