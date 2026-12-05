package store

import (
	"context"
	"time"
)

type MemoryIndexSettings struct {
	Raptor          *bool `json:"raptor_enabled"`
	Graph           *bool `json:"graph_enabled"`
	RaptorEffective bool  `json:"raptor_effective"`
	GraphEffective  bool  `json:"graph_effective"`
}

func (c Console) MemoryIndexSettings(ctx context.Context) (MemoryIndexSettings, error) {
	v := MemoryIndexSettings{RaptorEffective: c.Memory.Raptor, GraphEffective: c.Memory.Graph}
	err := c.Pool.QueryRow(ctx, `SELECT raptor_enabled,graph_enabled,coalesce(raptor_enabled,$1),coalesce(graph_enabled,$2) FROM memory_runtime_config WHERE singleton`, v.RaptorEffective, v.GraphEffective).Scan(&v.Raptor, &v.Graph, &v.RaptorEffective, &v.GraphEffective)
	return v, err
}
func (c Console) SaveMemoryIndexSettings(ctx context.Context, v MemoryIndexSettings) error {
	_, err := c.Pool.Exec(ctx, `UPDATE memory_runtime_config SET raptor_enabled=$1,graph_enabled=$2 WHERE singleton`, v.Raptor, v.Graph)
	return err
}

func (s *QQStore) RunDayMemory(ctx context.Context, now time.Time) (bool, error) {
	return s.RunMemoryBatch(ctx, now, true, true)
}
