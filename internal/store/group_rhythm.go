package store

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
)

type groupWakeStamp struct {
	ActionID string
	CalledAt time.Time
}

// Implicit continuations consume only their reply anchor; direct vocatives use
// a separate clock. Prefer continuation when both signals describe one message.
func (w groupWakeStamp) next(action string, now time.Time, follow, called bool) (groupWakeStamp, bool) {
	if follow && action != "" && action != w.ActionID {
		w.ActionID = action
		return w, true
	}
	if called && (w.CalledAt.IsZero() || now.Sub(w.CalledAt) >= time.Minute) {
		w.CalledAt = now
		return w, true
	}
	return w, false
}

// QQStore is copied for memory-service snapshots. Keep its mutable wake history
// behind a pointer so those snapshots share the same lock and stamps.
type groupWakeHistory struct {
	sync.Mutex
	stamps map[string]groupWakeStamp
}

// OpenQQ initializes history before starting workers. This short initialization
// lock also supports stores assembled directly by admin helpers and tests.
var groupWakeInitMu sync.Mutex

func (s *QQStore) wakeHistory() *groupWakeHistory {
	groupWakeInitMu.Lock()
	defer groupWakeInitMu.Unlock()
	if s.groupWakes == nil {
		s.groupWakes = &groupWakeHistory{}
	}
	return s.groupWakes
}

type groupReplyAnchor struct {
	ActionID, EventID, ActorID, TopicID string
	ConfirmedAt                         time.Time
	Seq                                 int64
}

// Confirmation time, rather than action creation, is the conversational anchor.
func latestGroupReply(ctx context.Context, tx pgx.Tx, thread string) (groupReplyAnchor, error) {
	var a groupReplyAnchor
	err := tx.QueryRow(ctx, `SELECT a.id::text,e.id::text,e.actor_id,coalesce(m.topic_id::text,''),d.confirmed_at,e.seq
 FROM actions a JOIN outbox o ON o.action_id=a.id AND o.status='confirmed'
 JOIN rsi_deliveries d ON d.action_id=a.id JOIN events e ON e.id=a.event_id
 LEFT JOIN qq_topic_members m ON m.event_id=e.id
 WHERE a.thread_id=$1 AND a.operation='send_group_msg' AND d.confirmed_at>now()-interval '3 minutes'
 ORDER BY d.confirmed_at DESC,a.id DESC LIMIT 1`, thread).Scan(&a.ActionID, &a.EventID, &a.ActorID, &a.TopicID, &a.ConfirmedAt, &a.Seq)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, nil
	}
	return a, err
}

// through includes messages arriving during debounce when called by inspection.
// At ingress it ends just before the candidate. Only unrelated substantive
// messages from other people can take over the conversation.
func botFollowUp(ctx context.Context, tx pgx.Tx, event string, a groupReplyAnchor, through int64, account string) (bool, error) {
	if a.ActionID == "" {
		return false, nil
	}
	var actor, topic string
	var seq int64
	var received time.Time
	var anonymous, otherReply bool
	var segments []qq.Segment
	err := tx.QueryRow(ctx, `SELECT e.actor_id,coalesce(m.topic_id::text,''),e.seq,e.received_at,q.anonymous,q.segments,
 (q.reply_to_message_id IS NOT NULL AND m.quoted_action_id IS NULL AND NOT EXISTS(SELECT FROM events quoted WHERE quoted.id=m.quoted_event_id AND quoted.actor_id=e.actor_id))
 FROM events e JOIN qq_messages q ON q.event_id=e.id LEFT JOIN qq_topic_members m ON m.event_id=e.id WHERE e.id=$1`, event).Scan(&actor, &topic, &seq, &received, &anonymous, &segments, &otherReply)
	if err != nil {
		return false, err
	}
	if anonymous || otherReply || seq <= a.Seq || received.Before(a.ConfirmedAt) || received.Sub(a.ConfirmedAt) > 3*time.Minute || (actor != a.ActorID && (topic == "" || topic != a.TopicID)) {
		return false, nil
	}
	for _, seg := range segments {
		if isOtherMention(seg, account) {
			return false, nil
		}
	}
	var covered bool
	err = tx.QueryRow(ctx, `SELECT count(*)>1 FROM events e JOIN qq_messages q ON q.event_id=e.id LEFT JOIN qq_topic_members m ON m.event_id=e.id
 WHERE e.thread_id=(SELECT thread_id FROM events WHERE id=$1) AND e.seq>$2 AND e.seq<=$3 AND e.id<>$1
 AND e.received_at>$4 AND e.actor_id<>$5 AND e.actor_id<>$6 AND coalesce(m.topic_id::text,'')<>$7
 AND (length(btrim(q.text_body))>=3 OR q.segments @> '[{"type":"image"}]' OR q.segments @> '[{"type":"mface"}]' OR q.segments @> '[{"type":"forward"}]')`, event, a.Seq, through, a.ConfirmedAt, actor, account, a.TopicID).Scan(&covered)
	return !covered, err
}

// Match explicit vocatives and direct questions, never a broad name substring.
func callsBot(body string, names ...string) bool {
	body = strings.TrimSpace(body)
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if strings.HasPrefix(body, name) {
			rest := strings.TrimPrefix(body, name)
			if rest == "" || strings.ContainsRune("，,、:： ！？!?～~\t\n", []rune(rest)[0]) {
				return true
			}
			for _, direct := range []string{"你", "在吗", "在不在", "帮我", "帮忙", "能不能", "会不会", "要不要", "怎么看", "觉得呢", "知道吗", "有没有", "吃了吗"} {
				if strings.HasPrefix(rest, direct) {
					return true
				}
			}
		}
		for _, end := range []string{name + "？", name + "?", name + "呢", name + "呢？", name + "呢?"} {
			if strings.HasSuffix(body, end) {
				return true
			}
		}
	}
	return false
}

func (s *QQStore) rememberGroupWake(thread string, w groupWakeStamp) {
	history := s.wakeHistory()
	history.Lock()
	defer history.Unlock()
	if history.stamps == nil {
		history.stamps = make(map[string]groupWakeStamp)
	}
	history.stamps[thread] = w
}

func (s *QQStore) wakeCoolingGroup(ctx context.Context, tx pgx.Tx, thread, event string, m qq.Message, botName string) (*groupWakeStamp, error) {
	if m.Anonymous {
		return nil, nil
	}
	for _, seg := range m.Segments {
		if isOtherMention(seg, s.Account) {
			return nil, nil
		}
	}
	var cooling, otherReply bool
	var score int
	var seq int64
	var now time.Time
	err := tx.QueryRow(ctx, `SELECT g.active_until IS NULL AND g.next_check_at>now(),g.score,e.seq,now(),
 (q.reply_to_message_id IS NOT NULL AND tm.quoted_action_id IS NULL AND NOT EXISTS(SELECT FROM events quoted WHERE quoted.id=tm.quoted_event_id AND quoted.actor_id=e.actor_id))
 FROM qq_group_activity g JOIN events e ON e.thread_id=g.thread_id JOIN qq_messages q ON q.event_id=e.id
 LEFT JOIN qq_topic_members tm ON tm.event_id=e.id WHERE g.thread_id=$1 AND e.id=$2`, thread, event).Scan(&cooling, &score, &seq, &now, &otherReply)
	if err != nil || !cooling || otherReply {
		return nil, err
	}
	a, err := latestGroupReply(ctx, tx, thread)
	if err != nil {
		return nil, err
	}
	follow, err := botFollowUp(ctx, tx, event, a, seq-1, s.Account)
	if err != nil {
		return nil, err
	}
	history := s.wakeHistory()
	history.Lock()
	last := history.stamps[thread]
	history.Unlock()
	name, err := activeBotName(ctx, tx)
	if err != nil {
		return nil, err
	}
	next, allowed := last.next(a.ActionID, now, follow, callsBot(m.Text, name, botName))
	if !allowed {
		return nil, nil
	}
	cfg, err := readRhythm(ctx, tx)
	if err != nil {
		return nil, err
	}
	window := min(qq.ActiveWindowDuration(score, cfg), 90*time.Second)
	_, err = tx.Exec(ctx, `UPDATE qq_group_activity SET next_check_at=now(),active_until=now()+$2*interval '1 second' WHERE thread_id=$1 AND active_until IS NULL AND next_check_at>now()`, thread, int(window.Seconds()))
	if err != nil {
		return nil, err
	}
	return &next, nil
}

func activeBotName(ctx context.Context, tx pgx.Tx) (string, error) {
	var name string
	err := tx.QueryRow(ctx, `SELECT coalesce((SELECT name FROM personas WHERE is_active LIMIT 1),$1)`, prompt.DefaultPersona().Name).Scan(&name)
	return name, err
}

func readRhythm(ctx context.Context, q taskQuery) (qq.GroupRhythm, error) {
	var c qq.GroupRhythm
	err := q.QueryRow(ctx, `SELECT active_at_60_sec,active_at_100_sec,patrol_at_60_sec,patrol_at_100_sec,debounce_sec,score_threshold,judge_mode,adaptive_debounce_max_sec FROM group_rhythm_config`).Scan(&c.ActiveAt60Sec, &c.ActiveAt100Sec, &c.PatrolAt60Sec, &c.PatrolAt100Sec, &c.DebounceSec, &c.ScoreThreshold, &c.JudgeMode, &c.AdaptiveDebounceMaxSec)
	return c, err
}
func (r Relations) Rhythm(ctx context.Context) (qq.GroupRhythm, error) {
	return readRhythm(ctx, r.Pool)
}
func (r Relations) SaveRhythm(ctx context.Context, c qq.GroupRhythm) error {
	if !c.Valid() {
		return InputError("请按页面范围填写群聊节奏参数")
	}
	_, err := r.Pool.Exec(ctx, `UPDATE group_rhythm_config SET active_at_60_sec=$1,active_at_100_sec=$2,patrol_at_60_sec=$3,patrol_at_100_sec=$4,debounce_sec=$5,score_threshold=$6,judge_mode=$7,adaptive_debounce_max_sec=$8`, c.ActiveAt60Sec, c.ActiveAt100Sec, c.PatrolAt60Sec, c.PatrolAt100Sec, c.DebounceSec, c.ScoreThreshold, c.JudgeMode, c.AdaptiveDebounceMaxSec)
	return err
}
func (s *QQStore) activateGroup(ctx context.Context, tx pgx.Tx, thread string) error {
	cfg, err := readRhythm(ctx, tx)
	if err != nil {
		return err
	}
	var score int
	err = tx.QueryRow(ctx, `SELECT g.score FROM qq_group_activity g WHERE thread_id=$1 AND `+familiarGroup, thread).Scan(&score)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE qq_group_activity SET active_until=greatest(coalesce(active_until,'-infinity'),now()+$2*interval '1 second'),next_check_at=now() WHERE thread_id=$1`, thread, int(qq.ActiveWindowDuration(score, cfg).Seconds()))
	return err
}
func (s *QQStore) inspectGroup(ctx context.Context, tx pgx.Tx, group string, cfg qq.GroupRhythm, manual bool, b *groupBatch) error {
	var thread string
	var score int
	var active *time.Time
	var next time.Time
	var from, through, latestSeq int64
	err := tx.QueryRow(ctx, `SELECT t.id::text,g.score,g.active_until,g.next_check_at,g.checked_through,
 (SELECT CASE WHEN max(e.received_at)<=now()-$2*interval '1 second' OR min(e.received_at)<=now()-$3*interval '1 second' THEN max(q.seq) ELSE g.checked_through END FROM qq_group_queue q JOIN events e ON e.id=q.event_id WHERE q.thread_id=t.id AND q.seq>g.checked_through),t.next_seq-1
 FROM threads t JOIN qq_group_activity g ON g.thread_id=t.id WHERE t.logical_key=$1 AND `+familiarGroup+` FOR UPDATE OF t,g`, "qq:"+s.Account+":group:"+group, cfg.DebounceSec, cfg.AdaptiveDebounceMaxSec).Scan(&thread, &score, &active, &next, &from, &through, &latestSeq)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	now := time.Now()
	if active != nil && !now.Before(*active) {
		_, err = tx.Exec(ctx, `UPDATE qq_group_activity SET active_until=NULL,next_check_at=now()+$2*interval '1 second' WHERE thread_id=$1`, thread, int(qq.PatrolInterval(score, cfg).Seconds()))
		slog.InfoContext(ctx, "群聊活跃回复窗口结束，转入巡检等待间隔", "group", group)
		if !manual {
			return err
		}
		if err != nil {
			return err
		}
		active = nil
		next = now
	}
	if active == nil {
		if !manual && now.Before(next) {
			return nil
		}
		if err = s.activateGroup(ctx, tx, thread); err != nil {
			return err
		}
	}
	if through <= from {
		return nil
	}
	var busy bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM turns WHERE thread_id=$1 AND status IN ('running','queued')) OR EXISTS(SELECT FROM events WHERE thread_id=$1 AND chat_pending)`, thread).Scan(&busy); err != nil || busy {
		return err
	}
	b.thread, b.through = thread, through
	if err = b.social(ctx, tx, cfg); err != nil {
		return err
	}
	anchor, err := latestGroupReply(ctx, tx, thread)
	if err != nil {
		return err
	}
	personaName, err := activeBotName(ctx, tx)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT e.id::text,q.text_body,q.segments,q.anonymous,q.sender_is_friend,coalesce(r.score,5),m.quoted_action_id IS NOT NULL,
 EXISTS(SELECT FROM actions a JOIN rsi_deliveries d ON d.action_id=a.id JOIN qq_topic_members prior ON prior.event_id=a.event_id WHERE a.thread_id=e.thread_id AND prior.topic_id=m.topic_id AND d.confirmed_at>now()-interval '10 minutes'),
 (q.text_body ~ $5 AND `+groupQuestionAnswered+`),q.text_body ~ $5,
 EXISTS(SELECT FROM qq_interests i WHERE i.source_id=e.source_id AND i.active AND strpos(lower(q.text_body),lower(i.label))>0),
 EXISTS(SELECT FROM qq_group_queue dup JOIN qq_messages prior ON prior.event_id=dup.event_id WHERE dup.thread_id=e.thread_id AND dup.seq<e.seq AND prior.text_body=q.text_body AND q.text_body<>''),
 (m.quoted_event_id IS NOT NULL AND m.quoted_action_id IS NULL AND EXISTS(SELECT FROM events quoted WHERE quoted.id=m.quoted_event_id AND quoted.actor_id<>e.actor_id)),
 ARRAY(SELECT CASE WHEN recent.actor_id=$6 OR recent.bot_addressed THEN '' ELSE recent.actor_id END FROM (
 SELECT prior.actor_id,prior.seq,(coalesce(tm.quoted_action_id IS NOT NULL,false) OR body.segments @> jsonb_build_array(jsonb_build_object('type','at','data',jsonb_build_object('qq',$6::text))) OR EXISTS(SELECT FROM message_anchors anchor WHERE anchor.thread_id=prior.thread_id AND anchor.platform_message_id=body.reply_to_message_id)) AS bot_addressed
 FROM events prior JOIN qq_messages body ON body.event_id=prior.id LEFT JOIN qq_topic_members tm ON tm.event_id=prior.id
 WHERE prior.source_id=$1 AND prior.thread_id=e.thread_id AND prior.seq<=e.seq AND prior.received_at>=e.received_at-interval '5 minutes'
 ORDER BY prior.seq DESC LIMIT 6) recent ORDER BY recent.seq DESC)
 FROM qq_group_queue queue JOIN events e ON e.id=queue.event_id JOIN qq_messages q ON q.event_id=e.id
 LEFT JOIN qq_relations r ON r.source_id=e.source_id AND r.actor_id=e.actor_id LEFT JOIN qq_topic_members m ON m.event_id=e.id
 WHERE e.source_id=$1 AND e.thread_id=$2 AND e.qq_observed AND e.seq>$3 AND e.seq<=$4 AND coalesce(r.score,5)>=0
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id) ORDER BY e.seq DESC`, s.SourceID, thread, from, through, groupQuestionPattern, s.Account)
	if err != nil {
		return err
	}
	bestID, detail := "", ""
	best := -100000
	type candidate struct {
		id    string
		value qq.GroupCandidate
	}
	var candidates []candidate
	for rows.Next() {
		var id, body string
		var segments []qq.Segment
		var c qq.GroupCandidate
		var repeated, anonymous bool
		var recent []string
		if err = rows.Scan(&id, &body, &segments, &anonymous, &c.Friend, &c.FriendScore, &c.QuotedBot, &c.SameTopic, &c.Answered, &c.Question, &c.Interest, &repeated, &c.OtherReply, &recent); err != nil {
			rows.Close()
			return err
		}
		image := false
		for _, seg := range segments {
			if seg.Type == "image" || seg.Type == "mface" || seg.Type == "face" || seg.Type == "forward" && seg.Data["id"] != "" {
				image = true
				if seg.Type == "image" || seg.Type == "mface" {
					c.Visual = true
				}
			}
			if isOtherMention(seg, s.Account) {
				c.OtherMention = true
			}
		}
		if anonymous || (!image && strings.TrimSpace(body) == "") {
			continue
		}
		c.Substantial = image || utf8.RuneCountInString(strings.TrimSpace(body)) >= 3
		c.CalledBot = !c.OtherMention && !c.OtherReply && callsBot(body, personaName)
		c.Question = c.Question && c.Substantial
		c.TwoPartyChatter = qq.TwoPartyChatter(recent)
		c.Water = repeated || (!image && utf8.RuneCountInString(strings.Trim(body, " 哈呵嗯哦啊好对是!?！？。，、~～\t\n")) == 0)
		c.SinceBot = time.Hour // Recent activity is applied once at the batch threshold.
		candidates = append(candidates, candidate{id, c})
	}
	rows.Close()
	if rows.Err() != nil {
		return rows.Err()
	}
	for _, item := range candidates {
		id, c := item.id, item.value
		c.BotFollowUp, err = botFollowUp(ctx, tx, id, anchor, latestSeq, s.Account)
		if err != nil {
			return err
		}
		b.eligible[id] = true
		value, why := qq.ScoreGroupCandidate(c)
		if c.QuotedBot || c.CalledBot || c.BotFollowUp {
			b.fast = true
			bestID, best, detail = id, max(value, cfg.ScoreThreshold), why
			break
		}
		slog.InfoContext(ctx, "群聊候选参与度评分", "event", id, "score", value, "detail", why)
		if value > best {
			best, bestID, detail = value, id, why
		}
	}
	b.target = bestID
	b.decision.Action = "reply_message"
	b.decision.Willingness = max(0, min(100, best))
	b.decision.Thought = detail
	if b.fast {
		if _, err = tx.Exec(ctx, `UPDATE qq_group_activity SET ignored_streak=0,last_proactive_reply_at=NULL WHERE thread_id=$1`, thread); err != nil {
			return err
		}
	} else if bestID != "" && cfg.JudgeMode == "llm_mind" && s.JudgeGroup != nil {
		if err = s.loadGroupScene(ctx, tx, b); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE qq_group_activity SET checked_through=$2 WHERE thread_id=$1`, thread, through); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM qq_group_queue WHERE thread_id=$1 AND seq<=$2`, thread, through)
	return err
}

func isOtherMention(seg qq.Segment, account string) bool {
	if seg.Type != "at" {
		return false
	}
	id := qq.NormalizeMention(seg.Data["qq"])
	return id != "" && id != "all" && id != account
}
