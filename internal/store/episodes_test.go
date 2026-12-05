package store

import (
	"lunarvow/internal/memory"
	"strings"
	"testing"
	"time"
)

func TestEpisodesPreferSameGroupAndOnlyOneCrossGroup(t *testing.T) {
	all := []Episode{{ID: 1, Similarity: .8, Score: .6}, {ID: 2, Similarity: .45, Score: .8, CrossGroup: true, Participant: true}, {ID: 3, Similarity: .9, Score: .99, CrossGroup: true}, {ID: 4, Similarity: .5, Score: .5}}
	got := selectEpisodes(all)
	if len(got) != 3 || got[0].ID != 1 || got[1].ID != 4 || got[2].ID != 2 {
		t.Fatal(got)
	}
	if got[2].Label != "[之前和你在别的群聊过]" {
		t.Fatal(got[2])
	}
	for _, v := range got {
		if strings.Contains(v.Label, "群号") {
			t.Fatal("source identity included")
		}
	}
}
func TestUnrelatedCrossGroupEpisodeRequiresHigherSimilarity(t *testing.T) {
	got := selectEpisodes([]Episode{{ID: 1, Similarity: .57, CrossGroup: true}, {ID: 2, Similarity: .39, CrossGroup: true, Participant: true}})
	if len(got) != 0 {
		t.Fatal(got)
	}
	got = selectEpisodes([]Episode{{ID: 3, Similarity: .58, CrossGroup: true}})
	if len(got) != 1 || !strings.Contains(got[0].Label, "当前发言人未参与") {
		t.Fatal(got)
	}
}
func TestRecallQueryIncludesRecentTurnsAndStaysBounded(t *testing.T) {
	text := contextualMemoryQuery(nil, strings.Repeat("中", 700))
	if len([]rune(text)) != 600 {
		t.Fatal(len([]rune(text)))
	}
}
func TestDiversityPenalizesRecentlyInjectedFacts(t *testing.T) {
	now := time.Now()
	facts := []memory.Fact{{ID: 1, Key: "电脑", Body: "显卡", ValidFrom: now}, {ID: 2, Key: "游戏", Body: "剧情", ValidFrom: now}}
	got := diversifyFacts(facts, map[int64]bool{1: true}, now)
	if got[0].ID != 2 || got[0].Score <= 0 {
		t.Fatal(got)
	}
}

func TestDiversityUsesSemanticRedundancy(t *testing.T) {
	now := time.Now()
	got := diversifyFacts([]memory.Fact{{ID: 1, Body: "科幻电影", Embedding: []float32{1, 0}, ValidFrom: now}, {ID: 2, Body: "太空冒险故事", Embedding: []float32{1, 0}, ValidFrom: now}, {ID: 3, Body: "周末打羽毛球", Embedding: []float32{0, 1}, ValidFrom: now}}, nil, now)
	if len(got) != 3 || got[0].ID != 1 || got[1].ID != 3 {
		t.Fatal(got)
	}
}
