package retriever

import (
	"math"
	"sort"
	"strings"
	"unicode"

	"lunarvow/internal/memory"
)

// The portable keyword fallback uses BM25 over the authorized documents only.
// Chinese adjacent character pairs also retain single-character exact names and numbers.
func tokens(s string) []string {
	var out []string
	var word strings.Builder
	var prev rune
	flush := func() {
		if word.Len() > 0 {
			out = append(out, word.String())
			word.Reset()
		}
	}
	for _, r := range memory.Normalize(s) {
		if unicode.Is(unicode.Han, r) {
			flush()
			out = append(out, string(r))
			if prev != 0 {
				out = append(out, string([]rune{prev, r}))
			}
			prev = r
		} else {
			prev = 0
			if unicode.IsLetter(r) || unicode.IsNumber(r) {
				word.WriteRune(r)
			} else {
				flush()
			}
		}
	}
	flush()
	return out
}

type Scored struct {
	ID    int64
	Score float64
}

func Ordered(rows []Scored, k int) []int64 {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Score == rows[j].Score {
			return rows[i].ID < rows[j].ID
		}
		return rows[i].Score > rows[j].Score
	})
	ids := make([]int64, 0, min(k, len(rows)))
	for _, r := range rows[:min(k, len(rows))] {
		ids = append(ids, r.ID)
	}
	return ids
}
func Keywords(query string, docs []memory.Fact, k int) []int64 {
	return Ordered(KeywordScores(query, docs), k)
}

func KeywordScores(query string, docs []memory.Fact) []Scored {
	need := map[string]bool{}
	for _, t := range tokens(query) {
		need[t] = true
	}
	df := map[string]int{}
	counts := make([]map[string]int, len(docs))
	length := make([]int, len(docs))
	var avg float64
	for i, d := range docs {
		words := tokens(d.Key + " " + d.Body)
		length[i] = len(words)
		avg += float64(len(words))
		counts[i] = map[string]int{}
		for _, t := range words {
			if need[t] {
				if counts[i][t] == 0 {
					df[t]++
				}
				counts[i][t]++
			}
		}
	}
	if avg == 0 {
		return nil
	}
	avg /= float64(len(docs))
	var ranked []Scored
	for i, d := range docs {
		if len(counts[i]) == 0 {
			continue
		}
		score := float64(d.Weight)
		for t, f := range counts[i] {
			idf := math.Log1p((float64(len(docs)-df[t]) + 0.5) / (float64(df[t]) + 0.5))
			tf := float64(f)
			score += idf * tf * 2.2 / (tf + 1.2*(0.25+0.75*float64(length[i])/avg))
		}
		if score > 0 {
			ranked = append(ranked, Scored{d.ID, score})
		}
	}
	return ranked
}
func Fuse(k int, lists ...[]int64) []int64 {
	scores := map[int64]float64{}
	for _, list := range lists {
		seen := map[int64]bool{}
		for i, id := range list {
			if !seen[id] {
				scores[id] += 1 / float64(61+i)
				seen[id] = true
			}
		}
	}
	rows := make([]Scored, 0, len(scores))
	for id, s := range scores {
		rows = append(rows, Scored{id, s})
	}
	return Ordered(rows, k)
}
func Cosine(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return -1
	}
	var dot, aa, bb float64
	for i, x := range a {
		y := float64(b[i])
		v := float64(x)
		dot += v * y
		aa += v * v
		bb += y * y
	}
	if aa == 0 || bb == 0 {
		return -1
	}
	return dot / math.Sqrt(aa*bb)
}
