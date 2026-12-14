package store

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	oteltrace "go.opentelemetry.io/otel/trace"

	"lunarvow/internal/memory/retriever"
	"lunarvow/internal/model"
	"lunarvow/internal/trace"
)

type Models struct{ Pool *pgxpool.Pool }

var ErrModelRevision = errors.New("model revision unavailable")

// DeleteRevision serializes with activation while retaining usage and audit rows.
func (s Models) DeleteRevision(ctx context.Context, id int64, actor string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var active int64
	if err = tx.QueryRow(ctx, `SELECT COALESCE(revision_id,0) FROM model_active FOR UPDATE`).Scan(&active); err != nil {
		return err
	}
	if active == id {
		return InputError("不能删除当前正在生效的版本")
	}
	var revision int64
	if err = tx.QueryRow(ctx, `SELECT id FROM model_revisions WHERE id=$1 FOR UPDATE`, id).Scan(&revision); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE model_calls SET revision_id=NULL WHERE revision_id=$1`, id); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM model_revisions WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,before_revision_id,reason)
 VALUES($1,'delete','model_revision',$2,$3,'admin deletion')`, actor, strconv.FormatInt(id, 10), id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SaveAndActivate publishes a complete binding revision in one short transaction.
func (s Models) SaveAndActivate(ctx context.Context, b model.Bindings, actor string) (int64, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var previous, id int64
	if err = tx.QueryRow(ctx, `SELECT COALESCE(revision_id,0) FROM model_active FOR UPDATE`).Scan(&previous); err != nil {
		return 0, err
	}
	if err = tx.QueryRow(ctx, `INSERT INTO config_revisions(object_kind,object_key,previous_revision_id,actor_id,reason)
		VALUES('model','bindings',NULLIF($1,0),$2,'save and activate') RETURNING id`, previous, actor).Scan(&id); err != nil {
		return 0, err
	}
	data, err := json.Marshal(b)
	if err != nil {
		return 0, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO model_revisions(id,bindings) VALUES($1,$2)`, id, data); err != nil {
		return 0, err
	}
	if _, err = tx.Exec(ctx, `UPDATE model_active SET revision_id=$1`, id); err != nil {
		return 0, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,before_revision_id,after_revision_id,reason)
		VALUES($1,'activate','model','bindings',NULLIF($2,0),$3,'save and activate')`, actor, previous, id); err != nil {
		return 0, err
	}
	return id, tx.Commit(ctx)
}

func (s Models) Active(ctx context.Context) (model.Revision, error) {
	var rev model.Revision
	err := s.Pool.QueryRow(ctx, `SELECT COALESCE(r.id,0),COALESCE(r.bindings,'{}'),r.probed_at IS NOT NULL FROM model_active a LEFT JOIN model_revisions r ON r.id=a.revision_id`).Scan(&rev.ID, &rev.Bindings, &rev.Probed)
	return rev, err
}
func (s Models) Revision(ctx context.Context, id int64) (model.Revision, error) {
	var r model.Revision
	err := s.Pool.QueryRow(ctx, `SELECT id,bindings,probed_at IS NOT NULL FROM model_revisions WHERE id=$1`, id).Scan(&r.ID, &r.Bindings, &r.Probed)
	return r, err
}
func (s Models) Revisions(ctx context.Context) ([]model.Revision, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,bindings,probed_at IS NOT NULL FROM model_revisions ORDER BY id DESC LIMIT 20`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []model.Revision
	for rows.Next() {
		var r model.Revision
		if err := rows.Scan(&r.ID, &r.Bindings, &r.Probed); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}
func (s Models) Draft(ctx context.Context, b model.Bindings, actor string) (int64, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var id int64
	if err = tx.QueryRow(ctx, `INSERT INTO config_revisions(object_kind,object_key,previous_revision_id,actor_id,reason)
        SELECT 'model','bindings',revision_id,$1,'draft' FROM model_active RETURNING id`, actor).Scan(&id); err != nil {
		return 0, err
	}
	data, err := json.Marshal(b)
	if err != nil {
		return 0, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO model_revisions(id,bindings) VALUES($1,$2)`, id, data); err != nil {
		return 0, err
	}
	return id, tx.Commit(ctx)
}
func (s Models) MarkProbed(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `UPDATE model_revisions SET probed_at=now() WHERE id=$1`, id)
	return err
}
func (s Models) Activate(ctx context.Context, id int64, actor string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var before int64
	if err = tx.QueryRow(ctx, `SELECT COALESCE(revision_id,0) FROM model_active FOR UPDATE`).Scan(&before); err != nil {
		return err
	}
	if id != 0 {
		var tested bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM model_revisions WHERE id=$1)`, id).Scan(&tested); err != nil {
			return err
		}
		if !tested {
			return ErrModelRevision
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE model_active SET revision_id=NULLIF($1,0)`, id); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,before_revision_id,after_revision_id,reason)
        VALUES($1,'activate','model','bindings',NULLIF($2,0),NULLIF($3,0),'admin selection')`, actor, before, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func activeTraceID(ctx context.Context) string {
	if sc := oteltrace.SpanContextFromContext(ctx); sc.IsValid() {
		return sc.TraceID().String()
	}
	return ""
}

func (s Models) StartCall(ctx context.Context, c model.Call) (int64, error) {
	var id int64
	if c.TraceID == "" {
		c.TraceID = activeTraceID(ctx)
	}
	err := s.Pool.QueryRow(ctx, `INSERT INTO model_calls(revision_id,turn_id,role,provider,model,personality_version,purpose,attempt,event_id,trace_id,operation)
		VALUES(NULLIF($1,0),NULLIF($2,'')::uuid,$3,$4,$5,NULLIF($6,''),$7,$8,NULLIF($9,'')::uuid,NULLIF($10,''),NULLIF($11,'')) RETURNING id`,
		c.Revision, c.TurnID, c.Role, c.Target.Provider, c.Target.Model, c.Personality, c.Purpose, c.Attempt, c.EventID, c.TraceID, c.Operation).Scan(&id)
	return id, err
}
func (s Models) FinishCall(ctx context.Context, id int64, outcome model.CallOutcome) error {
	var a, b, c *int
	if u := outcome.Usage; u != nil {
		a, b, c = &u.Input, &u.Output, &u.Total
	}
	_, err := s.Pool.Exec(ctx, `UPDATE model_calls SET finished_at=now(),state=CASE WHEN $2='' THEN 'ok' ELSE 'error' END,
        error_code=NULLIF($2,''),input_tokens=$3,output_tokens=$4,total_tokens=$5,
        http_status=NULLIF($6,0),error_detail=NULLIF($7,'') WHERE id=$1`,
		id, outcome.Code, a, b, c, outcome.HTTPStatus, trace.SafeText(outcome.ErrorDetail, 300))
	return err
}

const callColumns = `SELECT id,COALESCE(revision_id,0),role,provider,model,COALESCE(personality_version,''),purpose,attempt,state,
      COALESCE(error_code,''),input_tokens,output_tokens,total_tokens,started_at,finished_at,
      COALESCE(turn_id::text,''),COALESCE(event_id::text,''),COALESCE(trace_id,''),COALESCE(operation,''),
      COALESCE(http_status,0),COALESCE(error_detail,'') FROM model_calls `

func (s Models) Calls(ctx context.Context) ([]model.Record, error) {
	return s.callRows(ctx, "ORDER BY id DESC LIMIT 30")
}

type ErrorCallFilter struct {
	BeforeID                     int64
	Limit                        int
	Role, Operation, Provider, Q string
}

func (s Models) ErrorCalls(ctx context.Context, f ErrorCallFilter) ([]model.Record, error) {
	// The console requests one lookahead row beyond its 100-item page limit.
	if f.Limit <= 0 {
		f.Limit = 50
	}
	return s.callRows(ctx, `WHERE state='error' AND ($1::bigint=0 OR id<$1)
		AND ($2::text='' OR role=$2) AND ($3::text='' OR operation=$3) AND ($4::text='' OR provider=$4)
		AND ($5::text='' OR strpos(lower(concat_ws(' ',trace_id,event_id,turn_id,role,operation,provider,model,
			error_code,http_status,error_detail)),lower($5))>0)
		ORDER BY id DESC LIMIT $6`, f.BeforeID, f.Role, f.Operation, f.Provider, strings.TrimSpace(f.Q), min(f.Limit, 101))
}

func (s Models) callRows(ctx context.Context, clause string, args ...any) ([]model.Record, error) {
	rows, err := s.Pool.Query(ctx, callColumns+clause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []model.Record
	for rows.Next() {
		var r model.Record
		var a, b, c *int
		if err := rows.Scan(&r.ID, &r.Revision, &r.Role, &r.Target.Provider, &r.Target.Model, &r.Personality, &r.Purpose, &r.Attempt, &r.State, &r.Code, &a, &b, &c, &r.Started,
			&r.Finished, &r.TurnID, &r.EventID, &r.TraceID, &r.Operation, &r.HTTPStatus, &r.ErrorDetail); err != nil {
			return nil, err
		}
		if a != nil && b != nil && c != nil {
			r.Usage = &model.Usage{Input: *a, Output: *b, Total: *c}
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

// ObserveRetrieval writes usage after remote IO, even if the request deadline expired.
func (s Models) ObserveRetrieval(remote retriever.Remote, target model.Target, revision int64) retriever.Remote {
	remote.Provider = target.Provider
	remote.Audit = func(ctx context.Context, role string, started time.Time, callErr error) {
		finished := time.Now()
		db, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		code := model.Code(callErr)
		operation := "retrieval.embed"
		if role == "reranker" {
			operation = "retrieval.rerank"
		}
		var status int
		var detail string
		var failure retriever.ProviderError
		if errors.As(callErr, &failure) {
			status, detail = failure.Status, trace.SafeText(failure.Reason, 300)
			code = "retrieval_provider_error"
		} else if errors.Is(callErr, retriever.ErrProvider) {
			code, detail = "invalid_retrieval_response", retriever.ErrProvider.Error()
		}
		_, err := s.Pool.Exec(db, `INSERT INTO model_calls(revision_id,role,provider,model,purpose,attempt,state,error_code,started_at,finished_at,
			trace_id,operation,http_status,error_detail)
    VALUES(NULLIF($1,0),$2,$3,$4,$2,1,CASE WHEN $5='' THEN 'ok' ELSE 'error' END,NULLIF($5,''),$6,$7,
			NULLIF($8,''),$9,NULLIF($10,0),NULLIF($11,''))`, revision, role, target.Provider, remote.Model, code, started, finished,
			activeTraceID(ctx), operation, status, detail)
		if err != nil {
			slog.WarnContext(ctx, "检索模型用量记录失败", "role", role, "reason", "数据库写入失败")
		}
	}
	return remote
}
