package store

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"lunarvow/internal/memory/retriever"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"lunarvow/internal/model"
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
func (s Models) StartCall(ctx context.Context, c model.Call) (int64, error) {
	var id int64
	err := s.Pool.QueryRow(ctx, `INSERT INTO model_calls(revision_id,turn_id,role,provider,model,personality_version,purpose,attempt,event_id)
		VALUES(NULLIF($1,0),NULLIF($2,'')::uuid,$3,$4,$5,NULLIF($6,''),$7,$8,NULLIF($9,'')::uuid) RETURNING id`, c.Revision, c.TurnID, c.Role, c.Target.Provider, c.Target.Model, c.Personality, c.Purpose, c.Attempt, c.EventID).Scan(&id)
	return id, err
}
func (s Models) FinishCall(ctx context.Context, id int64, code string, u *model.Usage) error {
	var a, b, c *int
	if u != nil {
		a, b, c = &u.Input, &u.Output, &u.Total
	}
	_, err := s.Pool.Exec(ctx, `UPDATE model_calls SET finished_at=now(),state=CASE WHEN $2='' THEN 'ok' ELSE 'error' END,
        error_code=NULLIF($2,''),input_tokens=$3,output_tokens=$4,total_tokens=$5 WHERE id=$1`, id, code, a, b, c)
	return err
}
func (s Models) Calls(ctx context.Context) ([]model.Record, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,COALESCE(revision_id,0),role,provider,model,COALESCE(personality_version,''),purpose,attempt,state,
      COALESCE(error_code,''),input_tokens,output_tokens,total_tokens,started_at FROM model_calls ORDER BY id DESC LIMIT 30`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []model.Record
	for rows.Next() {
		var r model.Record
		var a, b, c *int
		if err := rows.Scan(&r.ID, &r.Revision, &r.Role, &r.Target.Provider, &r.Target.Model, &r.Personality, &r.Purpose, &r.Attempt, &r.State, &r.Code, &a, &b, &c, &r.Started); err != nil {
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
	remote.Audit = func(ctx context.Context, role string, started time.Time, callErr error) {
		finished := time.Now()
		db, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		code := model.Code(callErr)
		var failure retriever.ProviderError
		if errors.As(callErr, &failure) {
			code = failure.Error()
		}
		_, err := s.Pool.Exec(db, `INSERT INTO model_calls(revision_id,role,provider,model,purpose,attempt,state,error_code,started_at,finished_at)
    VALUES(NULLIF($1,0),$2,$3,$4,$2,1,CASE WHEN $5='' THEN 'ok' ELSE 'error' END,NULLIF($5,''),$6,$7)`, revision, role, target.Provider, remote.Model, code, started, finished)
		if err != nil {
			slog.WarnContext(ctx, "检索模型用量记录失败", "role", role, "reason", "数据库写入失败")
		}
	}
	return remote
}
