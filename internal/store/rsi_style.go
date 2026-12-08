package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/rsi"
)

// Generalization is its own critic request, outside transactions. Only style
// observations cross this boundary: no Q&A, actors, group IDs or persona data.
// It consumes the same nightly attempt budget as sample evaluation.
func (s *RSI) generalize(ctx context.Context, source string, now time.Time) (bool, error) {
	if s.Generalize == nil {
		return false, nil
	}
	genTimeout := s.criticTimeout() + 20*time.Second
	work, stop := context.WithTimeout(ctx, genTimeout)
	defer stop()
	tx, err := s.Pool.Begin(work)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(work)
	var fence, through int64
	var key string
	err = tx.QueryRow(work, `SELECT r.lesson_key,r.last_hit FROM rsi_style_rules r WHERE r.support>=2 AND r.last_hit>r.generalized_through AND r.state<>'disabled'
 AND (SELECT count(*) FROM rsi_rule_evidence ev WHERE ev.lesson_key=r.lesson_key AND ev.lesson_body<>'' AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=ev.event_id))>=2
 AND EXISTS(SELECT FROM rsi_rule_evidence ev JOIN events e ON e.id=ev.event_id WHERE ev.lesson_key=r.lesson_key AND e.source_id=$1)
 ORDER BY r.last_hit LIMIT 1`, source).Scan(&key, &through)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	leaseSecs := genTimeout.Seconds() + 30
	err = tx.QueryRow(work, `UPDATE rsi_watermarks SET used=CASE WHEN night=$2::date THEN used+1 ELSE 1 END,
 neutral_used=CASE WHEN night=$2::date THEN neutral_used ELSE 0 END,night=$2::date,fence=fence+1,lease_until=clock_timestamp()+make_interval(secs=>$3)
 WHERE source_id=$1 AND (night<>$2::date OR used<20) AND (lease_until IS NULL OR lease_until<=clock_timestamp()) RETURNING fence`, source, now.In(time.FixedZone("CST", 8*3600)).Format("2006-01-02"), leaseSecs).Scan(&fence)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var lessons, names []string
	err = tx.QueryRow(work, `SELECT array_agg(lesson_body),array_agg(sender_name) FROM (
 SELECT ev.lesson_body,coalesce(q.sender_name,'') AS sender_name FROM rsi_rule_evidence ev JOIN events origin ON origin.id=ev.event_id LEFT JOIN qq_messages q ON q.event_id=ev.event_id
 WHERE ev.lesson_key=$1 AND ev.lesson_body<>'' AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=ev.event_id)
 ORDER BY origin.received_at DESC,ev.event_id LIMIT 12) observations`, key).Scan(&lessons, &names)
	if err != nil {
		return false, err
	}
	if err = tx.Commit(work); err != nil {
		return false, err
	}
	active := func(c context.Context) bool { return s.batchActive(c, source, fence) }
	draft, callErr := s.Generalize(work, rsi.StyleInput{Key: key, Lessons: lessons}, active)
	// Match only identities carried by these source records, never a daily-word
	// blacklist. A rejected projection leaves the private evaluations intact.
	for _, name := range names {
		if utf8.RuneCountInString(name) >= 2 && strings.Contains(draft.Body, name) {
			draft.Generic = false
		}
	}
	db, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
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
	if callErr == nil {
		raw, err := json.Marshal(draft)
		if err != nil {
			callErr = err
		} else {
			draft, callErr = rsi.ParseStyle(string(raw))
		}
	}
	if callErr == nil {
		var auto bool
		if err = tx.QueryRow(db, `SELECT coalesce(auto_apply_global,$1) FROM rsi_settings FOR UPDATE`, s.Defaults.AutoApplyGlobal).Scan(&auto); err != nil {
			return false, err
		}
		body := ""
		if draft.Generic {
			body = draft.Body
		}
		var previousState, previousBody string
		var support int
		if err = tx.QueryRow(db, `SELECT state,body,support FROM rsi_style_rules WHERE lesson_key=$1 FOR UPDATE`, key).Scan(&previousState, &previousBody, &support); err != nil {
			return false, err
		}
		tag, e := tx.Exec(db, `UPDATE rsi_style_rules SET body=$2,generalized_through=$3,state=CASE WHEN $2='' THEN 'staged' WHEN $4 AND support>=3 THEN 'active' ELSE state END
    WHERE lesson_key=$1 AND last_hit=$3 AND generalized_through<$3 AND state<>'disabled'`, key, body, through, auto)
		if e != nil {
			return false, e
		}
		activated := auto && support >= 3 && body != "" && previousState != "active"
		if tag.RowsAffected() > 0 && (previousState == "active" && previousBody != body || activated) {
			if err = publishRSIStyle(db, tx, "scheduler:rsi", "generalized style observations"); err != nil {
				return false, err
			}
		}
	}
	if _, err = tx.Exec(db, `UPDATE rsi_watermarks SET lease_until=NULL WHERE source_id=$1 AND fence=$2`, source, fence); err != nil {
		return false, err
	}
	if err = tx.Commit(db); err != nil {
		return false, err
	}
	return true, callErr
}
