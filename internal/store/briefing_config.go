package store

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
	"lunarvow/internal/worker/briefing"
)

func readBriefingConfig(ctx context.Context, q taskQuery) (briefing.Config, error) {
	var c briefing.Config
	e := q.QueryRow(ctx, `SELECT enabled,push_time_bj,topics,max_items,fetch_article_body,last_scheduled_day,mode FROM briefing_config WHERE singleton`).Scan(&c.Enabled, &c.PushTimeBJ, &c.Topics, &c.MaxItems, &c.FetchArticleBody, &c.LastScheduledDay, &c.Mode)
	if c.Topics == nil {
		c.Topics = []string{}
	}
	return c, e
}
func (s *QQStore) BriefingConfig(ctx context.Context) (briefing.Config, error) {
	return readBriefingConfig(ctx, s.Pool)
}
func saveBriefingConfig(ctx context.Context, tx pgx.Tx, c briefing.Config) error {
	if e := c.Validate(); e != nil {
		return InputError(e.Error())
	}
	if c.Topics == nil {
		c.Topics = []string{}
	}
	topics, _ := json.Marshal(c.Topics)
	mode := c.EffectiveMode()
	_, e := tx.Exec(ctx, `UPDATE briefing_config SET enabled=$1,push_time_bj=$2,topics=$3,max_items=$4,fetch_article_body=$5,mode=$6,updated_at=now() WHERE singleton`, mode != "off", c.PushTimeBJ, topics, c.MaxItems, c.FetchArticleBody, mode)
	return e
}
func briefingAudit(ctx context.Context, tx pgx.Tx, actor, kind, key string) error {
	_, e := tx.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason) VALUES($1,'update','briefing',$2,$3)`, actor, kind+":"+key, "热点简报配置变更")
	return e
}
func (s *QQStore) SaveBriefingConfig(ctx context.Context, c briefing.Config, actor string) error {
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if e = saveBriefingConfig(ctx, tx, c); e != nil {
		return e
	}
	if e = briefingAudit(ctx, tx, actor, "config", s.SourceID); e != nil {
		return e
	}
	return tx.Commit(ctx)
}
func (s *QQStore) BriefingSources(ctx context.Context) ([]briefing.SourceConfig, error) {
	rows, e := s.Pool.Query(ctx, `SELECT id,name,kind,url,topic_hint,enabled FROM briefing_sources ORDER BY id`)
	if e != nil {
		return nil, e
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[briefing.SourceConfig])
}
func (s *QQStore) BriefingRecipients(ctx context.Context) ([]briefing.Recipient, error) {
	rows, e := s.Pool.Query(ctx, `SELECT id,kind,target_id,enabled FROM briefing_recipients WHERE source_id=$1 ORDER BY id`, s.SourceID)
	if e != nil {
		return nil, e
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[briefing.Recipient])
}
func (s *QQStore) SaveBriefingSource(ctx context.Context, v briefing.SourceConfig, actor string) error {
	if e := v.Validate(); e != nil {
		return InputError(e.Error())
	}
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if v.ID == 0 {
		e = tx.QueryRow(ctx, `INSERT INTO briefing_sources(name,kind,url,topic_hint,enabled) VALUES($1,$2,$3,$4,$5) RETURNING id`, v.Name, v.Kind, v.URL, v.TopicHint, v.Enabled).Scan(&v.ID)
	} else {
		_, e = tx.Exec(ctx, `UPDATE briefing_sources SET name=$2,kind=$3,url=$4,topic_hint=$5,enabled=$6,updated_at=now() WHERE id=$1`, v.ID, v.Name, v.Kind, v.URL, v.TopicHint, v.Enabled)
	}
	if e != nil {
		return e
	}
	if e = briefingAudit(ctx, tx, actor, "source", strconv.FormatInt(v.ID, 10)); e != nil {
		return e
	}
	return tx.Commit(ctx)
}
func saveBriefingRecipient(ctx context.Context, tx pgx.Tx, source string, v briefing.Recipient) error {
	if (v.Kind != "dm" && v.Kind != "group") || !qq.ID(v.TargetID).Positive() {
		return InputError("请填写 dm/group 与有效 QQ/群号")
	}
	// QQ IDs are numeric; normalize accepted forms before constructing JSON numbers.
	id, _ := strconv.ParseInt(v.TargetID, 10, 64)
	v.TargetID = strconv.FormatInt(id, 10)
	_, e := tx.Exec(ctx, `INSERT INTO briefing_recipients(source_id,kind,target_id,enabled) VALUES($1,$2,$3,$4) ON CONFLICT(source_id,kind,target_id) DO UPDATE SET enabled=excluded.enabled`, source, v.Kind, v.TargetID, v.Enabled)
	return e
}
func (s *QQStore) SaveBriefingRecipient(ctx context.Context, v briefing.Recipient, actor string) error {
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if e = saveBriefingRecipient(ctx, tx, s.SourceID, v); e != nil {
		return e
	}
	if e = briefingAudit(ctx, tx, actor, "recipient", v.TargetID); e != nil {
		return e
	}
	return tx.Commit(ctx)
}
func (s *QQStore) DeleteBriefing(ctx context.Context, kind string, id int64, actor string) error {
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if kind == "source" {
		_, e = tx.Exec(ctx, `DELETE FROM briefing_sources WHERE id=$1`, id)
	} else if kind == "recipient" {
		_, e = tx.Exec(ctx, `DELETE FROM briefing_recipients WHERE source_id=$1 AND id=$2`, s.SourceID, id)
	} else {
		return InputError("类型无效")
	}
	if e != nil {
		return e
	}
	if e = briefingAudit(ctx, tx, actor, kind, strconv.FormatInt(id, 10)); e != nil {
		return e
	}
	return tx.Commit(ctx)
}
func (s *QQStore) BriefingRuns(ctx context.Context) ([]map[string]any, error) {
	return consoleRows(ctx, s.Pool, `SELECT id,trigger_kind,origin,state,item_count,summary_json,delivery_report,error,created_at,finished_at FROM briefing_runs WHERE source_id=$1 ORDER BY id DESC LIMIT 30`, s.SourceID)
}
