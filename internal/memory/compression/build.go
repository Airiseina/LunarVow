// Package compression builds source-attributed offline products without keeping a DB transaction open.
package compression

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"lunarvow/internal/jsonobject"
	"lunarvow/internal/memory"
	"lunarvow/internal/memory/retriever"
)

type Item struct {
	TrajectoryState, Kind, Format string
	ID, Revision, Hits            int64
	Key, Body, Topic              string
	Created                       time.Time
	Vector                        []float32
}
type Node struct {
	ID, Parent, Level int
	Body              string
	Vector            []float32
	Evidence          []int64
	Topics            []string
}
type Edge struct {
	Head, Relation, Tail string
	Evidence             []int64
}
type Analyze func(context.Context, string, string) (string, error)
type Embed func(context.Context, []string) ([][]float32, error)

func Salience(body string, hits int64, age time.Duration, unique float64) float64 {
	if memory.Greeting(body) || utf8.RuneCountInString(strings.TrimSpace(body)) < 2 {
		return 0
	}
	frequency := math.Min(1, math.Log1p(float64(hits))/math.Log(9))
	emotion := 0.0
	for _, term := range []string{"喜欢", "开心", "难过", "担心", "重要", "约好", "第一次", "激动", "！", "!"} {
		if strings.Contains(body, term) {
			emotion = math.Min(1, emotion+.4)
		}
	}
	recency := math.Exp(-max(0, age.Hours()) / (90 * 24))
	return .24*frequency + .18*emotion + .30*recency + .28*unique
}
func Select(items []Item, now time.Time) (retained []Item, discarded []int64) {
	terms := make([]map[string]bool, len(items))
	frequency := map[string]int{}
	for i, item := range items {
		terms[i] = memory.TopicTerms(item.Body)
		if len(terms[i]) == 0 {
			terms[i] = map[string]bool{memory.Normalize(item.Body): true}
		}
		for word := range terms[i] {
			frequency[word]++
		}
	}
	for i, item := range items {
		var rarity float64
		for word := range terms[i] {
			rarity += 1 / float64(frequency[word])
		}
		if item.TrajectoryState != "candidate" || Salience(item.Body, item.Hits, now.Sub(item.Created), rarity/float64(len(terms[i]))) >= .39 {
			retained = append(retained, item)
		} else {
			discarded = append(discarded, item.ID)
		}
	}
	return retained, discarded
}
func centroid(nodes []Node) []float32 {
	out := make([]float32, len(nodes[0].Vector))
	for _, n := range nodes {
		for i, x := range n.Vector {
			out[i] += x / float32(len(nodes))
		}
	}
	return out
}

// Greedy bounded cosine clusters. Higher levels always merge at least pairs,
// even when all groups are distant, so the tree converges to one root.
func groups(nodes []Node, tree bool) [][]Node {
	left := append([]Node(nil), nodes...)
	var result [][]Node
	for len(left) > 0 {
		minSize := 2
		maxSize := 5
		if !tree {
			// At most twelve remote summaries per scope and night batch.
			slots := max(1, 12-len(result))
			minSize = (len(left) + slots - 1) / slots
			maxSize = max(maxSize, minSize)
		}
		g := []Node{left[0]}
		left = left[1:]
		for len(g) < maxSize && len(left) > 0 {
			center := centroid(g)
			best := 0
			score := retriever.Cosine(center, left[0].Vector)
			for i := 1; i < len(left); i++ {
				v := retriever.Cosine(center, left[i].Vector)
				if v > score {
					best, score = i, v
				}
			}
			if score < .72 && len(g) >= minSize {
				break
			}
			g = append(g, left[best])
			left = append(left[:best], left[best+1:]...)
		}
		result = append(result, g)
	}
	return result
}
func summarize(ctx context.Context, g []Node, action string, analyze Analyze) (Node, error) {
	var lines []string
	var n Node
	topics := map[string]bool{}
	for _, v := range g {
		lines = append(lines, memory.Bound(v.Body, 1200))
		n.Evidence = append(n.Evidence, v.Evidence...)
		for _, t := range v.Topics {
			if t != "" {
				topics[t] = true
			}
		}
	}
	for t := range topics {
		n.Topics = append(n.Topics, t)
	}
	sort.Strings(n.Topics)
	body, err := analyze(ctx, action, strings.Join(lines, "\n"))
	if err != nil {
		return n, err
	}
	n.Body = memory.Bound(strings.TrimSpace(body), 720)
	if n.Body == "" {
		return n, errors.New("empty memory summary")
	}
	return n, nil
}
func runBounded(ctx context.Context, n, limit int, fn func(context.Context, int) error) error {
	if n == 0 {
		return nil
	}
	if limit < 1 {
		limit = 1
	}
	if limit > n {
		limit = n
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	sem := make(chan struct{}, limit)
	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)
	for i := range n {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-work.Done():
				return
			}
			if err := fn(work, idx); err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
					cancel()
				}
				errMu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	return firstErr
}

func Leaves(ctx context.Context, items []Item, analyze Analyze) ([]Node, error) {
	var nodes []Node
	for _, i := range items {
		nodes = append(nodes, Node{Body: i.Key + "：" + i.Body, Vector: i.Vector, Evidence: []int64{i.ID}, Topics: []string{i.Topic}})
	}
	clustered := groups(nodes, false)
	leaves := make([]Node, len(clustered))
	err := runBounded(ctx, len(clustered), 3, func(c context.Context, i int) error {
		n, err := summarize(c, clustered[i], "summary", analyze)
		if err != nil {
			return err
		}
		n.ID = i + 1
		leaves[i] = n
		return nil
	})
	if err != nil {
		return nil, err
	}
	return leaves, nil
}
func Navigation(ctx context.Context, nodes []Node, analyze Analyze) (Node, error) {
	var active []Node
	for _, n := range nodes {
		n.Body = ActivePreferences(n.Body)
		if n.Body != "" {
			active = append(active, n)
		}
	}
	if len(active) == 0 {
		return Node{}, nil
	}
	nav, err := summarize(ctx, active, "navigation", analyze)
	nav.Body = ActivePreferences(nav.Body)
	return nav, err
}

// ActivePreferences removes discontinued interests from discovery only.
// Keep unrelated clauses, and leave the original historical facts intact.
func ActivePreferences(text string) string {
	var kept []string
	for _, line := range strings.Split(text, "\n") {
		var clauses []string
		for _, part := range strings.FieldsFunc(line, func(r rune) bool { return strings.ContainsRune("。；;！？", r) }) {
			if stoppedPreference(part) {
				continue
			}
			clauses = append(clauses, part)
		}
		if len(clauses) > 0 {
			kept = append(kept, strings.Join(clauses, "。"))
		}
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}
func stoppedPreference(part string) bool {
	for _, phrase := range []string{"不再玩", "退坑", "不玩了", "弃坑", "已停止", "不喜欢", "讨厌", "现在不玩", "以前玩过", "不再关注", "不再追", "已放弃", "仅作排除线索"} {
		if strings.Contains(part, phrase) {
			return true
		}
	}
	return false
}
func encode(ctx context.Context, nodes []Node, embed Embed) error {
	var dim int
	for start := 0; start < len(nodes); start += 16 {
		end := min(start+16, len(nodes))
		var texts []string
		for _, n := range nodes[start:end] {
			texts = append(texts, n.Body)
		}
		v, err := embed(ctx, texts)
		if err != nil {
			return err
		}
		if len(v) != len(texts) {
			return retriever.ErrProvider
		}
		for i, x := range v {
			if dim == 0 {
				dim = len(x)
			}
			if len(x) != dim || !retriever.ValidVector(x) {
				return retriever.ErrProvider
			}
			nodes[start+i].Vector = x
		}
	}
	return nil
}
func Tree(ctx context.Context, leaves []Node, analyze Analyze, embed Embed) ([]Node, error) {
	all := append([]Node(nil), leaves...)
	if err := encode(ctx, all, embed); err != nil {
		return nil, err
	}
	start := 0
	for len(all)-start > 1 {
		children := all[start:]
		start = len(all)
		clustered := groups(children, true)
		built := make([]Node, len(clustered))
		err := runBounded(ctx, len(clustered), 3, func(c context.Context, i int) error {
			n, err := summarize(c, clustered[i], "raptor", analyze)
			if err != nil {
				return err
			}
			n.Level = clustered[i][0].Level + 1
			built[i] = n
			return nil
		})
		if err != nil {
			return nil, err
		}
		for i, g := range clustered {
			n := built[i]
			n.ID = len(all) + 1
			for _, c := range g {
				all[c.ID-1].Parent = n.ID
			}
			all = append(all, n)
		}
		if err := encode(ctx, all[start:], embed); err != nil {
			return nil, err
		}
	}
	return all, nil
}
func Graph(ctx context.Context, leaves []Node, analyze Analyze) ([]Edge, error) {
	perLeaf := make([][]Edge, len(leaves))
	err := runBounded(ctx, len(leaves), 3, func(c context.Context, i int) error {
		n := leaves[i]
		raw, err := analyze(c, "graph", n.Body)
		if err != nil {
			return err
		}
		triples, err := graphTriples(raw)
		if err != nil {
			return errors.New("invalid memory relation list")
		}
		var edges []Edge
		for _, raw := range triples[:min(16, len(triples))] {
			var t struct{ Head, Relation, Tail string }
			if json.Unmarshal(raw, &t) != nil {
				continue
			}
			h, r, v := strings.TrimSpace(t.Head), strings.TrimSpace(t.Relation), strings.TrimSpace(t.Tail)
			if h == "" || r == "" || v == "" || h == v || len(h) > 96 || len(v) > 96 || len(r) > 64 {
				continue
			}
			edges = append(edges, Edge{h, r, v, n.Evidence})
		}
		perLeaf[i] = edges
		return nil
	})
	if err != nil {
		return nil, err
	}
	var out []Edge
	for _, edges := range perLeaf {
		out = append(out, edges...)
	}
	return out, nil
}

func graphTriples(raw string) ([]json.RawMessage, error) {
	raw = jsonobject.Clean(raw)
	start := strings.IndexAny(raw, "[{")
	if start < 0 {
		return nil, errors.New("missing memory relation JSON")
	}
	// Decode one complete JSON value, tolerating surrounding prose and fences
	// without treating brackets inside quoted fields as the end of an array.
	var payload json.RawMessage
	if err := json.NewDecoder(strings.NewReader(raw[start:])).Decode(&payload); err != nil {
		return nil, err
	}
	if payload[0] == '{' {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(payload, &object); err != nil {
			return nil, err
		}
		payload = nil
		for _, key := range []string{"triples", "edges", "relations"} {
			if value, ok := object[key]; ok {
				payload = value
				break
			}
		}
	}
	var triples []json.RawMessage
	if len(payload) == 0 || strings.TrimSpace(string(payload)) == "null" {
		return nil, errors.New("missing memory relation array")
	}
	if err := json.Unmarshal(payload, &triples); err != nil {
		return nil, err
	}
	return triples, nil
}
