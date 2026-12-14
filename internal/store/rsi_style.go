package store

import (
	"context"
	"encoding/json"
	"errors"
	"lunarvow/internal/telemetry"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/rsi"
)

// Generalization is its own critic request, outside transactions. Only style
// observations cross this boundary: no Q&A, actors, group IDs or persona data.
// Up to 2 ready keys run concurrently under one watermark fence.
func (s *RSI) generalize(ctx context.Context, source string, now time.Time) (advanced bool, batchErr error) {
	if s.Generalize == nil {
		return false, nil
	}
	genTimeout := s.criticTimeout()*2 + 20*time.Second
	work, stop := context.WithTimeout(ctx, genTimeout)
	defer stop()
	tx, err := s.Pool.Begin(work)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(work)
	type candidate struct {
		key     string
		through int64
		lessons []string
		names   []string
		draft   rsi.StyleDraft
		err     error
	}
	day := now.In(time.FixedZone("CST", 8*3600)).Format("2006-01-02")
	var used int
	var fence int64
	err = tx.QueryRow(work, `SELECT CASE WHEN night=$2::date THEN used ELSE 0 END,fence+1
 FROM rsi_watermarks WHERE source_id=$1 AND (lease_until IS NULL OR lease_until<=clock_timestamp()) FOR UPDATE SKIP LOCKED`, source, day).Scan(&used, &fence)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	remaining := 20 - used
	if remaining <= 0 {
		return false, nil
	}
	rows, err := tx.Query(work, `SELECT r.lesson_key,r.last_hit FROM rsi_style_rules r WHERE r.support>=2 AND r.last_hit>r.generalized_through AND r.state<>'disabled'
 AND (SELECT count(*) FROM rsi_rule_evidence ev WHERE ev.lesson_key=r.lesson_key AND ev.lesson_body<>'' AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=ev.event_id))>=2
 AND EXISTS(SELECT FROM rsi_rule_evidence ev JOIN events e ON e.id=ev.event_id WHERE ev.lesson_key=r.lesson_key AND e.source_id=$1)
 ORDER BY r.last_hit LIMIT $2`, source, min(2, remaining))
	if err != nil {
		return false, err
	}
	var items []candidate
	for rows.Next() {
		var c candidate
		if err = rows.Scan(&c.key, &c.through); err != nil {
			rows.Close()
			return false, err
		}
		items = append(items, c)
	}
	rows.Close()
	if err = rows.Err(); err != nil || len(items) == 0 {
		return false, err
	}
	for i := range items {
		if err = tx.QueryRow(work, `SELECT array_agg(lesson_body),array_agg(sender_name) FROM (
 SELECT ev.lesson_body,coalesce(q.sender_name,'') AS sender_name FROM rsi_rule_evidence ev JOIN events origin ON origin.id=ev.event_id LEFT JOIN qq_messages q ON q.event_id=ev.event_id
 WHERE ev.lesson_key=$1 AND ev.lesson_body<>'' AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=ev.event_id)
 ORDER BY origin.received_at DESC,ev.event_id LIMIT 12) observations`, items[i].key).Scan(&items[i].lessons, &items[i].names); err != nil {
			return false, err
		}
	}
	leaseSecs := genTimeout.Seconds() + 30
	if _, err = tx.Exec(work, `UPDATE rsi_watermarks SET used=$3,
 neutral_used=CASE WHEN night=$2::date THEN neutral_used ELSE 0 END,night=$2::date,fence=$4,lease_until=clock_timestamp()+make_interval(secs=>$5)
 WHERE source_id=$1`, source, day, used+len(items), fence, leaseSecs); err != nil {
		return false, err
	}
	if err = tx.Commit(work); err != nil {
		return false, err
	}
	work, span := startRSIBatch(work, "rsi.generalize_style", len(items))
	defer func() { telemetry.End(span, batchErr, "rsi_generalization_failed") }()
	active := func(c context.Context) bool { return s.batchActive(c, source, fence) }
	var wg sync.WaitGroup
	for i := range items {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			draft, callErr := s.Generalize(work, rsi.StyleInput{Key: items[idx].key, Lessons: items[idx].lessons}, active)
			for _, name := range items[idx].names {
				if utf8.RuneCountInString(name) >= 2 && strings.Contains(draft.Body, name) {
					draft.Generic = false
				}
			}
			items[idx].draft, items[idx].err = draft, callErr
		}(i)
	}
	wg.Wait()
	db, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	tx, err = s.Pool.Begin(db)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(db)
	var current int64
	if err = tx.QueryRow(db, `SELECT fence FROM rsi_watermarks WHERE source_id=$1 FOR UPDATE`, source).Scan(&current); err != nil {
		return false, err
	}
	if current != fence {
		return false, context.Canceled
	}
	var auto bool
	if err = tx.QueryRow(db, `SELECT coalesce(auto_apply_global,$1) FROM rsi_settings FOR UPDATE`, s.Defaults.AutoApplyGlobal).Scan(&auto); err != nil {
		return false, err
	}
	var firstErr error
	publish := false
	for i := range items {
		c := &items[i]
		if c.err == nil {
			raw, err := json.Marshal(c.draft)
			if err != nil {
				c.err = err
			} else {
				c.draft, c.err = rsi.ParseStyle(string(raw))
			}
		}
		if c.err != nil {
			if firstErr == nil {
				firstErr = c.err
			}
			continue
		}
		body := ""
		if c.draft.Generic {
			body = c.draft.Body
		}
		var previousState, previousBody string
		var support int
		if err = tx.QueryRow(db, `SELECT state,body,support FROM rsi_style_rules WHERE lesson_key=$1 FOR UPDATE`, c.key).Scan(&previousState, &previousBody, &support); err != nil {
			return false, err
		}
		tag, e := tx.Exec(db, `UPDATE rsi_style_rules SET body=$2,generalized_through=$3,state=CASE WHEN $2='' THEN 'staged' WHEN $4 AND support>=3 THEN 'active' ELSE state END
    WHERE lesson_key=$1 AND last_hit=$3 AND generalized_through<$3 AND state<>'disabled'`, c.key, body, c.through, auto)
		if e != nil {
			return false, e
		}
		activated := auto && support >= 3 && body != "" && previousState != "active"
		if tag.RowsAffected() > 0 && (previousState == "active" && previousBody != body || activated) {
			publish = true
		}
	}
	if publish {
		if err = publishRSIStyle(db, tx, "scheduler:rsi", "generalized style observations"); err != nil {
			return false, err
		}
	}
	if _, err = tx.Exec(db, `UPDATE rsi_watermarks SET lease_until=NULL WHERE source_id=$1 AND fence=$2`, source, fence); err != nil {
		return false, err
	}
	if err = tx.Commit(db); err != nil {
		return false, err
	}
	return true, firstErr
}
