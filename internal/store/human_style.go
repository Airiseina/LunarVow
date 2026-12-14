package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"lunarvow/internal/telemetry"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
	"lunarvow/internal/prompt"
	"lunarvow/internal/rsi"
)

// --- Item 1: Few-shot real dialogue samples ---

type FewShotRecord struct {
	ID         int64     `json:"id"`
	ScopeKey   string    `json:"scope_key"`
	Scenario   string    `json:"scenario"`
	UserText   string    `json:"user_text"`
	BotReply   string    `json:"bot_reply"`
	SourceKind string    `json:"source_kind"`
	State      string    `json:"state"`
	Score      int       `json:"score"`
	UseCount   int       `json:"use_count"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// --- Item 2: Bot dynamic mood with exponential half-life decay ---

type MoodState struct {
	Label           string    `json:"label"`
	Valence         float64   `json:"valence"`
	Energy          float64   `json:"energy"`
	Snark           float64   `json:"snark"`
	Reason          string    `json:"reason"`
	HalfLifeMinutes int       `json:"half_life_minutes"`
	UpdatedAt       time.Time `json:"updated_at"`
	ReasonUpdatedAt time.Time `json:"reason_updated_at"`
}

// --- Item 3: Expression patterns ---

type ExpressionRecord struct {
	ID         int64     `json:"id"`
	ScopeKey   string    `json:"scope_key"`
	Situation  string    `json:"situation"`
	StyleNote  string    `json:"style_note"`
	Example    string    `json:"example"`
	Support    int       `json:"support"`
	State      string    `json:"state"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

// --- Item 4: Group jargon / slang dictionary ---

type JargonRecord struct {
	ID          int64     `json:"id"`
	ThreadID    string    `json:"thread_id"`
	Term        string    `json:"term"`
	Meaning     string    `json:"meaning"`
	UsageHint   string    `json:"usage_hint"`
	Occurrences int       `json:"occurrences"`
	State       string    `json:"state"`
	LastSeenAt  time.Time `json:"last_seen_at"`
}

func moodBaseline(now time.Time) (label string, valence, energy, snark float64) {
	h := now.In(beijing).Hour()
	switch {
	case h < 7:
		return "深夜犯困、懒得客套", 0.05, 0.30, 0.60
	case h < 11:
		return "刚醒有点慢热", 0.12, 0.42, 0.48
	case h < 14:
		return "午间松弛摸鱼", 0.20, 0.58, 0.48
	case h < 19:
		return "精神不错、带点吐槽欲", 0.25, 0.70, 0.52
	default:
		return "晚间松弛、嘴上不饶人", 0.18, 0.58, 0.58
	}
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// DecayMood applies pure-Go exponential half-life decay toward the Beijing circadian baseline.
func DecayMood(st MoodState, now time.Time) MoodState {
	baseLabel, baseVal, baseEnergy, baseSnark := moodBaseline(now)
	halfLife := st.HalfLifeMinutes
	if halfLife < 30 {
		halfLife = 180
	}
	if st.UpdatedAt.IsZero() {
		return MoodState{
			Label:           baseLabel,
			Valence:         baseVal,
			Energy:          baseEnergy,
			Snark:           baseSnark,
			HalfLifeMinutes: halfLife,
			UpdatedAt:       now,
		}
	}
	elapsed := now.Sub(st.UpdatedAt).Minutes()
	if elapsed < 0 {
		elapsed = 0
	}
	factor := math.Pow(0.5, elapsed/float64(halfLife))
	out := MoodState{
		Valence:         clampFloat(baseVal+(st.Valence-baseVal)*factor, -1, 1),
		Energy:          clampFloat(baseEnergy+(st.Energy-baseEnergy)*factor, 0, 1),
		Snark:           clampFloat(baseSnark+(st.Snark-baseSnark)*factor, 0, 1),
		HalfLifeMinutes: halfLife,
		UpdatedAt:       st.UpdatedAt,
		ReasonUpdatedAt: st.ReasonUpdatedAt,
	}
	reasonAt := st.ReasonUpdatedAt
	if reasonAt.IsZero() {
		reasonAt = st.UpdatedAt
	}
	reasonFactor := math.Pow(0.5, max(0, now.Sub(reasonAt).Minutes())/float64(halfLife))
	if reasonFactor >= 0.25 && strings.TrimSpace(st.Reason) != "" {
		out.ReasonUpdatedAt = reasonAt
		out.Reason = strings.TrimSpace(st.Reason)
	}
	if factor >= 0.35 && strings.TrimSpace(st.Label) != "" {
		out.Label = strings.TrimSpace(st.Label)
	} else {
		out.Label = describeMood(out.Valence, out.Energy, out.Snark, baseLabel)
	}
	return out
}

func describeMood(valence, energy, snark float64, fallback string) string {
	switch {
	case valence <= -0.35:
		return "有点无语、懒得哄人"
	case valence >= 0.55 && energy >= 0.65:
		return "心情挺好、挺爱接茬"
	case energy <= 0.35 && snark >= 0.55:
		return "有点犯困、嘴偏毒"
	case snark >= 0.68:
		return "吐槽欲偏高、爱损人"
	case energy <= 0.35:
		return "有点犯困、回话偏简短"
	default:
		return fallback
	}
}

// FormatMoodLine produces one compact status-bar line keeping the bot grounded in its own mood.
func FormatMoodLine(st MoodState, now time.Time, recentActivity string) string {
	cur := DecayMood(st, now)
	parts := []string{cur.Label}
	if cur.Reason != "" {
		parts = append(parts, cur.Reason)
	} else if act := strings.TrimSpace(recentActivity); act != "" {
		parts = append(parts, act)
	}
	parts = append(parts, "保持自己的情绪和节奏，别盲目代入对方情绪")
	return "此刻状态：" + strings.Join(parts, " · ")
}

func (s *QQStore) currentMoodLine(ctx context.Context, now time.Time) string {
	var st MoodState
	err := s.Pool.QueryRow(ctx, `SELECT label,valence,energy,snark,reason,half_life_minutes,updated_at,coalesce(reason_updated_at,updated_at) FROM bot_mood_state WHERE source_id=$1`, s.SourceID).
		Scan(&st.Label, &st.Valence, &st.Energy, &st.Snark, &st.Reason, &st.HalfLifeMinutes, &st.UpdatedAt, &st.ReasonUpdatedAt)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return FormatMoodLine(MoodState{}, now, "")
	}
	var recent string
	_ = s.Pool.QueryRow(ctx, `SELECT coalesce((SELECT '刚刷到点新鲜事' FROM bot_life_feeds WHERE source_id=$1 AND state='ready' AND summarized_at>=now()-interval '6 hours' LIMIT 1),'')`, s.SourceID).Scan(&recent)
	return FormatMoodLine(st, now, recent)
}

// NudgeMood gently shifts the bot's persisted mood after real social/life events.
func (s *QQStore) NudgeMood(ctx context.Context, dValence, dEnergy, dSnark float64, reason string) {
	if s == nil || s.Pool == nil || s.SourceID == "" {
		return
	}
	now := time.Now()
	var st MoodState
	err := s.Pool.QueryRow(ctx, `SELECT label,valence,energy,snark,reason,half_life_minutes,updated_at,coalesce(reason_updated_at,updated_at) FROM bot_mood_state WHERE source_id=$1`, s.SourceID).
		Scan(&st.Label, &st.Valence, &st.Energy, &st.Snark, &st.Reason, &st.HalfLifeMinutes, &st.UpdatedAt, &st.ReasonUpdatedAt)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return
	}
	cur := DecayMood(st, now)
	cur.Valence = clampFloat(cur.Valence+dValence, -1, 1)
	cur.Energy = clampFloat(cur.Energy+dEnergy, 0, 1)
	cur.Snark = clampFloat(cur.Snark+dSnark, 0, 1)
	baseLabel, _, _, _ := moodBaseline(now)
	cur.Label = describeMood(cur.Valence, cur.Energy, cur.Snark, baseLabel)
	if r := strings.TrimSpace(reason); r != "" {
		cur.Reason = memory.Bound(r, 60)
		cur.ReasonUpdatedAt = now
	}
	if cur.HalfLifeMinutes < 30 {
		cur.HalfLifeMinutes = 180
	}
	_, _ = s.Pool.Exec(ctx, `INSERT INTO bot_mood_state(source_id,label,valence,energy,snark,reason,half_life_minutes,updated_at,reason_updated_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,now(),$8)
 ON CONFLICT(source_id) DO UPDATE SET label=EXCLUDED.label,valence=EXCLUDED.valence,energy=EXCLUDED.energy,snark=EXCLUDED.snark,reason=EXCLUDED.reason,half_life_minutes=EXCLUDED.half_life_minutes,updated_at=now(),reason_updated_at=EXCLUDED.reason_updated_at`,
		s.SourceID, cur.Label, cur.Valence, cur.Energy, cur.Snark, cur.Reason, cur.HalfLifeMinutes, nullableMoodReasonTime(cur))
}

// --- Chat context loaders for Few-shot, Expressions, and Jargon ---

func overlapScore(queryTerms map[string]bool, text string) int {
	if len(queryTerms) == 0 || text == "" {
		return 0
	}
	hits := 0
	for term := range memory.TopicTerms(text) {
		if queryTerms[term] {
			hits++
		}
	}
	return hits
}

func audienceScopeKey(isGroup bool, thread string) string {
	if strings.TrimSpace(thread) == "" {
		return "global"
	}
	if isGroup {
		return "group:" + thread
	}
	return "dm:" + thread
}

func (s *QQStore) loadFewShotContext(ctx context.Context, isGroup bool, thread, query string) string {
	localScope := audienceScopeKey(isGroup, thread)
	rows, err := s.Pool.Query(ctx, `SELECT id,scope_key,scenario,user_text,bot_reply,score
 FROM bot_few_shot_samples WHERE source_id=$1 AND state='active' AND scope_key IN ('global',$2)
   AND (source_event_id IS NULL OR NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=source_event_id))
 ORDER BY CASE WHEN scope_key=$2 THEN 0 ELSE 1 END,score DESC,id DESC LIMIT 24`, s.SourceID, localScope)
	if err != nil {
		return fewShotContext(nil, localScope, query)
	}
	defer rows.Close()
	var all []FewShotRecord
	for rows.Next() {
		var c FewShotRecord
		if err := rows.Scan(&c.ID, &c.ScopeKey, &c.Scenario, &c.UserText, &c.BotReply, &c.Score); err != nil {
			break
		}
		all = append(all, c)
	}
	return fewShotContext(all, localScope, query)
}

const styleContextLimit = 2

func fewShotContext(all []FewShotRecord, localScope, query string) string {
	if len(all) == 0 {
		return prompt.FormatFewShot(prompt.DefaultFewShotSamples[:min(styleContextLimit, len(prompt.DefaultFewShotSamples))])
	}
	qTerms := memory.TopicTerms(query)
	priority := func(c FewShotRecord) int {
		p := c.Score*2 + overlapScore(qTerms, c.Scenario+" "+c.UserText)*4
		if c.ScopeKey == localScope && localScope != "global" {
			p += 3
		}
		return p
	}
	sort.SliceStable(all, func(i, j int) bool { return priority(all[i]) > priority(all[j]) })
	selected := make([]prompt.FewShotSample, 0, min(styleContextLimit, len(all)))
	for _, c := range all[:min(styleContextLimit, len(all))] {
		selected = append(selected, prompt.FewShotSample{Scenario: c.Scenario, UserText: c.UserText, BotReply: c.BotReply})
	}
	return prompt.FormatFewShot(selected)
}

func (s *QQStore) loadExpressionsContext(ctx context.Context, isGroup bool, thread, query string) string {
	localScope := audienceScopeKey(isGroup, thread)
	rows, err := s.Pool.Query(ctx, `SELECT scope_key,situation,style_note,example,support
 FROM bot_expression_patterns WHERE source_id=$1 AND state='active' AND scope_key IN ('global',$2)
 ORDER BY CASE WHEN scope_key=$2 THEN 0 ELSE 1 END,support DESC,last_seen_at DESC LIMIT 20`, s.SourceID, localScope)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var records []ExpressionRecord
	for rows.Next() {
		var r ExpressionRecord
		if err := rows.Scan(&r.ScopeKey, &r.Situation, &r.StyleNote, &r.Example, &r.Support); err != nil {
			break
		}
		records = append(records, r)
	}
	return expressionsContext(records, localScope, query)
}

func expressionsContext(records []ExpressionRecord, localScope, query string) string {
	type cand struct {
		hint               prompt.ExpressionHint
		priority           int
		relevance, support int
	}
	var all []cand
	qTerms := memory.TopicTerms(query)
	for _, r := range records {
		h := prompt.ExpressionHint{Situation: r.Situation, StyleNote: r.StyleNote, Example: r.Example}
		relevance := overlapScore(qTerms, h.Situation+" "+h.StyleNote)
		p := min(r.Support, 10)
		if r.ScopeKey == localScope && localScope != "global" {
			p += 3
		}
		p += relevance * 4
		all = append(all, cand{hint: h, priority: p, relevance: relevance, support: r.Support})
	}
	if len(all) == 0 {
		return ""
	}
	sort.SliceStable(all, func(i, j int) bool {
		if (all[i].relevance > 0) != (all[j].relevance > 0) {
			return all[i].relevance > 0
		}
		return all[i].priority > all[j].priority
	})
	selected := make([]prompt.ExpressionHint, 0, min(styleContextLimit, len(all)))
	for _, c := range all[:min(styleContextLimit, len(all))] {
		// A single weak, unrelated habit is plenty; matched habits come first.
		if len(selected) > 0 && c.relevance == 0 && c.support < 3 {
			continue
		}
		selected = append(selected, c.hint)
	}
	return prompt.FormatExpressions(selected)
}

func (s *QQStore) matchJargonContext(ctx context.Context, thread string, recentTexts []string) string {
	combined := strings.ToLower(strings.Join(recentTexts, "\n"))
	if strings.TrimSpace(combined) == "" {
		return ""
	}
	rows, err := s.Pool.Query(ctx, `SELECT term,meaning,usage_hint
 FROM qq_group_jargon WHERE source_id=$1 AND state='active' AND (thread_id IS NULL OR thread_id=$2::uuid)
 ORDER BY CASE WHEN thread_id=$2::uuid THEN 0 ELSE 1 END,occurrences DESC,id DESC LIMIT 64`, s.SourceID, emptyUUID(thread))
	if err != nil {
		return ""
	}
	defer rows.Close()
	var matched []prompt.JargonHint
	for rows.Next() {
		var h prompt.JargonHint
		if err := rows.Scan(&h.Term, &h.Meaning, &h.UsageHint); err != nil {
			break
		}
		if t := strings.ToLower(strings.TrimSpace(h.Term)); t != "" && strings.Contains(combined, t) {
			matched = append(matched, h)
			if len(matched) >= 5 {
				break
			}
		}
	}
	return prompt.FormatJargon(matched)
}

// --- Auto-harvesting good concise replies into staged Few-shot candidates ---

func stageFewShotFromEval(ctx context.Context, tx pgx.Tx, source string, x rsiSample) {
	if x.Err != nil || x.Card.Verdict != "good" || x.Card.Naturalness < 4 || x.Card.Rhythm < 4 {
		return
	}
	u, r, err := rsi.SanitizeFewShotPair(x.Input.Question, x.Input.Reply)
	if err != nil {
		return
	}
	// Keep DM harvested samples strictly scoped to that DM thread (never leak DM prose into group chats)
	// and retain source_event_id so hiding/forgetting the source event immediately retracts the sample.
	scope := audienceScopeKey(x.Kind == "group", x.Thread)
	_, _ = tx.Exec(ctx, `INSERT INTO bot_few_shot_samples(source_id,scope_key,scenario,user_text,bot_reply,source_kind,source_event_id,state,score)
 VALUES($1,$2,'高分自然回复',$3,$4,'harvested',NULLIF($5,'')::uuid,'staged',$6) ON CONFLICT DO NOTHING`,
		source, scope, u, r, x.Event, min(5, max(4, (x.Card.Naturalness+x.Card.Rhythm)/2)))
}

// --- Offline Style & Jargon Mining (runs concurrently outside DB transaction) ---

func (s *RSI) MineHumanStyleBatch(ctx context.Context, source string, now time.Time) (advanced bool, batchErr error) {
	if s == nil || s.MineStyle == nil {
		return false, nil
	}
	settings, err := s.Settings(ctx)
	if err != nil || !settings.Enabled {
		return false, err
	}
	mineTimeout := s.criticTimeout()*2 + 20*time.Second
	work, stop := context.WithTimeout(ctx, mineTimeout)
	defer stop()

	// Atomically claim up to 2 eligible high-affinity threads with a per-thread mining lease
	// so concurrent nightly & manual triggers never double-process or double-count support.
	type threadBucket struct {
		threadID  string
		kind      string
		baseOrder int64
		snippets  []string
		maxOrder  int64
	}
	leaseSecs := mineTimeout.Seconds() + 30
	claimTx, err := s.Pool.Begin(work)
	if err != nil {
		return false, err
	}
	defer claimTx.Rollback(work)
	rows, err := claimTx.Query(work, `WITH pick AS (
 SELECT t.id FROM threads t
 WHERE t.kind IN ('dm','group')
   AND (t.style_mine_lease_until IS NULL OR t.style_mine_lease_until<=clock_timestamp())
   AND ((t.kind='group' AND EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=t.id AND g.score>=60))
     OR (t.kind='dm' AND EXISTS(SELECT FROM qq_relations r WHERE r.source_id=$1 AND r.actor_id=t.owner_id AND r.score>=60)))
   AND (SELECT count(*) FROM events e JOIN qq_messages q ON q.event_id=e.id
        WHERE e.source_id=$1 AND e.thread_id=t.id AND e.memory_order>t.style_mined_order
          AND NOT q.anonymous AND q.text_body<>'' AND left(btrim(q.text_body),1)<>'/'
          AND char_length(btrim(q.text_body))>=2
          AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id))>=6
 ORDER BY t.style_mined_order ASC,t.id ASC LIMIT 2 FOR UPDATE OF t SKIP LOCKED
)
UPDATE threads t SET style_mine_lease_until=clock_timestamp()+make_interval(secs=>$2)
FROM pick p WHERE t.id=p.id
RETURNING t.id::text,t.kind,t.style_mined_order`, source, leaseSecs)
	if err != nil {
		return false, err
	}
	var targets []*threadBucket
	for rows.Next() {
		b := &threadBucket{}
		if err = rows.Scan(&b.threadID, &b.kind, &b.baseOrder); err != nil {
			rows.Close()
			return false, err
		}
		targets = append(targets, b)
	}
	rows.Close()
	if err = rows.Err(); err != nil || len(targets) == 0 {
		return false, err
	}
	if err = claimTx.Commit(work); err != nil {
		return false, err
	}
	work, span := startRSIBatch(work, "rsi.mine_human_style", len(targets))
	defer func() { telemetry.End(span, batchErr, "rsi_mining_failed") }()
	releaseLeases := func(ids []string) {
		if len(ids) == 0 {
			return
		}
		rel, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_, _ = s.Pool.Exec(rel, `UPDATE threads SET style_mine_lease_until=NULL WHERE id=ANY($1::uuid[])`, ids)
	}
	claimedIDs := make([]string, len(targets))
	for i, b := range targets {
		claimedIDs[i] = b.threadID
	}
	released := false
	defer func() {
		if !released {
			releaseLeases(claimedIDs)
		}
	}()

	for _, b := range targets {
		// Use the exact same eligibility filter as the selection query so noisy 1-char / slash messages never stall mining.
		msgRows, e := s.Pool.Query(work, `SELECT e.memory_order,q.text_body
 FROM events e JOIN qq_messages q ON q.event_id=e.id
 WHERE e.source_id=$1 AND e.thread_id=$2::uuid AND e.memory_order>$3
   AND NOT q.anonymous AND q.text_body<>'' AND left(btrim(q.text_body),1)<>'/'
   AND char_length(btrim(q.text_body))>=2
   AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
 ORDER BY e.memory_order ASC LIMIT 20`, source, b.threadID, b.baseOrder)
		if e != nil {
			return false, e
		}
		for msgRows.Next() {
			var order int64
			var body string
			if err = msgRows.Scan(&order, &body); err != nil {
				msgRows.Close()
				return false, err
			}
			if order > b.maxOrder {
				b.maxOrder = order
			}
			clean := strings.TrimSpace(body)
			if utf8.RuneCountInString(clean) >= 2 && !strings.HasPrefix(clean, "/") {
				b.snippets = append(b.snippets, memory.Bound(clean, 140))
			}
		}
		msgRows.Close()
		if err = msgRows.Err(); err != nil {
			return false, err
		}
	}

	type mineOut struct {
		bucket *threadBucket
		res    rsi.HumanStyleResult
		err    error
	}
	outs := make([]mineOut, len(targets))
	var wg sync.WaitGroup
	for i, b := range targets {
		if len(b.snippets) < 6 {
			continue
		}
		wg.Add(1)
		go func(idx int, bucket *threadBucket) {
			defer wg.Done()
			scope := "dm"
			if bucket.kind == "group" {
				scope = "group"
			}
			res, callErr := s.MineStyle(work, rsi.HumanStyleInput{Scope: scope, Snippets: bucket.snippets}, nil)
			outs[idx] = mineOut{bucket: bucket, res: res, err: callErr}
		}(i, b)
	}
	wg.Wait()

	db, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	tx, err := s.Pool.Begin(db)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(db)
	autoApply := settings.AutoApplyGlobal
	anySuccess := false
	for _, out := range outs {
		if out.bucket == nil {
			continue
		}
		if out.err != nil {
			slog.WarnContext(ctx, "表达习惯与黑话挖掘失败", "thread", out.bucket.threadID, "reason", out.err.Error())
			continue
		}
		// Compare-and-swap on style_mined_order guarantees each batch of messages is counted at most once.
		tag, e := tx.Exec(db, `UPDATE threads SET style_mined_order=GREATEST(style_mined_order,$2),style_mine_lease_until=NULL
 WHERE id=$1::uuid AND style_mined_order=$3`, out.bucket.threadID, out.bucket.maxOrder, out.bucket.baseOrder)
		if e != nil {
			return false, e
		}
		if tag.RowsAffected() == 0 {
			continue
		}
		anySuccess = true
		scopeKey := audienceScopeKey(out.bucket.kind == "group", out.bucket.threadID)
		for _, e := range out.res.Expressions {
			_, _ = tx.Exec(db, `INSERT INTO bot_expression_patterns(source_id,scope_key,situation,style_note,example,support,state,last_seen_at)
 VALUES($1,$2,$3,$4,$5,1,'staged',now())
 ON CONFLICT(source_id,scope_key,situation) DO UPDATE SET
  style_note=EXCLUDED.style_note,
  example=CASE WHEN EXCLUDED.example<>'' THEN EXCLUDED.example ELSE bot_expression_patterns.example END,
  support=bot_expression_patterns.support+1,
  state=CASE WHEN bot_expression_patterns.state='staged' AND $6 AND bot_expression_patterns.support+1>=2 THEN 'active' ELSE bot_expression_patterns.state END,
  last_seen_at=now()`,
				source, scopeKey, e.Situation, e.StyleNote, e.Example, autoApply)
		}
		// Always bind mined jargon to its source thread (both group and DM) so DM slang never leaks globally.
		for _, j := range out.res.Jargons {
			_, _ = tx.Exec(db, `INSERT INTO qq_group_jargon(source_id,thread_id,term,meaning,usage_hint,occurrences,state,last_seen_at)
 VALUES($1,$2::uuid,$3,$4,$5,1,'staged',now())
 ON CONFLICT(source_id, coalesce(thread_id,'00000000-0000-0000-0000-000000000000'::uuid), lower(term)) DO UPDATE SET
  meaning=EXCLUDED.meaning,
  usage_hint=CASE WHEN EXCLUDED.usage_hint<>'' THEN EXCLUDED.usage_hint ELSE qq_group_jargon.usage_hint END,
  occurrences=qq_group_jargon.occurrences+1,
  last_seen_at=now()`,
				source, out.bucket.threadID, j.Term, j.Meaning, j.UsageHint)
		}
	}
	if _, err = tx.Exec(db, `UPDATE threads SET style_mine_lease_until=NULL WHERE id=ANY($1::uuid[])`, claimedIDs); err != nil {
		return false, err
	}
	if err = tx.Commit(db); err != nil {
		return false, err
	}
	released = true
	return anySuccess, nil
}

// --- Admin CRUD methods on *RSI for Web UI (/rsi) ---

func (s *RSI) primarySource(ctx context.Context) (string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `SELECT id::text FROM sources WHERE enabled ORDER BY created_at LIMIT 1`).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = s.Pool.QueryRow(ctx, `SELECT id::text FROM sources ORDER BY created_at LIMIT 1`).Scan(&id)
	}
	return id, err
}

func (s *RSI) InspectHumanStyle(ctx context.Context) (MoodState, []FewShotRecord, []ExpressionRecord, []JargonRecord, error) {
	src, err := s.primarySource(ctx)
	if err != nil {
		return DecayMood(MoodState{}, time.Now()), []FewShotRecord{}, []ExpressionRecord{}, []JargonRecord{}, nil
	}
	now := time.Now()
	var mood MoodState
	if e := s.Pool.QueryRow(ctx, `SELECT label,valence,energy,snark,reason,half_life_minutes,updated_at,coalesce(reason_updated_at,updated_at) FROM bot_mood_state WHERE source_id=$1`, src).
		Scan(&mood.Label, &mood.Valence, &mood.Energy, &mood.Snark, &mood.Reason, &mood.HalfLifeMinutes, &mood.UpdatedAt, &mood.ReasonUpdatedAt); e != nil {
		mood = DecayMood(MoodState{}, now)
	} else {
		mood = DecayMood(mood, now)
	}

	fewShots := []FewShotRecord{}
	if rows, e := s.Pool.Query(ctx, `SELECT id,scope_key,scenario,user_text,bot_reply,source_kind,state,score,use_count,updated_at
 FROM bot_few_shot_samples WHERE source_id=$1
   AND (source_event_id IS NULL OR NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=source_event_id))
 ORDER BY CASE state WHEN 'staged' THEN 0 WHEN 'active' THEN 1 ELSE 2 END,score DESC,id DESC LIMIT 50`, src); e == nil {
		for rows.Next() {
			var r FewShotRecord
			if rows.Scan(&r.ID, &r.ScopeKey, &r.Scenario, &r.UserText, &r.BotReply, &r.SourceKind, &r.State, &r.Score, &r.UseCount, &r.UpdatedAt) == nil {
				fewShots = append(fewShots, r)
			}
		}
		rows.Close()
	}

	expressions := []ExpressionRecord{}
	if rows, e := s.Pool.Query(ctx, `SELECT id,scope_key,situation,style_note,example,support,state,last_seen_at
 FROM bot_expression_patterns WHERE source_id=$1 ORDER BY CASE state WHEN 'staged' THEN 0 WHEN 'active' THEN 1 ELSE 2 END,support DESC,id DESC LIMIT 50`, src); e == nil {
		for rows.Next() {
			var r ExpressionRecord
			if rows.Scan(&r.ID, &r.ScopeKey, &r.Situation, &r.StyleNote, &r.Example, &r.Support, &r.State, &r.LastSeenAt) == nil {
				expressions = append(expressions, r)
			}
		}
		rows.Close()
	}

	jargons := []JargonRecord{}
	if rows, e := s.Pool.Query(ctx, `SELECT id,coalesce(thread_id::text,''),term,meaning,usage_hint,occurrences,state,last_seen_at
 FROM qq_group_jargon WHERE source_id=$1 ORDER BY CASE state WHEN 'staged' THEN 0 WHEN 'active' THEN 1 ELSE 2 END,occurrences DESC,id DESC LIMIT 50`, src); e == nil {
		for rows.Next() {
			var r JargonRecord
			if rows.Scan(&r.ID, &r.ThreadID, &r.Term, &r.Meaning, &r.UsageHint, &r.Occurrences, &r.State, &r.LastSeenAt) == nil {
				jargons = append(jargons, r)
			}
		}
		rows.Close()
	}
	return mood, fewShots, expressions, jargons, nil
}

func (s *RSI) UpsertFewShot(ctx context.Context, id int64, scenario, userText, botReply, scopeKey, sourceEventID string, score int, actor string) error {
	src, err := s.primarySource(ctx)
	if err != nil {
		return err
	}
	userText = memory.Bound(strings.TrimSpace(userText), 120)
	botReply = memory.Bound(strings.TrimSpace(botReply), 120)
	scenario = memory.Bound(strings.TrimSpace(scenario), 40)
	if userText == "" || botReply == "" {
		return errors.New("对话示例不能为空")
	}
	if strings.TrimSpace(scopeKey) == "" {
		scopeKey = "global"
	}
	if score < 1 || score > 5 {
		score = 5
	}
	if id > 0 {
		_, err = s.Pool.Exec(ctx, `UPDATE bot_few_shot_samples SET scope_key=$2,scenario=$3,user_text=$4,bot_reply=$5,score=$6,updated_at=now() WHERE id=$1`,
			id, scopeKey, scenario, userText, botReply, score)
	} else {
		_, err = s.Pool.Exec(ctx, `INSERT INTO bot_few_shot_samples(source_id,scope_key,scenario,user_text,bot_reply,source_kind,source_event_id,state,score,updated_at)
 VALUES($1,$2,$3,$4,$5,'manual',NULLIF($6,'')::uuid,'active',$7,now())
 ON CONFLICT(source_id,scope_key,user_text,bot_reply) DO UPDATE SET scenario=EXCLUDED.scenario,source_event_id=coalesce(EXCLUDED.source_event_id,bot_few_shot_samples.source_event_id),state='active',score=EXCLUDED.score,updated_at=now()`,
			src, scopeKey, scenario, userText, botReply, strings.TrimSpace(sourceEventID), score)
	}
	if err == nil {
		_, _ = s.Pool.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason) VALUES($1,'upsert','few_shot',$2,'admin curated few-shot')`, actor, scenario)
	}
	return err
}

func (s *RSI) SetFewShotState(ctx context.Context, id int64, state, actor string) error {
	if state == "delete" {
		_, err := s.Pool.Exec(ctx, `DELETE FROM bot_few_shot_samples WHERE id=$1`, id)
		return err
	}
	if state != "active" && state != "disabled" && state != "staged" {
		return errors.New("无效状态")
	}
	_, err := s.Pool.Exec(ctx, `UPDATE bot_few_shot_samples SET state=$2,updated_at=now() WHERE id=$1`, id, state)
	if err == nil {
		_, _ = s.Pool.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason) VALUES($1,$2,'few_shot',$3,'admin review')`, actor, state, fmt.Sprint(id))
	}
	return err
}

func (s *RSI) SetMood(ctx context.Context, label, reason string, valence, energy, snark float64, halfLife int, actor string) error {
	src, err := s.primarySource(ctx)
	if err != nil {
		return err
	}
	if halfLife < 30 || halfLife > 1440 {
		halfLife = 180
	}
	valence = clampFloat(valence, -1, 1)
	energy = clampFloat(energy, 0, 1)
	snark = clampFloat(snark, 0, 1)
	label = memory.Bound(strings.TrimSpace(label), 40)
	if label == "" {
		base, _, _, _ := moodBaseline(time.Now())
		label = describeMood(valence, energy, snark, base)
	}
	reason = memory.Bound(strings.TrimSpace(reason), 80)
	_, err = s.Pool.Exec(ctx, `INSERT INTO bot_mood_state(source_id,label,valence,energy,snark,reason,half_life_minutes,updated_at,reason_updated_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,now(),$8)
 ON CONFLICT(source_id) DO UPDATE SET label=EXCLUDED.label,valence=EXCLUDED.valence,energy=EXCLUDED.energy,snark=EXCLUDED.snark,reason=EXCLUDED.reason,half_life_minutes=EXCLUDED.half_life_minutes,updated_at=now(),reason_updated_at=EXCLUDED.reason_updated_at`,
		src, label, valence, energy, snark, reason, halfLife, nullableMoodReasonTime(MoodState{Reason: reason, ReasonUpdatedAt: time.Now()}))
	if err == nil {
		_, _ = s.Pool.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason) VALUES($1,'update','bot_mood','state',$2)`, actor, label)
	}
	return err
}

func (s *RSI) UpsertExpression(ctx context.Context, situation, styleNote, example, scopeKey, actor string) error {
	src, err := s.primarySource(ctx)
	if err != nil {
		return err
	}
	situation = memory.Bound(strings.TrimSpace(situation), 48)
	styleNote = memory.Bound(strings.TrimSpace(styleNote), 100)
	example = memory.Bound(strings.TrimSpace(example), 60)
	if situation == "" || styleNote == "" {
		return errors.New("语境与表达习惯不能为空")
	}
	if strings.TrimSpace(scopeKey) == "" {
		scopeKey = "global"
	}
	_, err = s.Pool.Exec(ctx, `INSERT INTO bot_expression_patterns(source_id,scope_key,situation,style_note,example,support,state,last_seen_at)
 VALUES($1,$2,$3,$4,$5,2,'active',now())
 ON CONFLICT(source_id,scope_key,situation) DO UPDATE SET style_note=EXCLUDED.style_note,example=EXCLUDED.example,state='active',last_seen_at=now()`,
		src, scopeKey, situation, styleNote, example)
	if err == nil {
		_, _ = s.Pool.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason) VALUES($1,'upsert','expression',$2,'admin curated')`, actor, situation)
	}
	return err
}

func (s *RSI) SetExpressionState(ctx context.Context, id int64, state, actor string) error {
	if state == "delete" {
		_, err := s.Pool.Exec(ctx, `DELETE FROM bot_expression_patterns WHERE id=$1`, id)
		return err
	}
	if state != "active" && state != "disabled" && state != "staged" {
		return errors.New("无效状态")
	}
	_, err := s.Pool.Exec(ctx, `UPDATE bot_expression_patterns SET state=$2,last_seen_at=now() WHERE id=$1`, id, state)
	if err == nil {
		_, _ = s.Pool.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason) VALUES($1,$2,'expression',$3,'admin review')`, actor, state, fmt.Sprint(id))
	}
	return err
}

func (s *RSI) UpsertJargon(ctx context.Context, term, meaning, usageHint, threadID, actor string) error {
	src, err := s.primarySource(ctx)
	if err != nil {
		return err
	}
	term = memory.Bound(strings.TrimSpace(term), 24)
	meaning = memory.Bound(strings.TrimSpace(meaning), 100)
	usageHint = memory.Bound(strings.TrimSpace(usageHint), 60)
	if term == "" || meaning == "" {
		return errors.New("黑话词条与释义不能为空")
	}
	_, err = s.Pool.Exec(ctx, `INSERT INTO qq_group_jargon(source_id,thread_id,term,meaning,usage_hint,occurrences,state,last_seen_at)
 VALUES($1,$2::uuid,$3,$4,$5,1,'active',now())
 ON CONFLICT(source_id, coalesce(thread_id,'00000000-0000-0000-0000-000000000000'::uuid), lower(term)) DO UPDATE SET
  meaning=EXCLUDED.meaning,usage_hint=EXCLUDED.usage_hint,state='active',last_seen_at=now()`,
		src, emptyUUID(strings.TrimSpace(threadID)), term, meaning, usageHint)
	if err == nil {
		_, _ = s.Pool.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason) VALUES($1,'upsert','jargon',$2,'admin curated')`, actor, term)
	}
	return err
}

func (s *RSI) SetJargonState(ctx context.Context, id int64, state, actor string) error {
	if state == "delete" {
		_, err := s.Pool.Exec(ctx, `DELETE FROM qq_group_jargon WHERE id=$1`, id)
		return err
	}
	if state != "active" && state != "disabled" && state != "staged" {
		return errors.New("无效状态")
	}
	_, err := s.Pool.Exec(ctx, `UPDATE qq_group_jargon SET state=$2,last_seen_at=now() WHERE id=$1`, id, state)
	if err == nil {
		_, _ = s.Pool.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason) VALUES($1,$2,'jargon',$3,'admin review')`, actor, state, fmt.Sprint(id))
	}
	return err
}

func nullableMoodReasonTime(st MoodState) *time.Time {
	if st.Reason == "" || st.ReasonUpdatedAt.IsZero() {
		return nil
	}
	return &st.ReasonUpdatedAt
}
