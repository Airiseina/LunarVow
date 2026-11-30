package store

import (
	"context"
	"time"

	"lunarvow/internal/memory"
)

type RecallStage struct {
	Name       string        `json:"name"`
	DurationMS float64       `json:"duration_ms"`
	Candidates []memory.Fact `json:"candidates"`
}
type RecallDiagnostic struct {
	Eligible   bool          `json:"eligible"`
	Reason     string        `json:"reason"`
	L3         []string      `json:"l3"`
	Stages     []RecallStage `json:"stages"`
	Facts      []memory.Fact `json:"facts"`
	Navigation []string      `json:"navigation"`
	DurationMS float64       `json:"duration_ms"`
	pending    map[int64][]float32
}

func nonNilIDs(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}

// DiagnoseRecall shares authorization and ranking with chat, but never creates
// events, dependencies, hit counters, summaries or persistent embeddings.
func (s *QQStore) DiagnoseRecall(ctx context.Context, a AccessScope, query string) (RecallDiagnostic, error) {
	if s.Memory.Resolve != nil {
		services, err := s.Memory.Resolve(ctx)
		if err != nil {
			return RecallDiagnostic{}, err
		}
		copy := *s
		copy.Memory = services
		return copy.DiagnoseRecall(ctx, a, query)
	}

	start := time.Now()
	d := RecallDiagnostic{Stages: []RecallStage{}, Reason: "好感度未达 60 分或会话不可用"}
	a.Source = s.SourceID
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_relations r JOIN threads t ON t.id=$2 WHERE r.source_id=$1
		AND r.actor_id=$3 AND r.score>=60 AND t.kind=$4 AND (t.kind='group' OR t.owner_id=$3)
		AND t.logical_key LIKE 'qq:'||$5||':%'
		AND NOT EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=t.id AND g.score<0))`, a.Source, a.Thread, a.Actor, a.Kind, s.Account).Scan(&d.Eligible)
	if err != nil || !d.Eligible {
		return d, err
	}
	d.Reason = "准入通过"
	if err = s.Pool.QueryRow(ctx, `SELECT coalesce(group_id,'') FROM threads WHERE id=$1`, a.Thread).Scan(&a.Group); err != nil {
		return d, err
	}
	if err = s.readMemoryLines(ctx, &d.L3, personaNavigation, scopeArgs(a, ""), "画像与话题目录："); err != nil {
		return d, err
	}
	if memory.Greeting(query) {
		d.Reason = "寒暄只读取 L3，跳过向量与重排"
		return d, nil
	}
	epoch, err := currentMemory(ctx, s.Pool, a, false)
	if err != nil {
		return d, err
	}
	d.Facts, d.Navigation, err = s.recallMode(ctx, a, query, epoch, &d)
	d.DurationMS = float64(time.Since(start).Microseconds()) / 1000
	return d, err
}
