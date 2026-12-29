//go:build integration

package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"lunarvow/internal/model"
)

type nightEncoder struct {
	err error
}

func (*nightEncoder) Space() string { return "test-space" }
func (e *nightEncoder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	if e.err != nil {
		return nil, e.err
	}
	vectors := make([][]float32, len(texts))
	for i := range vectors {
		vectors[i] = []float32{1, 0}
	}
	return vectors, nil
}

func nightFixture(t *testing.T) (*QQStore, *nightEncoder) {
	t.Helper()
	s := profileAssetDB(t)
	cfg := s.Pool.Config()
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s.Pool = pool
	batch2Exec(t, s, `INSERT INTO user_memories(source_id,subject,visibility,visibility_level,external_allowed,revision,fact_key,body)
		VALUES($1,'bot_self','BOT_PUBLIC','chat_shareable',true,1,'兴趣','旅行')`, s.SourceID)
	e := &nightEncoder{}
	s.Memory = MemoryServices{Encoder: e, Transform: func(_ context.Context, kind, input string, _ func(context.Context) bool) (string, error) {
		if kind == "graph" {
			return "[]", nil
		}
		return input, nil
	}}
	return s, e
}

func TestMemoryNightSingleConnectionAndIndependentRetries(t *testing.T) {
	s, _ := nightFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	now := time.Now()
	s.Memory.Raptor, s.Memory.Graph = true, true
	unavailable := model.Failure{Code: "provider_unavailable"}
	s.Memory.CheckModel = func(_ context.Context, kind string) error {
		if kind == "tree" {
			return unavailable
		}
		return nil
	}
	run := func(wantProgress bool, wantErr error) {
		t.Helper()
		advanced, err := s.RunMemoryOnlyBatch(ctx, now, true)
		if advanced != wantProgress || !errors.Is(err, wantErr) {
			t.Fatalf("progress=%t err=%v, want %t / %v", advanced, err, wantProgress, wantErr)
		}
	}
	run(true, nil) // A single connection must suffice for publication.
	run(true, unavailable)
	if batch2Count(t, s, `SELECT count(*) FROM jobs WHERE kind='memory_tree' AND attempt=1 AND run_after BETWEEN now()+interval '590 seconds' AND now()+interval '10 minutes'`) != 1 {
		t.Fatal("missing initial provider delay")
	}
	run(true, nil)
	run(false, nil)
	if batch2Count(t, s, `SELECT count(*) FROM memory_watermarks WHERE graph=generation AND raptor<>generation AND lease_until IS NULL`) != 1 {
		t.Fatal("tree failure blocked graph")
	}
	// A second scope is due during the first scope's tree backoff.
	batch2Exec(t, s, `INSERT INTO memory_watermarks(source_id,scope_key) VALUES($1,'another')`, s.SourceID)
	run(true, nil)
	if batch2Count(t, s, `SELECT count(*) FROM memory_watermarks WHERE scope_key='another' AND compressed=generation`) != 1 {
		t.Fatal("blocked another scope")
	}
	batch2Exec(t, s, `UPDATE memory_watermarks SET raptor=generation,graph=generation WHERE scope_key='another'`)
	batch2Exec(t, s, `UPDATE jobs SET run_after=now() WHERE kind='memory_tree'`)
	run(true, unavailable)
	if batch2Count(t, s, `SELECT count(*) FROM jobs WHERE kind='memory_tree' AND attempt=2 AND run_after>now()+interval '14 minutes'`) != 1 {
		t.Fatal("second tree failure did not back off")
	}
	if _, err := (Models{Pool: s.Pool}).SaveAndActivate(ctx, model.Bindings{}, "fixture"); err != nil {
		t.Fatal(err)
	}
	run(true, unavailable)
	if batch2Count(t, s, `SELECT count(*) FROM jobs WHERE kind='memory_tree' AND attempt=1`) != 1 {
		t.Fatal("model revision did not reset counter")
	}
	batch2Exec(t, s, `UPDATE jobs SET run_after=now() WHERE kind='memory_tree'`)
	s.Memory.CheckModel = nil
	run(true, nil)
	run(false, nil)
	if batch2Count(t, s, `SELECT count(*) FROM jobs WHERE kind='memory_tree'`) != 0 {
		t.Fatal("completed retry survived success")
	}
}

func TestMemoryNightEmbeddingRecoveryAndStaleFence(t *testing.T) {
	s, e := nightFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	e.err = model.Failure{Code: "rate_limited"}
	now := time.Now()
	nav := 0
	s.Memory.Transform = func(_ context.Context, kind, input string, _ func(context.Context) bool) (string, error) {
		if kind == "navigation" {
			nav++
		}
		return input, nil
	}
	if ok, err := s.RunMemoryOnlyBatch(ctx, now, true); !ok || err != nil || nav != 1 {
		t.Fatal("missing L3 fallback", ok, err, nav)
	}
	if ok, err := s.RunMemoryOnlyBatch(ctx, now, true); ok || err != nil {
		t.Fatal("retried immediately", ok, err)
	}
	if batch2Count(t, s, `SELECT count(*) FROM memory_watermarks WHERE compressed=generation AND vector_space='' AND retry_at>now()+interval '110 seconds'`) != 1 {
		t.Fatal("missing embedding delay")
	}
	batch2Exec(t, s, `UPDATE memory_watermarks SET retry_at=now()`)
	if ok, err := s.RunMemoryOnlyBatch(ctx, now, true); !ok || !errors.Is(err, e.err) || nav != 1 {
		t.Fatal("repeated L3 while vectors unavailable", ok, err, nav)
	}
	if batch2Count(t, s, `SELECT count(*) FROM jobs WHERE kind='memory_base' AND attempt=2 AND run_after>now()+interval '290 seconds'`) != 1 {
		t.Fatal("embedding counter lost")
	}
	var j memoryJob
	if err := s.Pool.QueryRow(ctx, `SELECT scope_key,generation,fence FROM memory_watermarks`).Scan(&j.scope, &j.generation, &j.fence); err != nil {
		t.Fatal(err)
	}
	j.kind = "base"
	batch2Exec(t, s, `UPDATE memory_watermarks SET generation=generation+1,fence=fence+1,lease_until=now()+interval '1 minute'`)
	if ok, err := s.deferMemoryJob(ctx, s.Pool, j, e.err); ok || err != nil || batch2Count(t, s, `SELECT count(*) FROM memory_watermarks WHERE lease_until>now()`) != 1 {
		t.Fatal("stale fence released newer lease", ok, err)
	}
	j.fence++
	if ok, err := s.deferMemoryJob(ctx, s.Pool, j, e.err); ok || err != nil || batch2Count(t, s, `SELECT count(*) FROM memory_watermarks WHERE lease_until IS NULL AND retry_at<=now()`) != 1 {
		t.Fatal("stale generation delayed new work", ok, err)
	}
	e.err = nil
	if ok, err := s.RunMemoryOnlyBatch(ctx, now, true); !ok || err != nil || nav != 2 {
		t.Fatal("embedding recovery", ok, err, nav)
	}
	if batch2Count(t, s, `SELECT count(*) FROM memory_embeddings`) != 1 || batch2Count(t, s, `SELECT count(*) FROM jobs WHERE kind='memory_base'`) != 0 {
		t.Fatal("missing vectors or stale retry after recovery")
	}
}
