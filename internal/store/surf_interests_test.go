package store

import (
	"slices"
	"testing"
)

func TestSurfInterestRotationPrioritizesSubstringMatchesAndShuffles(t *testing.T) {
	for range 10 {
		got := rotateSurfInterests([]string{"Jazz", "动画", "摄影", "料理", "游戏"}, []string{"jazz piano", "当季动画资讯"})
		if len(got) != 3 || slices.Contains(got, "Jazz") || slices.Contains(got, "动画") {
			t.Fatal(got)
		}
	}
	got := rotateSurfInterests([]string{"Jazz Piano", "摄影"}, []string{"JAZZ"})
	if len(got) != 2 || got[0] != "摄影" {
		t.Fatal(got)
	}
	seen := map[string]bool{}
	for range 100 {
		for _, tag := range rotateSurfInterests([]string{"A", "B", "C", "D", "E", "F"}, nil) {
			seen[tag] = true
		}
	}
	if len(seen) != 6 {
		t.Fatal("some interests never rotated in", seen)
	}
}
