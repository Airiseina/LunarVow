package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
	"lunarvow/internal/worker/briefing"
)

// ClaimBriefing commits the daily claim before any external IO. Manual runs do
// not advance the daily watermark; overlapping runs share a source-scoped claim.
func (s *QQStore) ClaimBriefing(ctx context.Context, now time.Time, manual bool) (int64, briefing.Config, error) {
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return 0, briefing.Config{}, e
	}
	defer tx.Rollback(ctx)
	var locked bool
	if e = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,633))`, s.SourceID).Scan(&locked); e != nil || !locked {
		return 0, briefing.Config{}, e
	}
	c, e := readBriefingConfig(ctx, tx)
	if e != nil {
		return 0, c, e
	}
	if e = c.Validate(); e != nil {
		return 0, c, e
	}
	if e = s.expireBriefingDeliveries(ctx, tx); e != nil {
		return 0, c, e
	}
	bj := now.In(time.FixedZone("Asia/Shanghai", 8*3600))
	day := bj.Format("2006-01-02")
	if !manual && !c.CloudDue(now) {
		return 0, c, tx.Commit(ctx)
	}
	// A process can die between collection and publication; report the expired
	// run instead of replaying an already claimed scheduled day.
	if _, e = tx.Exec(ctx, `UPDATE briefing_runs SET state='failed',error='执行进程中断或超时',finished_at=now() WHERE source_id=$1 AND state='running' AND created_at<now()-interval '4 minutes'`, s.SourceID); e != nil {
		return 0, c, e
	}
	var busy bool
	if e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM briefing_runs WHERE source_id=$1 AND state IN ('running','sending'))`, s.SourceID).Scan(&busy); e != nil {
		return 0, c, e
	}
	if busy {
		return 0, c, tx.Commit(ctx)
	}
	if !manual {
		if _, e = tx.Exec(ctx, `UPDATE briefing_config SET last_scheduled_day=$1 WHERE singleton`, day); e != nil {
			return 0, c, e
		}
	}
	kind := "scheduled"
	if manual {
		kind = "manual"
	}
	var id int64
	if e = tx.QueryRow(ctx, `INSERT INTO briefing_runs(source_id,trigger_kind) VALUES($1,$2) RETURNING id`, s.SourceID, kind).Scan(&id); e != nil {
		return 0, c, e
	}
	return id, c, tx.Commit(ctx)
}

func (s *QQStore) expireBriefingDeliveries(ctx context.Context, tx pgx.Tx) error {
	// Use the same run-before-delivery lock order as receipt settlement. All IO
	// here is local SQL; expiry never touches seen items or interaction ledgers.
	rows, err := tx.Query(ctx, `SELECT id FROM briefing_runs WHERE source_id=$1 AND state='sending' AND created_at<=now()-interval '30 minutes' ORDER BY id FOR UPDATE`, s.SourceID)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil || len(ids) == 0 {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE briefing_deliveries SET state='not_sent',code='delivery_expired',lease_until=NULL,payload=`+briefingWithoutInlineImages+` WHERE run_id=ANY($1::bigint[]) AND state IN ('queued','sending')`, ids); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE briefing_runs r SET delivery_report=(SELECT coalesce(jsonb_agg(jsonb_build_object('kind',kind,'target_id',target_id,'state',state,'code',code,'receipt',receipt,'fallback_used',fallback_used) ORDER BY id),'[]') FROM briefing_deliveries WHERE run_id=r.id),
 state=CASE WHEN EXISTS(SELECT FROM briefing_deliveries WHERE run_id=r.id AND state='confirmed') THEN 'partial' ELSE 'failed' END,
 finished_at=now() WHERE r.id=ANY($1::bigint[])`, ids)
	return err
}
func (s *QQStore) RunBriefing(ctx context.Context, now time.Time, manual bool) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	id, c, e := s.ClaimBriefing(ctx, now, manual)
	if e != nil {
		return "", e
	}
	if id == 0 {
		return "未触发：未到定时时间、今日已执行或已有简报正在执行。", nil
	}
	fail := func(err error) (string, error) {
		db, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		_, saveErr := s.Pool.Exec(db, `UPDATE briefing_runs SET state='failed',error=$3,finished_at=now() WHERE id=$1 AND source_id=$2 AND state='running'`, id, s.SourceID, err.Error())
		return "", errors.Join(err, saveErr)
	}
	if !qq.ID(s.AdminID).Positive() {
		return fail(errors.New("需先配置 LUNARVOW_QQ_ADMIN_ID 管理员 QQ"))
	}
	if s.BriefingCollector == nil || s.BriefingConsumer == nil {
		return fail(errors.New("简报采集/总结服务未就绪"))
	}
	sources, e := s.BriefingSources(ctx)
	if e != nil {
		return fail(e)
	}
	rows, e := s.Pool.Query(ctx, `SELECT dedup_hash FROM briefing_seen_items WHERE source_id=$1 AND seen_at>now()-interval '72 hours'`, s.SourceID)
	if e != nil {
		return fail(e)
	}
	keys, e := pgx.CollectRows(rows, pgx.RowTo[string])
	if e != nil {
		return fail(e)
	}
	seen := map[string]bool{}
	for _, k := range keys {
		seen[k] = true
	}
	col, e := s.BriefingCollector.Collect(ctx, briefing.QueryPlan{Topics: c.Topics, Sources: sources, Seen: seen, FetchArticleBody: c.FetchArticleBody, Now: now})
	if e != nil {
		return fail(e)
	}
	edition, e := s.BriefingConsumer.Consume(ctx, col, c.MaxItems)
	if e != nil {
		return fail(e)
	}
	if len(col.Candidates) == 0 && len(col.Warnings) > 0 {
		return fail(errors.New("本轮信源均不可用或未取得有效资讯"))
	}
	targets, e := s.BriefingRecipients(ctx)
	if e != nil {
		return fail(e)
	}
	if e = s.PublishBriefing(ctx, id, edition, targets, now); e != nil {
		return fail(e)
	}
	if len(edition.Items) == 0 {
		return fmt.Sprintf("简报 #%d：empty（本轮无精选内容）。", id), nil
	}
	return fmt.Sprintf("已生成简报 #%d（精选 %d 条），已进入独立投递队列，送达结果请查看面板。", id, len(edition.Items)), nil
}
func (s *QQStore) PublishBriefing(ctx context.Context, id int64, edition briefing.Edition, targets []briefing.Recipient, now time.Time) error {
	if !qq.ID(s.AdminID).Positive() {
		return errors.New("管理员 QQ 未配置")
	}
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	raw, _ := json.Marshal(edition)
	state := "sending"
	if len(edition.Items) == 0 {
		state = "empty"
	}
	tag, e := tx.Exec(ctx, `UPDATE briefing_runs SET state=$3,item_count=$4,summary_json=$5,error=$6,finished_at=CASE WHEN $3='empty' THEN now() ELSE NULL END WHERE id=$1 AND source_id=$2 AND state='running'`, id, s.SourceID, state, len(edition.Items), raw, joinWarnings(edition.Warnings))
	if e != nil {
		return e
	}
	if tag.RowsAffected() == 0 {
		return errors.New("简报执行权已失效")
	}
	if len(edition.Items) > 0 {
		targets = append([]briefing.Recipient{{Kind: "dm", TargetID: s.AdminID, Enabled: true}}, targets...)
		for _, t := range targets {
			if !t.Enabled {
				continue
			}
			op, params, text := briefing.Forward(s.Account, t, edition, now)
			payload, e := json.Marshal(params)
			if e != nil {
				return e
			}
			if _, e = tx.Exec(ctx, `INSERT INTO briefing_deliveries(run_id,kind,target_id,operation,payload,fallback_text) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, id, t.Kind, t.TargetID, op, payload, text); e != nil {
				return e
			}
		}
	}
	if _, e = tx.Exec(ctx, `DELETE FROM briefing_seen_items WHERE source_id=$1 AND seen_at<now()-interval '14 days'`, s.SourceID); e != nil {
		return e
	}
	return tx.Commit(ctx)
}
func joinWarnings(w []string) string {
	b, _ := json.Marshal(w)
	if len(w) == 0 {
		return ""
	}
	return string(b)
}

type BriefingDelivery struct {
	ID, RunID    int64
	Recipient    briefing.Recipient
	Operation    string
	Payload      json.RawMessage
	FallbackText string
	FallbackUsed bool
	Attempts     int
}

func (s *QQStore) ClaimBriefingDelivery(ctx context.Context) (*BriefingDelivery, error) {
	// A bounded second attempt recovers lost receipts/restarts without an
	// unbounded broadcast replay loop.
	d := &BriefingDelivery{}
	e := s.Pool.QueryRow(ctx, `WITH pick AS (SELECT d.id FROM briefing_deliveries d JOIN briefing_runs r ON r.id=d.run_id WHERE r.source_id=$1 AND r.state='sending' AND r.created_at>now()-interval '30 minutes' AND (d.state='queued' OR d.state='sending' AND d.lease_until<now()) ORDER BY d.id LIMIT 1 FOR UPDATE OF d SKIP LOCKED)
 UPDATE briefing_deliveries d SET state='sending',attempts=attempts+1,lease_until=now()+interval '60 seconds' FROM pick WHERE d.id=pick.id RETURNING d.id,d.run_id,d.kind,d.target_id,d.operation,d.payload,d.fallback_text,d.fallback_used,d.attempts`, s.SourceID).Scan(&d.ID, &d.RunID, &d.Recipient.Kind, &d.Recipient.TargetID, &d.Operation, &d.Payload, &d.FallbackText, &d.FallbackUsed, &d.Attempts)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, nil
	}
	return d, e
}
func (s *QQStore) BriefingTargetAllowed(ctx context.Context, t briefing.Recipient, p qq.Policy, friends []string) (bool, error) {
	if t.Kind != "dm" || t.TargetID != s.AdminID {
		var enabled bool
		if err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM briefing_recipients WHERE source_id=$1 AND kind=$2 AND target_id=$3 AND enabled)`, s.SourceID, t.Kind, t.TargetID).Scan(&enabled); err != nil || !enabled {
			return false, err
		}
	}
	return s.PushTargetAllowed(ctx, t.Kind, t.TargetID, p, friends)
}

// PushTargetAllowed shares delivery boundaries without requiring a plugin's
// destination to be listed in the briefing-specific subscription table.
func (s *QQStore) PushTargetAllowed(ctx context.Context, kind, target string, p qq.Policy, friends []string) (bool, error) {
	return pushTargetAllowed(ctx, s.Pool, s.SourceID, s.Account, s.AdminID, kind, target, p, friends)
}
func pushTargetAllowed(ctx context.Context, q taskQuery, source, account, admin, kind, target string, p qq.Policy, friends []string) (bool, error) {
	if !qq.ID(target).Positive() || !p.CanSend(kind, target) {
		return false, nil
	}
	if kind == "dm" && target != admin && !slices.Contains(friends, target) {
		return false, nil
	}
	var banned bool
	if kind == "dm" {
		err := q.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_relations WHERE source_id=$1 AND actor_id=$2 AND score<0)`, source, target).Scan(&banned)
		return err == nil && !banned, err
	}
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_group_activity g JOIN threads t ON t.id=g.thread_id WHERE t.logical_key=$1 AND g.score<0)`, "qq:"+account+":group:"+target).Scan(&banned)
	return err == nil && !banned, err
}
func (s *QQStore) UseBriefingFallback(ctx context.Context, d *BriefingDelivery) error {
	op, params := briefing.TextParams(d.Recipient, d.FallbackText)
	raw, _ := json.Marshal(params)
	tag, e := s.Pool.Exec(ctx, `UPDATE briefing_deliveries SET fallback_used=true,operation=$3,payload=$4,lease_until=now()+interval '60 seconds' WHERE id=$1 AND attempts=$2 AND state='sending' AND NOT fallback_used`, d.ID, d.Attempts, op, raw)
	if e == nil && tag.RowsAffected() == 0 {
		return errors.New("简报投递权已失效")
	}
	return e
}
func (s *QQStore) FinishBriefingDelivery(ctx context.Context, d *BriefingDelivery, state, code, receipt string) error {
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	// Match the scheduled claimant's lock order before advancing its watermark.
	if _, e = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,633))`, s.SourceID); e != nil {
		return e
	}
	var edition briefing.Edition
	var origin, trigger string
	if e = tx.QueryRow(ctx, `SELECT summary_json,origin,trigger_kind FROM briefing_runs WHERE id=$1 AND source_id=$2 FOR UPDATE`, d.RunID, s.SourceID).Scan(&edition, &origin, &trigger); e != nil {
		return e
	}
	if (state == "unknown" || code == "not_submitted") && d.Attempts < 2 {
		state = "queued"
	}
	tag, e := tx.Exec(ctx, `UPDATE briefing_deliveries SET state=$3,code=$4,receipt=$5,lease_until=NULL,payload=CASE WHEN $3 IN ('queued','sending') THEN payload ELSE `+briefingWithoutInlineImages+` END WHERE id=$1 AND attempts=$2 AND state='sending'`, d.ID, d.Attempts, state, code, receipt)
	if e != nil {
		return e
	}
	if tag.RowsAffected() == 0 {
		return tx.Commit(ctx)
	}
	if state == "confirmed" {
		if origin == "local" && trigger == "scheduled" {
			if _, e = tx.Exec(ctx, `UPDATE briefing_config SET last_scheduled_day=greatest(last_scheduled_day,to_char(now() AT TIME ZONE 'Asia/Shanghai','YYYY-MM-DD')) WHERE singleton AND NOT EXISTS(SELECT FROM briefing_deliveries WHERE run_id=$1 AND id<>$2 AND state='confirmed')`, d.RunID, d.ID); e != nil {
				return e
			}
		}
		for _, item := range edition.SeenItems {
			if _, e = tx.Exec(ctx, `INSERT INTO briefing_seen_items(source_id,dedup_hash,canonical_url,title) VALUES($1,$2,$3,$4) ON CONFLICT(source_id,dedup_hash) DO UPDATE SET seen_at=now(),canonical_url=excluded.canonical_url,title=excluded.title`, s.SourceID, item.Hash, item.CanonicalURL, item.Title); e != nil {
				return e
			}
		}
	}
	_, e = tx.Exec(ctx, `UPDATE briefing_runs r SET delivery_report=(SELECT coalesce(jsonb_agg(jsonb_build_object('kind',kind,'target_id',target_id,'state',state,'code',code,'receipt',receipt,'fallback_used',fallback_used) ORDER BY id),'[]') FROM briefing_deliveries WHERE run_id=r.id),
 state=CASE WHEN EXISTS(SELECT FROM briefing_deliveries WHERE run_id=r.id AND state IN ('queued','sending')) THEN 'sending' WHEN NOT EXISTS(SELECT FROM briefing_deliveries WHERE run_id=r.id AND state<>'confirmed') THEN 'completed' WHEN EXISTS(SELECT FROM briefing_deliveries WHERE run_id=r.id AND state='confirmed') THEN 'partial' ELSE 'failed' END,
 finished_at=CASE WHEN EXISTS(SELECT FROM briefing_deliveries WHERE run_id=r.id AND state IN ('queued','sending')) THEN NULL ELSE now() END WHERE r.id=$1`, d.RunID)
	if e != nil {
		return e
	}
	return tx.Commit(ctx)
}
