package store

import (
	"context"
	"encoding/json"
	"errors"
	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"
	"lunarvow/internal/telemetry"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"lunarvow/internal/config"
	"lunarvow/internal/memory"
	"lunarvow/internal/model"
	"lunarvow/internal/rsi"
)

type RSI struct {
	DescribeCritic func(context.Context) (string, error)
	Pool           *pgxpool.Pool
	Defaults       config.RSI
	CheckModel     func(context.Context) error
	Evaluate       func(context.Context, string, rsi.Input, func(context.Context) bool) (rsi.Scorecard, error)
	Generalize     func(context.Context, rsi.StyleInput, func(context.Context) bool) (rsi.StyleDraft, error)
	MineStyle      func(context.Context, rsi.HumanStyleInput, func(context.Context) bool) (rsi.HumanStyleResult, error)
}
type RSISettings struct {
	Enabled, AutoApplyGlobal, ProactiveGate bool
	EnableOverride                          string
	AutoOverride, GateOverride              string
}

func (s *RSI) Settings(ctx context.Context) (RSISettings, error) {
	v := RSISettings{Enabled: s.Defaults.Enabled, AutoApplyGlobal: s.Defaults.AutoApplyGlobal, ProactiveGate: s.Defaults.ProactiveGate}
	err := s.Pool.QueryRow(ctx, `SELECT coalesce(auto_apply_global,$1),coalesce(proactive_gate,$2),coalesce(auto_apply_global::text,'default'),coalesce(proactive_gate::text,'default'),coalesce(enabled,$3),coalesce(enabled::text,'default') FROM rsi_settings`, v.AutoApplyGlobal, v.ProactiveGate, v.Enabled).Scan(&v.AutoApplyGlobal, &v.ProactiveGate, &v.AutoOverride, &v.GateOverride, &v.Enabled, &v.EnableOverride)
	return v, err
}
func (s *RSI) ProactiveGate(ctx context.Context) bool {
	if s == nil {
		return false
	}
	v, err := s.Settings(ctx)
	return err == nil && v.Enabled && v.ProactiveGate
}
func (s *RSI) ActiveStyle(ctx context.Context) (model.Style, error) {
	var out model.Style
	settings, err := s.Settings(ctx)
	if err != nil {
		return out, err
	}
	if !settings.Enabled {
		return out, nil
	}
	err = s.Pool.QueryRow(ctx, `SELECT coalesce(style_revision,0),coalesce((SELECT string_agg(body,E'\n' ORDER BY support DESC,last_hit DESC,lesson_key) FROM rsi_style_rules WHERE state='active'),'') FROM rsi_settings`).Scan(&out.Revision, &out.Body)
	return out, err
}
func (s *RSI) SetSettings(ctx context.Context, auto, gate *bool, actor string, enable ...*bool) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `UPDATE rsi_settings SET auto_apply_global=$1,proactive_gate=$2`, auto, gate); err != nil {
		return err
	}
	if len(enable) > 0 {
		if _, err = tx.Exec(ctx, `UPDATE rsi_settings SET enabled=$1`, enable[0]); err != nil {
			return err
		}
	}
	var master bool
	if err = tx.QueryRow(ctx, `SELECT coalesce(enabled,$1) FROM rsi_settings`, s.Defaults.Enabled).Scan(&master); err != nil {
		return err
	}
	// Switching automatic application on also publishes already supported drafts.
	enabled := s.Defaults.AutoApplyGlobal
	if auto != nil {
		enabled = *auto
	}
	if master && enabled {
		tag, e := tx.Exec(ctx, `UPDATE rsi_style_rules SET state='active' WHERE state='staged' AND support>=3 AND body<>''`)
		if e != nil {
			return e
		}
		if tag.RowsAffected() > 0 {
			if err = publishRSIStyle(ctx, tx, actor, "enable automatic style application"); err != nil {
				return err
			}
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason) VALUES($1,'update','rsi','settings','runtime overrides')`, actor); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type RSIEvaluation struct {
	ID            int64
	EventID       string
	Signal, Error string
	Question      string
	Reply         string
	ScopeKey      string
	Card          rsi.Scorecard
	Created       time.Time
}
type RSIPage struct {
	CriticModel string
	Pending     int64
	NightUsed   int
	NightQuota  int
	LastError   string
	Settings    RSISettings
	Rules       []rsi.Rule
	Evaluations []RSIEvaluation
	Revisions   []int64
	Mood        MoodState
	FewShots    []FewShotRecord
	Expressions []ExpressionRecord
	Jargons     []JargonRecord
}

func rsiRules(ctx context.Context, q memoryReader) ([]rsi.Rule, error) {
	rows, err := q.Query(ctx, `SELECT lesson_key,body,state,support,last_hit FROM rsi_style_rules ORDER BY support DESC,last_hit DESC,lesson_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []rsi.Rule{}
	for rows.Next() {
		var r rsi.Rule
		if err = rows.Scan(&r.Key, &r.Body, &r.State, &r.Support, &r.LastHit); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
func (s *RSI) Inspect(ctx context.Context) (RSIPage, error) {
	var p RSIPage
	var err error
	if p.Settings, err = s.Settings(ctx); err != nil {
		return p, err
	}
	if s.DescribeCritic != nil {
		p.CriticModel, err = s.DescribeCritic(ctx)
		if err != nil {
			return p, err
		}
	}
	if err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM rsi_deliveries WHERE NOT processed`).Scan(&p.Pending); err != nil {
		return p, err
	}
	p.NightQuota = 20
	todayCST := time.Now().In(time.FixedZone("CST", 8*3600)).Format("2006-01-02")
	if err = s.Pool.QueryRow(ctx, `SELECT coalesce(max(CASE WHEN night=$1::date THEN used ELSE 0 END),0) FROM rsi_watermarks`, todayCST).Scan(&p.NightUsed); err != nil {
		return p, err
	}
	if s.CheckModel != nil {
		if check := s.CheckModel(ctx); check != nil {
			p.LastError = check.Error()
		}
	}
	if p.Rules, err = rsiRules(ctx, s.Pool); err != nil {
		return p, err
	}
	rows, err := s.Pool.Query(ctx, `SELECT ev.delivery_id,ev.event_id::text,ev.signal,coalesce(ev.assessment,'{}'),ev.error_code,ev.created_at,
 left(coalesce(c.text_body,q.text_body,''),200),
 coalesce(left(coalesce(rc.segments,o.payload->'message')->0->'data'->>'text',200),''),
 CASE WHEN th.kind='group' THEN 'group:'||ev.thread_id::text WHEN th.kind='dm' THEN 'dm:'||ev.thread_id::text ELSE 'global' END
 FROM rsi_evaluations ev
 LEFT JOIN rsi_deliveries d ON d.id=ev.delivery_id
 LEFT JOIN outbox o ON o.action_id=d.action_id
 LEFT JOIN conversation_replies_cold rc ON rc.action_id=d.action_id
 LEFT JOIN threads th ON th.id=ev.thread_id
 LEFT JOIN qq_messages q ON q.event_id=ev.event_id
 LEFT JOIN conversation_messages_cold c ON c.event_id=ev.event_id
 WHERE NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=ev.event_id)
 ORDER BY ev.created_at DESC,ev.delivery_id DESC LIMIT 30`)
	if err != nil {
		return p, err
	}
	for rows.Next() {
		var e RSIEvaluation
		if err = rows.Scan(&e.ID, &e.EventID, &e.Signal, &e.Card, &e.Error, &e.Created, &e.Question, &e.Reply, &e.ScopeKey); err != nil {
			break
		}
		if p.LastError == "" && e.Error != "" {
			p.LastError = e.Error
		}
		p.Evaluations = append(p.Evaluations, e)
	}
	rows.Close()
	if err != nil {
		return p, err
	}
	if rows.Err() != nil {
		return p, rows.Err()
	}
	rows, err = s.Pool.Query(ctx, `SELECT revision_id FROM rsi_style_versions ORDER BY revision_id DESC LIMIT 20`)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return p, err
		}
		p.Revisions = append(p.Revisions, id)
	}
	if err = rows.Err(); err != nil {
		return p, err
	}
	p.Mood, p.FewShots, p.Expressions, p.Jargons, err = s.InspectHumanStyle(ctx)
	return p, err
}

// The settings row serializes style publications only; it is never read by the
// turn validity checks or used as a memory epoch.
func publishRSIStyle(ctx context.Context, tx pgx.Tx, actor, reason string) error {
	var before, id int64
	if err := tx.QueryRow(ctx, `SELECT coalesce(style_revision,0) FROM rsi_settings FOR UPDATE`).Scan(&before); err != nil {
		return err
	}
	rules, err := rsiRules(ctx, tx)
	if err != nil {
		return err
	}
	active := []rsi.Rule{}
	for _, r := range rules {
		if r.State == "active" {
			active = append(active, r)
		}
	}
	active = rsi.Top(active)
	keys := []string{}
	for _, r := range active {
		keys = append(keys, r.Key)
	}
	if _, err = tx.Exec(ctx, `UPDATE rsi_style_rules SET state='staged' WHERE state='active' AND NOT(lesson_key=ANY($1::text[]))`, keys); err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `INSERT INTO config_revisions(object_kind,object_key,previous_revision_id,actor_id,reason) VALUES('rsi','style_rules',nullif($1,0),$2,$3) RETURNING id`, before, actor, reason).Scan(&id)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(active)
	if _, err = tx.Exec(ctx, `INSERT INTO rsi_style_versions VALUES($1,$2)`, id, raw); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE rsi_settings SET style_revision=$1`, id); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,before_revision_id,after_revision_id,reason) VALUES($1,'publish','rsi','style_rules',nullif($2,0),$3,$4)`, actor, before, id, reason)
	return err
}

var ErrRSIRule = errors.New("RSI rule unavailable or insufficient support")

func (s *RSI) SetRule(ctx context.Context, key, state, actor string) error {
	if state != "active" && state != "disabled" {
		return ErrRSIRule
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT singleton FROM rsi_settings FOR UPDATE`); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE rsi_style_rules SET state=$2 WHERE lesson_key=$1 AND ($2='disabled' OR support>=2 AND body<>'')`, key, state)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrRSIRule
	}
	if err = publishRSIStyle(ctx, tx, actor, "manual "+state); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// PromoteRule lets an administrator directly promote a reviewed evaluation lesson
// into an active global style rule without waiting for a second failure sample.
func (s *RSI) PromoteRule(ctx context.Context, key, body, actor string) error {
	key = memory.Bound(strings.TrimSpace(key), 32)
	body = strings.TrimSpace(body)
	if key == "" || body == "" {
		return errors.New("改进点与建议内容不能为空")
	}
	raw, err := json.Marshal(rsi.StyleDraft{Body: body, Generic: true})
	if err != nil {
		return err
	}
	draft, err := rsi.ParseStyle(string(raw))
	if err != nil || !draft.Generic || draft.Body == "" {
		return errors.New("建议内容含敏感标识或格式无效，请脱敏后重试")
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT singleton FROM rsi_settings FOR UPDATE`); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO rsi_style_rules(lesson_key,body,state,support,last_hit,generalized_through)
 VALUES($1,$2,'active',2,0,0)
 ON CONFLICT(lesson_key) DO UPDATE SET
  body=EXCLUDED.body,
  state='active',
  support=GREATEST(rsi_style_rules.support,2),
  generalized_through=GREATEST(rsi_style_rules.generalized_through,rsi_style_rules.last_hit)`, key, draft.Body); err != nil {
		return err
	}
	if err = publishRSIStyle(ctx, tx, actor, "manual promote "+key); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (s *RSI) Rollback(ctx context.Context, id int64, actor string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT singleton FROM rsi_settings FOR UPDATE`); err != nil {
		return err
	}
	var rules []rsi.Rule
	if id != 0 {
		if err = tx.QueryRow(ctx, `SELECT rules FROM rsi_style_versions WHERE revision_id=$1`, id).Scan(&rules); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE rsi_style_rules SET state='disabled' WHERE state='active'`); err != nil {
		return err
	}
	for _, r := range rsi.Top(rules) {
		if _, err = tx.Exec(ctx, `UPDATE rsi_style_rules SET state='active' WHERE lesson_key=$1 AND support>=2`, r.Key); err != nil {
			return err
		}
	}
	if err = publishRSIStyle(ctx, tx, actor, "rollback "+strconv.FormatInt(id, 10)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type rsiSample struct {
	ID                         int64
	Event, Thread, Actor, Kind string
	Input                      rsi.Input
	Card                       rsi.Scorecard
	Err                        error
}
type rsiBatch struct {
	Fence   int64
	Samples []rsiSample
}

// feedbackSQL uses only events after actual confirmation in the same thread.
// Explicit controls and stored memory commands are objective signals, not a
// lexical blacklist that can block ordinary dialogue.
const feedbackSQL = `WITH feedback AS (SELECT d.id,e.id AS event_id,e.thread_id,e.actor_id,t.kind,d.confirmed_at,
 left(coalesce(cold.text_body,q.text_body,'主动私聊'),1200) AS question,left(coalesce(rc.segments,o.payload->'message')->0->'data'->>'text',1200) AS reply,
 CASE WHEN a.qq_proactive<>'' AND d.confirmed_at>$2::timestamptz-interval '2 hours' THEN 'neutral'
 WHEN EXISTS(SELECT FROM events f JOIN qq_messages fq ON fq.event_id=f.id
   WHERE f.thread_id=e.thread_id AND (t.kind='group' OR f.actor_id=e.actor_id) AND f.received_at>d.confirmed_at AND f.received_at<=d.confirmed_at+interval '30 minutes'
   AND EXISTS(SELECT FROM memory_feedback mf WHERE mf.event_id=f.id))
   OR (a.qq_proactive<>'' AND d.confirmed_at<=$2::timestamptz-interval '2 hours' AND NOT EXISTS(
     SELECT FROM events f WHERE f.thread_id=e.thread_id AND f.received_at>d.confirmed_at AND f.received_at<=d.confirmed_at+interval '2 hours'
     AND (t.kind='group' OR f.actor_id=e.actor_id))) THEN 'negative'
 WHEN EXISTS(SELECT FROM events f JOIN qq_messages fq ON fq.event_id=f.id JOIN message_anchors ma
   ON ma.source_id=f.source_id AND ma.thread_id=f.thread_id AND ma.platform_message_id=fq.reply_to_message_id
   WHERE ma.turn_id=tr.id AND f.received_at>d.confirmed_at AND f.received_at<=d.confirmed_at+CASE WHEN a.qq_proactive<>'' THEN interval '2 hours' ELSE interval '30 minutes' END)
   OR (SELECT count(DISTINCT ft.id) FROM turns ft JOIN events f ON f.id=ft.input_event_id JOIN qq_topic_members fm ON fm.event_id=f.id
     WHERE ft.thread_id=e.thread_id AND ft.status='completed' AND f.actor_id=e.actor_id AND fm.topic_id=tm.topic_id
     AND f.received_at>d.confirmed_at AND f.received_at<=d.confirmed_at+CASE WHEN a.qq_proactive<>'' THEN interval '2 hours' ELSE interval '30 minutes' END)>=2 THEN 'positive'
 ELSE 'neutral' END AS signal
 FROM rsi_deliveries d JOIN actions a ON a.id=d.action_id JOIN turns tr ON tr.id=a.turn_id
 JOIN outbox o ON o.action_id=a.id AND o.status='confirmed'
 JOIN events e ON e.id=tr.input_event_id LEFT JOIN qq_messages q ON q.event_id=e.id JOIN threads t ON t.id=e.thread_id
 LEFT JOIN qq_topic_members tm ON tm.event_id=e.id LEFT JOIN conversation_messages_cold cold ON cold.event_id=e.id
 LEFT JOIN conversation_replies_cold rc ON rc.action_id=a.id
 WHERE d.source_id=$1 AND NOT d.processed AND ($3::bool OR d.confirmed_at<=$2::timestamptz-interval '30 minutes')
 AND ($3::bool OR a.qq_proactive='' OR d.confirmed_at<=$2::timestamptz-interval '2 hours')
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
 AND NOT EXISTS(SELECT FROM qq_relations r WHERE r.source_id=e.source_id AND r.actor_id=e.actor_id AND r.score<0)
 AND NOT EXISTS(SELECT FROM qq_group_activity ga WHERE ga.thread_id=e.thread_id AND ga.score<0)
 ), ranked AS (SELECT *,row_number() OVER(PARTITION BY signal ORDER BY id) AS rank FROM feedback),
 picked AS (SELECT * FROM ranked WHERE reply IS NOT NULL AND reply<>''
 ORDER BY CASE signal WHEN 'negative' THEN 0 WHEN 'positive' THEN 1 ELSE 2 END,confirmed_at DESC,id DESC LIMIT $4)
 SELECT id,event_id::text,thread_id::text,actor_id,kind,question,reply,signal FROM picked`

func (s *RSI) criticTimeout() time.Duration {
	if s != nil && s.Defaults.CriticTimeoutSeconds > 0 {
		return max(20*time.Second, time.Duration(s.Defaults.CriticTimeoutSeconds)*time.Second)
	}
	return 45 * time.Second
}

func (s *RSI) claim(ctx context.Context, source string, now time.Time, manual ...bool) (rsiBatch, error) {
	var b rsiBatch
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return b, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO rsi_watermarks(source_id) VALUES($1) ON CONFLICT DO NOTHING`, source); err != nil {
		return b, err
	}
	var used, neutrals int
	day := now.In(time.FixedZone("CST", 8*3600)).Format("2006-01-02")
	err = tx.QueryRow(ctx, `SELECT CASE WHEN night=$2::date THEN used ELSE 0 END,CASE WHEN night=$2::date THEN neutral_used ELSE 0 END,fence+1
 FROM rsi_watermarks WHERE source_id=$1 AND (lease_until IS NULL OR lease_until<=clock_timestamp()) FOR UPDATE SKIP LOCKED`, source, day).Scan(&used, &neutrals, &b.Fence)
	if errors.Is(err, pgx.ErrNoRows) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	isManual := len(manual) > 0 && manual[0]
	limit := 3
	if !isManual {
		// Reserve 2 slots of the 20-call DB budget for generalize() during automated nightly runs.
		if used >= 18 {
			return b, nil
		}
		limit = min(3, 18-used)
	}
	rows, err := tx.Query(ctx, feedbackSQL, source, now, isManual, limit)
	if err != nil {
		return b, err
	}
	for rows.Next() {
		var x rsiSample
		var reply *string
		if err = rows.Scan(&x.ID, &x.Event, &x.Thread, &x.Actor, &x.Kind, &x.Input.Question, &reply, &x.Input.Signal); err != nil {
			break
		}
		if reply != nil {
			x.Input.Reply = *reply
		}
		b.Samples = append(b.Samples, x)
		if x.Input.Signal == "neutral" {
			neutrals++
		}
	}
	rows.Close()
	if err != nil {
		return b, err
	}
	if rows.Err() != nil {
		return b, rows.Err()
	}
	if len(b.Samples) == 0 {
		return b, nil
	}
	// Batch runs up to 3 samples concurrently, so outer lease/timeout only needs ~2x critic budget + buffer.
	leaseSecs := max(150.0, s.criticTimeout().Seconds()*2+90)
	if _, err = tx.Exec(ctx, `UPDATE rsi_watermarks SET night=$2::date,used=$3,neutral_used=$4,fence=$5,lease_until=clock_timestamp()+make_interval(secs=>$6) WHERE source_id=$1`, source, day, min(20, used+len(b.Samples)), min(20, neutrals), b.Fence, leaseSecs); err != nil {
		return b, err
	}
	return b, tx.Commit(ctx)
}
func (s *RSI) batchActive(ctx context.Context, source string, fence int64) bool {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM rsi_watermarks w JOIN sources s ON s.id=w.source_id WHERE w.source_id=$1 AND fence=$2 AND lease_until>clock_timestamp() AND s.enabled)`, source, fence).Scan(&ok)
	return err == nil && ok
}
func startRSIBatch(ctx context.Context, operation string, count int) (context.Context, oteltrace.Span) {
	if oteltrace.SpanContextFromContext(ctx).IsValid() {
		return telemetry.Start(ctx, operation, attribute.Int("items", count))
	}
	return telemetry.Root(ctx, "scheduler.rsi_night", "rsi", attribute.String("operation", operation), attribute.Int("items", count))
}

func (s *RSI) RunBatch(ctx context.Context, source string, now time.Time, ignoreWindow ...bool) (advanced bool, batchErr error) {
	if s == nil || s.Evaluate == nil || s.CheckModel == nil {
		return false, nil
	}
	settings, err := s.Settings(ctx)
	if err != nil || !settings.Enabled {
		return false, err
	}
	if _, ok := memory.NightWindow(now); !ok && !(len(ignoreWindow) > 0 && ignoreWindow[0]) {
		return false, nil
	}
	checkCtx, checkStop := context.WithTimeout(ctx, 10*time.Second)
	err = s.CheckModel(checkCtx)
	checkStop()
	if err != nil {
		return false, err
	}
	claimCtx, claimStop := context.WithTimeout(ctx, 10*time.Second)
	b, err := s.claim(claimCtx, source, now, len(ignoreWindow) > 0 && ignoreWindow[0])
	claimStop()
	if err != nil || len(b.Samples) == 0 {
		if err != nil {
			return false, err
		}
		genOK, genErr := s.generalize(ctx, source, now)
		mineOK, mineErr := s.MineHumanStyleBatch(ctx, source)
		if genErr != nil {
			return genOK || mineOK, genErr
		}
		return genOK || mineOK, mineErr
	}
	ctx, span := startRSIBatch(ctx, "rsi.evaluate", len(b.Samples))
	defer func() { telemetry.End(span, batchErr, "rsi_batch_failed") }()
	batchTimeout := s.criticTimeout()*2 + 45*time.Second
	work, stop := context.WithTimeout(ctx, batchTimeout)
	defer stop()
	active := func(c context.Context) bool { return s.batchActive(c, source, b.Fence) }
	// Preload each sample's dialogue context via short DB reads before concurrent critic calls.
	ready := make([]rsiSample, 0, len(b.Samples))
	for i := range b.Samples {
		if work.Err() != nil || !active(work) {
			break
		}
		x := b.Samples[i]
		if x.Input.Context, err = s.context(work, x.ID); err != nil {
			if work.Err() != nil {
				break
			}
			return false, err
		}
		ready = append(ready, x)
	}
	if len(ready) == 0 {
		if work.Err() != nil {
			return false, work.Err()
		}
		return false, context.Canceled
	}
	results := make([]rsiSample, len(ready))
	doneFlags := make([]bool, len(ready))
	sem := make(chan struct{}, min(3, len(ready)))
	var wg sync.WaitGroup
	for i := range ready {
		wg.Add(1)
		go func(idx int, x rsiSample) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-work.Done():
				return
			}
			if !active(work) {
				return
			}
			permitted := func(c context.Context) bool {
				if !active(c) {
					return false
				}
				var ok bool
				err := s.Pool.QueryRow(c, `SELECT NOT EXISTS(SELECT FROM memory_hidden_events WHERE event_id=$1)`, x.Event).Scan(&ok)
				return err == nil && ok
			}
			x.Card, x.Err = s.Evaluate(work, x.Event, x.Input, permitted)
			results[idx] = x
			doneFlags[idx] = true
		}(i, ready[i])
	}
	wg.Wait()
	evaluated := make([]rsiSample, 0, len(ready))
	for i := range results {
		if doneFlags[i] {
			evaluated = append(evaluated, results[i])
		}
	}
	if len(evaluated) == 0 {
		if work.Err() != nil {
			return false, work.Err()
		}
		return false, context.Canceled
	}
	db, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err = s.complete(db, source, rsiBatch{Fence: b.Fence, Samples: evaluated}); err != nil {
		return false, err
	}
	_, genErr := s.generalize(ctx, source, now)
	_, mineErr := s.MineHumanStyleBatch(ctx, source)
	if genErr != nil {
		return true, genErr
	}
	return true, mineErr
}
func (s *RSI) complete(ctx context.Context, source string, b rsiBatch) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var fence int64
	if err = tx.QueryRow(ctx, `SELECT fence FROM rsi_watermarks WHERE source_id=$1 AND lease_until>clock_timestamp() FOR UPDATE`, source).Scan(&fence); err != nil {
		return err
	}
	if fence != b.Fence {
		return context.Canceled
	}
	for _, x := range b.Samples {
		var raw []byte
		if x.Err == nil {
			raw, err = json.Marshal(x.Card)
			if err != nil {
				return err
			}
			if x.Card, err = rsi.Parse(string(raw)); err != nil {
				x.Err = err
				raw = nil
			}
		}
		tag, e := tx.Exec(ctx, `INSERT INTO rsi_evaluations(delivery_id,event_id,thread_id,signal,assessment,error_code) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, x.ID, x.Event, x.Thread, x.Input.Signal, raw, model.Code(x.Err))
		if e != nil {
			return e
		}
		if tag.RowsAffected() == 0 || x.Err != nil {
			continue
		}
		var visible bool
		if err = tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM memory_hidden_events WHERE event_id=$1)`, x.Event).Scan(&visible); err != nil {
			return err
		}
		if !visible {
			continue
		}
		stageFewShotFromEval(ctx, tx, source, x)
		if x.Card.Scope == "user_procedural" && x.Card.Verdict == "needs_improvement" {
			var ok bool
			// Lock only this subject. Recheck admission after acquiring it.
			if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,605))`, source+"/subject:"+x.Actor); err != nil {
				return err
			}
			err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM events e JOIN qq_messages q ON q.event_id=e.id WHERE e.id=$1 AND e.source_id=$2 AND `+eligibleMemoryEvent+` AND q.sender_is_friend AND NOT q.anonymous AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
       AND NOT EXISTS(SELECT FROM memory_suppressions ms WHERE ms.source_id=e.source_id AND ms.thread_id=e.thread_id AND ms.subject=e.actor_id AND ms.fact_key=$3 AND ms.restriction='forget')
       )`, x.Event, source, "相处习惯·"+x.Card.LessonKey).Scan(&ok)
			if err != nil {
				return err
			}
			if ok {
				visibility := "PRIVATE"
				if x.Kind == "group" {
					visibility = "GROUP_ONLY"
				}
				n := memory.Note{Key: "相处习惯·" + x.Card.LessonKey, Body: x.Card.LessonBody, Format: "simple_note", Kind: "procedural"}
				if _, err = tx.Exec(ctx, `UPDATE user_memories SET active=false,valid_to=now() WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND fact_key=$4 AND visibility=$5 AND active AND body<>$6`, source, x.Thread, x.Actor, n.Key, visibility, n.Body); err != nil {
					return err
				}
				if err = insertNote(ctx, tx, AccessScope{Source: source, Thread: x.Thread, Actor: x.Actor, Kind: x.Kind}, visibility, n, x.Event); err != nil {
					return err
				}
			}
		}
		if x.Card.Scope == "global_style" && x.Card.Verdict == "needs_improvement" {
			// Keep per-event observations separate from the public rule body.
			// Only the independent multi-sample synthesis may publish global prose.
			if _, err = tx.Exec(ctx, `INSERT INTO rsi_style_rules(lesson_key,body) VALUES($1,'') ON CONFLICT DO NOTHING`, x.Card.LessonKey); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO rsi_rule_evidence(lesson_key,event_id,thread_id,lesson_body) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, x.Card.LessonKey, x.Event, x.Thread, x.Card.LessonBody); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `UPDATE rsi_style_rules SET support=(SELECT count(DISTINCT event_id) FROM rsi_rule_evidence WHERE lesson_key=$1),last_hit=greatest(last_hit,$2) WHERE lesson_key=$1`, x.Card.LessonKey, x.ID); err != nil {
				return err
			}
		}
	}
	ids := make([]int64, 0, len(b.Samples))
	var through int64
	for _, x := range b.Samples {
		ids = append(ids, x.ID)
		through = max(through, x.ID)
	}
	if _, err = tx.Exec(ctx, `UPDATE rsi_deliveries SET processed=true WHERE source_id=$1 AND id=ANY($2::bigint[])`, source, ids); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE rsi_watermarks SET checked_through=greatest(checked_through,$2),lease_until=NULL WHERE source_id=$1`, source, through); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
