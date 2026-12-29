package store

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
	"lunarvow/internal/trace"
)

type memoryReader interface {
	taskQuery
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// Low-score friends can withdraw or tighten their own existing memories.
// This does not authorize new memories or retrieval in a chat prompt.
const manageableMemoryEvent = `(` + eligibleMemoryEvent + ` OR EXISTS(
	SELECT FROM qq_messages q JOIN qq_relations r ON r.source_id=e.source_id AND r.actor_id=e.actor_id
	WHERE q.event_id=e.id AND q.sender_is_friend AND NOT q.anonymous AND r.score>=0
	AND NOT EXISTS(SELECT FROM qq_group_activity g WHERE g.thread_id=e.thread_id AND g.score<0)
	AND EXISTS(SELECT FROM user_memories m WHERE m.source_id=e.source_id AND m.subject=e.actor_id
	  AND m.thread_id=e.thread_id AND m.active AND ` + admittedMemoryFact + `)))`

func memoryInput(ctx context.Context, q memoryReader, a AccessScope, event, text string) (memory.Input, error) {
	in := memory.Input{Text: text, Kind: a.Kind, Now: time.Now().In(beijing).Format(time.RFC3339)}
	var received time.Time
	var gateway bool
	if err := q.QueryRow(ctx, `SELECT received_at,kind='gateway_dm' FROM events WHERE id=$1 AND (source_id=$2 OR (kind='gateway_dm' AND id=$3::uuid))`, event, a.Source, emptyUUID(a.Event)).Scan(&received, &gateway); err != nil {
		return in, err
	}
	in.Now = received.In(beijing).Format(time.RFC3339)
	rows, err := q.Query(ctx, `SELECT e.id::text,c.role,left(c.text_body,800) FROM conversation_messages c JOIN events e ON e.id=c.event_id
		WHERE e.source_id=$1 AND e.thread_id=$2 AND e.actor_id=$3 AND CASE WHEN (SELECT kind FROM events WHERE id=$4)='gateway_dm' THEN e.received_at<(SELECT received_at FROM events WHERE id=$4) ELSE c.seq<(SELECT seq FROM events WHERE id=$4) END
		AND `+eligibleMemoryEvent+` AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=e.id)
		ORDER BY c.seq DESC,(c.role='assistant') DESC LIMIT 8`, a.Source, a.Thread, a.Actor, event)
	if err != nil {
		return in, err
	}
	for rows.Next() {
		var v memory.Statement
		if err = rows.Scan(&v.Event, &v.Role, &v.Text); err != nil {
			rows.Close()
			return in, err
		}
		in.History = append(in.History, v)
	}
	rows.Close()
	if rows.Err() != nil {
		return in, rows.Err()
	}
	for i, j := 0, len(in.History)-1; i < j; i, j = i+1, j-1 {
		in.History[i], in.History[j] = in.History[j], in.History[i]
	}
	rows, err = q.Query(ctx, `SELECT m.id,m.revision,m.fact_key,left(m.full_body,240) FROM memory_fact_contents m
		WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND active AND `+admittedMemoryFact+`
		AND (($4='dm' AND visibility='PRIVATE') OR ($4='group' AND visibility='GROUP_ONLY' AND visibility_level='chat_shareable'))
		ORDER BY (strpos($5,m.fact_key)>0) DESC,valid_from DESC,id DESC LIMIT 80`, a.Source, a.Thread, a.Actor, a.Kind, text)
	if err != nil {
		return in, err
	}
	defer rows.Close()
	for rows.Next() {
		var v memory.KnownFact
		if err = rows.Scan(&v.ID, &v.Revision, &v.Key, &v.Body); err != nil {
			return in, err
		}
		in.Facts = append(in.Facts, v)
	}
	if err = rows.Err(); err != nil {
		return in, err
	}
	rows.Close()
	if gateway {
		// Bound gateway messages can contribute facts, but have no QQ schedules.
		return in, nil
	}
	if a.Kind == "group" {
		groupRows, e := q.Query(ctx, `SELECT newer.id::text,coalesce(nullif(body.sender_name,''),'群友'),
 CASE WHEN EXISTS(SELECT FROM qq_topic_members tm WHERE tm.event_id=newer.id AND tm.quoted_event_id=original.id)
 THEN '[回复原消息] ' ELSE '' END || left(body.text_body,300)
 FROM events newer JOIN qq_messages body ON body.event_id=newer.id
 JOIN events original ON original.id=$3 AND original.source_id=$1 AND original.thread_id=$2
 JOIN qq_group_activity g ON g.thread_id=newer.thread_id
 WHERE newer.source_id=$1 AND newer.thread_id=$2 AND g.score>=60 AND newer.seq>original.seq
 AND newer.received_at<=original.received_at+interval '10 minutes'
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=newer.id)
 ORDER BY newer.seq ASC LIMIT 12`, a.Source, a.Thread, event)
		if e != nil {
			return in, e
		}
		defer groupRows.Close()
		for groupRows.Next() {
			var v memory.Statement
			if e = groupRows.Scan(&v.Event, &v.Role, &v.Text); e != nil {
				return in, e
			}
			in.GroupActivity = append(in.GroupActivity, v)
		}
		if e = groupRows.Err(); e != nil {
			return in, e
		}
	}
	scheduleRows, e := q.Query(ctx, `SELECT id,context_summary,fire_at FROM bot_schedules WHERE source_id=$1 AND thread_id=$2 AND creator_actor_id=$3 AND state='pending' ORDER BY fire_at LIMIT 100`, a.Source, a.Thread, a.Actor)
	if e != nil {
		return in, e
	}
	defer scheduleRows.Close()
	for scheduleRows.Next() {
		var b memory.PendingSchedule
		if e = scheduleRows.Scan(&b.ID, &b.Summary, &b.FireAt); e != nil {
			return in, e
		}
		in.PendingSchedules = append(in.PendingSchedules, b)
	}
	scheduleRows.Close()
	if scheduleRows.Err() != nil {
		return in, scheduleRows.Err()
	}
	if a.Kind == "group" {
		var account string
		if e = q.QueryRow(ctx, `SELECT account_id FROM sources WHERE id=$1`, a.Source).Scan(&account); e != nil {
			return in, e
		}
		ids := []string{event}
		for _, v := range in.History {
			ids = append(ids, v.Event)
		}
		for _, v := range in.GroupActivity {
			ids = append(ids, v.Event)
		}
		social, e := loadSocialContext(ctx, q, a.Source, a.Thread, account, ids, nil)
		if e != nil {
			return in, e
		}
		renderMemoryInput(&in, event, social)
	}
	return in, nil
}

func renderMemoryInput(in *memory.Input, event string, social map[string]socialContext) {
	in.MessageContext = "[" + social[event].Speaker + "]: " + renderSocial(in.Text, social[event], true)
	for i := range in.History {
		v := &in.History[i]
		c := social[v.Event]
		if v.Role == "assistant" {
			if c.Speaker != "" {
				v.Text = "[你回复 " + c.Speaker + "]: " + v.Text
			}
		} else {
			v.Text = "[" + c.Speaker + "]: " + renderSocial(v.Text, c, true)
		}
	}
	for i := range in.GroupActivity {
		v := &in.GroupActivity[i]
		c := social[v.Event]
		prefix := ""
		if strings.HasPrefix(v.Text, "[回复原消息] ") {
			prefix = "[回复原消息] "
			v.Text = strings.TrimPrefix(v.Text, prefix)
		}
		v.Text = prefix + "[" + c.Speaker + "]: " + renderSocial(v.Text, c, true)
	}
}

func recordMemoryCommand(ctx context.Context, tx pgx.Tx, event, key string) error {
	_, err := tx.Exec(ctx, `INSERT INTO jobs(kind,owner_kind,owner_id,status,max_attempts,dedup_key,memory_key)
		VALUES('a5_extract','event',$1,'completed',2,$2,nullif($3,'')) ON CONFLICT(dedup_key) DO NOTHING`, event, "memory-extract:"+event, key)
	return err
}

func recordMemoryFeedback(ctx context.Context, tx pgx.Tx, event, kind string) error {
	_, err := tx.Exec(ctx, `INSERT INTO memory_feedback(event_id,kind) VALUES($1,$2) ON CONFLICT DO NOTHING`, event, kind)
	return err
}

// Called by ingress while its short transaction holds the conversation lock.
func (s *QQStore) observeMemory(ctx context.Context, tx pgx.Tx, a AccessScope, event, text string) error {
	if !memory.CanClassify(text) {
		return nil
	}
	var eligible bool
	err := tx.QueryRow(ctx, `SELECT `+manageableMemoryEvent+` FROM events e WHERE e.id=$1 AND e.source_id=$2`, event, s.SourceID).Scan(&eligible)
	if err != nil || !eligible {
		return err
	}
	in, err := memoryInput(ctx, tx, a, event, text)
	if err != nil {
		return err
	}
	d := memory.LocalDecision(in)
	// Apply revocations immediately. Widening visibility needs the extractor's
	// target and the revision observed by that extraction when it is enabled.
	if !s.Memory.ClassifyConversations || d.Private || d.Action == "forget" {
		if d.Action != "none" {
			if err = applyMemoryDecision(ctx, tx, a, event, d, in); err != nil {
				return err
			}
			return recordMemoryCommand(ctx, tx, event, d.Key)
		}
		if !s.Memory.ClassifyConversations {
			return recordMemoryCommand(ctx, tx, event, "")
		}
	}
	return queueExtraction(ctx, tx, event, "")
}

func setMemoryVisibility(ctx context.Context, tx pgx.Tx, a AccessScope, id int64, key, level string) error {
	if a.Kind != "dm" {
		return nil
	}
	var body string
	err := tx.QueryRow(ctx, `SELECT m.id,m.fact_key,m.full_body FROM memory_fact_contents m
		WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND visibility='PRIVATE' AND active AND `+admittedMemoryFact+`
		AND (($4::bigint>0 AND id=$4) OR ($4=0 AND fact_key=$5)) ORDER BY id DESC LIMIT 1`,
		a.Source, a.Thread, a.Actor, id, key).Scan(&id, &key, &body)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if memory.HardSensitive(key + "=" + body) {
		level = "private_only"
	}
	if level == "private_only" {
		_, err = tx.Exec(ctx, `INSERT INTO memory_suppressions(source_id,thread_id,subject,fact_key,restriction)
			VALUES($1,$2,$3,$4,'private') ON CONFLICT(source_id,thread_id,subject,fact_key)
			DO UPDATE SET restriction='private'`, a.Source, a.Thread, a.Actor, key)
	} else {
		_, err = tx.Exec(ctx, `DELETE FROM memory_suppressions WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND fact_key=$4 AND restriction='private'`, a.Source, a.Thread, a.Actor, key)
	}
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE user_memories SET visibility_level=$2 WHERE id=$1 AND visibility_level<>$2`, id, level)
	if err == nil && tag.RowsAffected() == 0 {
		_, err = tx.Exec(ctx, `SELECT bump_memory_scope($1,'subject:'||$2::text)`, a.Source, a.Actor)
	}
	return err
}

func applyMemoryDecision(ctx context.Context, tx pgx.Tx, a AccessScope, event string, d memory.Decision, in memory.Input) error {
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT `+eligibleMemoryEvent+` FROM events e WHERE e.id=$1`, event).Scan(&ok); err != nil {
		return err
	}
	return applyAdmittedDecision(ctx, tx, a, event, d, in, ok)
}
func applyAdmittedDecision(ctx context.Context, tx pgx.Tx, a AccessScope, event string, d memory.Decision, in memory.Input, canAdd bool) error {
	if d.Action == "none" {
		return nil
	}
	if d.Action == "set_visibility" && d.Visibility == "chat_shareable" && (d.MemoryID <= 0 || d.Private || memory.PrivateRequest(in.Text)) {
		return nil
	}
	if !canAdd && d.Action != "forget" && !(d.Action == "set_visibility" && d.Visibility == "private_only") {
		return nil
	}
	if !canAdd {
		found := false
		for _, fact := range in.Facts {
			if d.MemoryID == fact.ID || d.MemoryID == 0 && d.Key == fact.Key {
				found = true
				break
			}
		}
		if !found {
			return nil
		}
	}
	if d.MemoryID != 0 {
		var found bool
		for _, fact := range in.Facts {
			if fact.ID == d.MemoryID {
				var current bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM user_memories WHERE id=$1 AND revision=$2 AND active
					AND source_id=$3 AND thread_id=$4 AND subject=$5 FOR UPDATE)`, fact.ID, fact.Revision, a.Source, a.Thread, a.Actor).Scan(&current); err != nil {
					return err
				}
				if !current {
					return nil
				}
				d.Key = fact.Key
				found = true
				break
			}
		}
		if !found {
			return nil
		}
	}
	var superseded bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM jobs j JOIN events newer ON newer.id=j.owner_id
		JOIN events original ON original.id=$4 WHERE newer.source_id=$1 AND newer.thread_id=$2 AND newer.actor_id=$3
		AND (CASE WHEN original.kind='gateway_dm' THEN newer.received_at>original.received_at ELSE newer.seq>original.seq END) AND j.kind='a5_extract' AND j.memory_key=$5 AND j.status='completed')`,
		a.Source, a.Thread, a.Actor, event, d.Key).Scan(&superseded); err != nil {
		return err
	}
	if superseded {
		return nil
	}
	slog.InfoContext(ctx, "记忆语义决策", append(trace.MemoryFields(d.Key, d.Value, "", "", d.Visibility), "action", d.Action, "id", d.MemoryID, "event", event)...)
	switch d.Action {
	case "set_visibility":
		if d.Visibility == "private_only" {
			if err := cancelMemorySchedules(ctx, tx, a, d.Key, d.MemoryID, true); err != nil {
				return err
			}
		}
		return setMemoryVisibility(ctx, tx, a, d.MemoryID, d.Key, d.Visibility)
	case "forget":
		if err := cancelMemorySchedules(ctx, tx, a, d.Key, d.MemoryID, false); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE proactive_followups f SET state='cancelled' WHERE f.source_id=$1 AND f.actor_id=$2 AND f.state IN ('pending','triggered') AND (f.topic=$3 OR f.source_event_id IN (SELECT me.event_id FROM memory_evidence me JOIN user_memories m ON m.id=me.memory_id WHERE m.source_id=$1 AND m.subject=$2 AND m.fact_key=$3 AND m.active))`, a.Source, a.Actor, d.Key); err != nil {
			return err
		}
		if err := retireMemoryFact(ctx, tx, a, d.Key); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO memory_suppressions(source_id,thread_id,subject,fact_key,restriction)
			VALUES($1,$2,$3,$4,'forget') ON CONFLICT(source_id,thread_id,subject,fact_key) DO UPDATE SET restriction='forget'`, a.Source, a.Thread, a.Actor, d.Key)
		if err != nil {
			return err
		}
		return recordMemoryFeedback(ctx, tx, event, "forget")
	case "upsert":
		n := memory.Describe(d.Key, d.Value, event)
		n.Public = d.Visibility == "chat_shareable" && !memory.HardSensitive(d.Key+"="+d.Value)
		if d.Private {
			if _, err := tx.Exec(ctx, `INSERT INTO memory_suppressions(source_id,thread_id,subject,fact_key,restriction)
				VALUES($1,$2,$3,$4,'private') ON CONFLICT DO NOTHING`, a.Source, a.Thread, a.Actor, d.Key); err != nil {
				return err
			}
		}
		requested := ""
		corrected := d.MemoryID != 0
		if d.MemoryID != 0 {
			requested = d.Key
		}
		if intent, ok := memory.Parse(in.Text); ok && (intent.Kind == "correct" || intent.Kind == "put") {
			requested = d.Key
			corrected = intent.Kind == "correct"
		}
		if err := saveExtractedNote(ctx, tx, a, n, event, requested); err != nil {
			return err
		}
		if corrected {
			if err := recordMemoryFeedback(ctx, tx, event, "correct"); err != nil {
				return err
			}
		}
		if d.Private {
			_, err := tx.Exec(ctx, `SELECT bump_memory_scope($1,'subject:'||$2::text)`, a.Source, a.Actor)
			return err
		}
		return nil
	}
	return nil
}
