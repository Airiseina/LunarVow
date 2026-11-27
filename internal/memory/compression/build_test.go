package compression

import (
	"context"
	"testing"
)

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
