//go:build integration

package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	oteltrace "go.opentelemetry.io/otel/trace"

	"lunarvow/internal/memory/retriever"
	"lunarvow/internal/model"
	"lunarvow/migrations"
)

func TestModelCallMigrationAndDiagnostics(t *testing.T) {
	s := profileAssetDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cfg := s.Pool.Config().ConnConfig
	schema, _, _ := strings.Cut(cfg.RuntimeParams["search_path"], ",")
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	migrator, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS, goose.WithTableName(schema+".goose_db_version"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = migrator.DownTo(ctx, 8); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO model_calls(role,provider,model,purpose,attempt,state,error_code)
 VALUES('chat','legacy','old','chat',1,'error','timeout')`); err != nil {
		t.Fatal(err)
	}
	if _, err = migrator.UpTo(ctx, 9); err != nil {
		t.Fatal(err)
	}
	m := Models{Pool: s.Pool}
	rows, err := m.Calls(ctx)
	if err != nil || len(rows) != 1 || rows[0].Code != "timeout" || rows[0].TraceID != "" || rows[0].Finished != nil || rows[0].Usage != nil {
		t.Fatal("legacy record", err)
	}
	var event, turn string
	if err = s.Pool.QueryRow(ctx, `WITH th AS (INSERT INTO threads(logical_key,kind,owner_id) VALUES('dm-test','dm','54321') RETURNING id),
 ev AS (INSERT INTO events(source_id,thread_id,seq,actor_id,dedup_key,kind,occurred_at)
 SELECT $1,th.id,1,'54321','migration-test','qq_message',now() FROM th RETURNING id,thread_id)
 INSERT INTO turns(thread_id,input_event_id,input_watermark,status) SELECT thread_id,id,1,'completed' FROM ev RETURNING input_event_id::text,id::text`, s.SourceID).Scan(&event, &turn); err != nil {
		t.Fatal(err)
	}
	sc := oteltrace.NewSpanContext(oteltrace.SpanContextConfig{TraceID: oteltrace.TraceID{1}, SpanID: oteltrace.SpanID{2}})
	ctx = oteltrace.ContextWithSpanContext(ctx, sc)
	call := model.Call{EventID: event, TurnID: turn, Role: "chat", Purpose: "chat", Operation: "chat.generate", Target: model.Target{Provider: "fixture", Model: "m"}, Attempt: 1}
	id, err := m.StartCall(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.FinishCall(ctx, id, model.CallOutcome{Code: "rate_limited", HTTPStatus: 429, ErrorDetail: "quota exhausted Bearer SENTINEL " + strings.Repeat("错", 350), Usage: &model.Usage{Input: 5, Output: 3, Total: 8}}); err != nil {
		t.Fatal(err)
	}
	remote := m.ObserveRetrieval(retriever.Remote{Endpoint: retriever.Endpoint{Model: "embed"}}, call.Target, 0)
	remote.Audit(ctx, "embedding", time.Now(), retriever.ProviderError{Status: 503, Reason: "upstream https://host/v1?sig=SENTINEL"})
	remote.Audit(ctx, "reranker", time.Now(), nil)
	first, err := m.ErrorCalls(ctx, ErrorCallFilter{Limit: 1})
	if err != nil || len(first) != 1 || first[0].Operation != "retrieval.embed" || first[0].HTTPStatus != 503 || first[0].TraceID != sc.TraceID().String() || strings.Contains(first[0].ErrorDetail, "SENTINEL") {
		t.Fatal("retrieval audit", err)
	}
	next, err := m.ErrorCalls(ctx, ErrorCallFilter{BeforeID: first[0].ID, Role: "chat", Operation: "chat.generate", Provider: "fixture", Q: "QUOTA"})
	if err != nil || len(next) != 1 {
		t.Fatal("filtered cursor", err)
	}
	r := next[0]
	if r.ID != id || r.TraceID != sc.TraceID().String() || r.EventID != event || r.TurnID != turn || r.Finished == nil || r.HTTPStatus != 429 || r.Usage == nil || r.Usage.Total != 8 || len([]rune(r.ErrorDetail)) != 300 || strings.Contains(r.ErrorDetail, "SENTINEL") {
		t.Fatal("call diagnostic")
	}
	if _, err = migrator.DownTo(ctx, 8); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM model_calls`).Scan(&count); err != nil || count != 4 {
		t.Fatal("lost records on rollback", err)
	}
	if _, err = migrator.UpTo(ctx, migrations.Version); err != nil {
		t.Fatal(err)
	}
}
