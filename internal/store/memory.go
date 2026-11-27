package store

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
	"lunarvow/internal/qq"
)

type AccessScope struct{ Source, Thread, Actor, Kind, Group string }

// All long-term memory entry points require both the original admission decision
// and current eligibility. Later increases never promote old conversations.
const eligibleMemoryEvent = `EXISTS(SELECT 1 FROM qq_messages admitted
    JOIN qq_relations r ON r.source_id=e.source_id AND r.actor_id=e.actor_id AND r.score>=60
    WHERE admitted.event_id=e.id AND admitted.memory_eligible
    AND NOT EXISTS(SELECT 1 FROM qq_group_activity g WHERE g.thread_id=e.thread_id AND g.score<0))`

// A newly eligible turn cannot authorize historical personal facts with no admission evidence.
const admittedMemoryFact = `(m.visibility='BOT_PUBLIC' OR m.visibility IN ('PRIVATE','GROUP_ONLY') AND EXISTS(
    SELECT FROM events origin JOIN qq_messages q ON q.event_id=origin.id
    WHERE origin.id=m.source_event_id AND origin.source_id=m.source_id AND origin.actor_id=m.subject
      AND q.memory_eligible AND q.sender_is_friend AND NOT q.anonymous))`

func (s *QQStore) memoryEligible(ctx context.Context, q taskQuery, event string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT `+eligibleMemoryEvent+` FROM events e WHERE e.id=$1 AND e.source_id=$2`, event, s.SourceID).Scan(&ok)
	return ok, err
}

func (s *QQStore) scope(thread string, m qq.Message) AccessScope {
	return AccessScope{s.SourceID, thread, m.Actor, m.Kind, m.Group}
}
func currentMemory(ctx context.Context, q taskQuery, lock bool) (int64, error) {
	var epoch int64
	sql := "SELECT epoch FROM memory_clock"
	if lock {
		sql += " FOR SHARE"
	}
	err := q.QueryRow(ctx, sql).Scan(&epoch)
	return epoch, err
}
func bumpMemory(ctx context.Context, tx pgx.Tx) (int64, error) {
	var epoch int64
	err := tx.QueryRow(ctx, `UPDATE memory_clock SET epoch=epoch+1 RETURNING epoch`).Scan(&epoch)
	return epoch, err
}
func (s *QQStore) memoryIntent(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread string, i memory.Intent) (string, error) {
	if m.Anonymous {
		return "匿名消息不能管理记忆或资料。", nil
	}
	a := s.scope(thread, m)
	switch i.Kind {
	case "put", "correct", "extract", "resume", "read_fact", "keep":
		ok, err := s.memoryEligible(ctx, tx, event)
		if err != nil {
			return "", err
		}
		if !ok {
			return "这次对话只保留近期上下文，好感度达到 60 分后可以使用长期记忆。", nil
		}
	}
	if i.Kind == "file" || i.Kind == "read" || i.Kind == "keep" || i.Kind == "delete" {
		return editArtifact(ctx, tx, a, event, i)
	}
	if i.Kind != "extract" && (i.Key == "" || len([]rune(i.Key)) > 50) {
		return "请填写不超过 50 字的记忆名称。", nil
	}
	if (i.Kind == "private" || i.Kind == "resume") && m.Kind != "dm" {
		return "请私聊告诉我你想调整的那条记忆。", nil
	}
	if i.Kind == "read_fact" {
		var value string
		err := tx.QueryRow(ctx, `SELECT full_body FROM memory_fact_contents m WHERE source_id=$1 AND subject=$3 AND fact_key=$4 AND active
      AND `+admittedMemoryFact+`
      AND ($5='' OR visibility_level='chat_shareable')
      AND ((thread_id=$2 AND visibility IN ('PRIVATE','GROUP_ONLY')) OR ($5<>'' AND visibility='PRIVATE'))
      ORDER BY (thread_id=$2) DESC,id DESC LIMIT 1`, a.Source, a.Thread, a.Actor, i.Key, a.Group).Scan(&value)
		if errors.Is(err, pgx.ErrNoRows) {
			return "本会话没有这条记忆。", nil
		}
		return "记忆「" + i.Key + "」：" + value, err
	}
	proposal := i.Kind == "put" || i.Kind == "correct" || i.Kind == "extract"
	if proposal {
		if i.Value == "" || len(i.Value) > 1200 {
			return "请提供一条不超过 1200 字节的陈述。", nil
		}
		if !memory.CanClassify(m.Text) {
			return "这条消息会留在近期对话中。", nil
		}
		if s.Memory.ClassifyConversations {
			var queued int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM jobs j JOIN events e ON e.id=j.owner_id
				WHERE e.thread_id=$1 AND j.kind='a5_extract' AND j.status IN ('queued','running')
				AND ($2='' OR e.actor_id<>$3 OR j.memory_key IS DISTINCT FROM $2)`, thread, i.Key, a.Actor).Scan(&queued)
			if err != nil {
				return "", err
			}
			if queued >= 4 {
				return "当前会话的记忆提炼已在排队，请稍后再试。", nil
			}
		}
	}
	auditKey := a.Source + ":" + a.Actor
	var recent int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE object_kind='memory_settings'
	  AND object_key=$1 AND created_at>now()-interval '1 minute'`, auditKey).Scan(&recent); err != nil {
		return "", err
	}
	if recent >= 8 {
		return "记忆修改太频繁，请稍后再试。", nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason)
	 VALUES($1,$2,'memory_settings',$3,'explicit memory request')`, "qq:"+a.Actor, i.Kind, auditKey); err != nil {
		return "", err
	}
	if i.Kind == "private" || i.Kind == "resume" {
		return correctGroupPrivacy(ctx, tx, a, i)
	}
	if i.Key != "" {
		// A later named request supersedes an earlier queued or in-flight proposal.
		if _, err := tx.Exec(ctx, `UPDATE jobs j SET status='cancelled',lease_owner=NULL,lease_until=NULL FROM events e
			WHERE j.owner_id=e.id AND e.thread_id=$1 AND e.actor_id=$2 AND j.kind='a5_extract'
			AND j.memory_key=$3 AND j.status IN ('queued','running')`, thread, a.Actor, i.Key); err != nil {
			return "", err
		}
	}
	if i.Kind == "forget" || i.Kind == "correct" {
		if err := retireMemoryFact(ctx, tx, a, i.Key); err != nil {
			return "", err
		}
	}
	if i.Kind == "forget" {
		_, err := tx.Exec(ctx, `INSERT INTO memory_suppressions(source_id,thread_id,subject,fact_key,restriction) VALUES($1,$2,$3,$4,'forget')
			ON CONFLICT(source_id,thread_id,subject,fact_key) DO UPDATE SET restriction='forget'`, a.Source, a.Thread, a.Actor, i.Key)
		return "已忘记这条记忆。", err
	}
	if s.Memory.ClassifyConversations {
		return "我会看看这件事是否值得记下来。", queueExtraction(ctx, tx, event, i.Key)
	}
	note, keep := memory.LocalNote(m.Text, event)
	if !keep {
		return "这句话先留在这次聊天里。", nil
	}
	epoch, err := currentMemory(ctx, tx, false)
	if err != nil {
		return "", err
	}
	return "记下了。", saveExtractedNote(ctx, tx, a, note, event, epoch, i.Key)
}

// A request for privacy can narrow the bot's decision. Withdrawing that request
// can only restore the classification the bot made for the current fact.
func correctGroupPrivacy(ctx context.Context, tx pgx.Tx, a AccessScope, i memory.Intent) (string, error) {
	needle := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(i.Key, "我喜欢"), "我的"))
	if needle == "" {
		return "请说出记忆的名称或具体内容。", nil
	}
	var keys []string
	err := tx.QueryRow(ctx, `WITH facts AS (
		SELECT fact_key,full_body AS body FROM memory_fact_contents WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND visibility='PRIVATE' AND active
		UNION ALL SELECT j.memory_key,q.text_body FROM jobs j JOIN events e ON e.id=j.owner_id JOIN qq_messages q ON q.event_id=e.id
		WHERE e.source_id=$1 AND e.thread_id=$2 AND e.actor_id=$3 AND j.kind='a5_extract' AND j.status IN ('queued','running') AND j.memory_key IS NOT NULL
	), choices AS (SELECT fact_key,min(CASE WHEN fact_key=$4 THEN 0 WHEN lower(body)=$5 THEN 1 ELSE 2 END) AS rank FROM facts
		WHERE fact_key=$4 OR strpos(lower(body),$5)>0 OR strpos(fact_key,$5)>0 GROUP BY fact_key)
		SELECT coalesce(array_agg(fact_key ORDER BY fact_key),'{}') FROM choices WHERE rank=(SELECT min(rank) FROM choices)`,
		a.Source, a.Thread, a.Actor, i.Key, needle).Scan(&keys)
	if err != nil {
		return "", err
	}
	if len(keys) == 0 {
		return "没有找到自己的这条私聊记忆。", nil
	}
	if i.Kind == "resume" && len(keys) > 1 {
		return "匹配到多条记忆，请指定名称，例如「" + keys[0] + "」。", nil
	}
	const resumeReply = "我会按这件事本身判断是否适合在群里提。"
	if i.Kind == "resume" {
		var restricted bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM memory_suppressions WHERE source_id=$1 AND thread_id=$2 AND subject=$3
			AND fact_key=$4 AND restriction='private')`, a.Source, a.Thread, a.Actor, keys[0]).Scan(&restricted)
		if err != nil || !restricted {
			return resumeReply, err
		}
	}
	if i.Kind == "private" {
		if _, err = tx.Exec(ctx, `INSERT INTO memory_suppressions(source_id,thread_id,subject,fact_key,restriction)
			SELECT $1,$2,$3,k,'private' FROM unnest($4::text[]) k ON CONFLICT DO NOTHING`, a.Source, a.Thread, a.Actor, keys); err != nil {
			return "", err
		}
		_, err = tx.Exec(ctx, `UPDATE user_memories SET visibility_level='private_only' WHERE source_id=$1 AND thread_id=$2
			AND subject=$3 AND fact_key=ANY($4::text[]) AND visibility='PRIVATE' AND active AND visibility_level='chat_shareable'`, a.Source, a.Thread, a.Actor, keys)
		return "以后只在私聊提这件事。", err
	}
	_, err = tx.Exec(ctx, `WITH lifted AS (DELETE FROM memory_suppressions WHERE source_id=$1 AND thread_id=$2 AND subject=$3
		AND fact_key=$4 AND restriction='private' RETURNING fact_key)
		UPDATE user_memories SET visibility_level='chat_shareable' FROM lifted WHERE source_id=$1 AND thread_id=$2 AND subject=$3
		AND user_memories.fact_key=lifted.fact_key AND visibility='PRIVATE' AND active AND bot_shareable AND visibility_level='private_only'`,
		a.Source, a.Thread, a.Actor, keys[0])
	return resumeReply, err
}

func retireMemoryFact(ctx context.Context, tx pgx.Tx, a AccessScope, key string) error {
	if _, err := tx.Exec(ctx, `INSERT INTO memory_hidden_events
		SELECT DISTINCT me.event_id FROM memory_evidence me JOIN user_memories m ON m.id=me.memory_id
		WHERE m.source_id=$1 AND m.thread_id=$2 AND m.subject=$3 AND m.fact_key=$4 AND m.active ON CONFLICT DO NOTHING`, a.Source, a.Thread, a.Actor, key); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE user_memories SET active=false,body='',card='{}',valid_to=now()
		WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND fact_key=$4 AND active`, a.Source, a.Thread, a.Actor, key)
	return err
}

func insertNote(ctx context.Context, tx pgx.Tx, a AccessScope, visibility string, n memory.Note, event string, epoch int64) error {
	// Reserve a hot slot even when the embedding service or the night job is offline.
	// Deferred originals remain authorized, searchable and eligible for later clustering.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,605))`, a.Thread+":"+a.Actor); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `WITH overflow AS (
		SELECT id FROM user_memories WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND active
		AND visibility IN ('PRIVATE','GROUP_ONLY') AND coalesce(trajectory_state,'candidate')='candidate'
		AND NOT EXISTS(SELECT FROM user_memories WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND visibility=$4 AND fact_key=$5 AND active)
		ORDER BY valid_from DESC,id DESC OFFSET 79)
		UPDATE user_memories m SET trajectory_state='deferred' FROM overflow o WHERE m.id=o.id`, a.Source, a.Thread, a.Actor, visibility, n.Key); err != nil {
		return err
	}
	card, err := json.Marshal(n.Card)
	if err != nil {
		return err
	}
	shareable := n.Public || visibility == "GROUP_ONLY"
	_, err = tx.Exec(ctx, `WITH f AS (
  INSERT INTO user_memories(source_id,thread_id,subject,fact_key,body,visibility,external_allowed,revision,source_event_id,bot_shareable,visibility_level,note_format,memory_type,card,trajectory_state)
  VALUES($1,$2,$3,$4,$5,$6,true,$7,$8,$9,CASE WHEN $9 AND NOT EXISTS(SELECT FROM memory_suppressions
       WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND fact_key=$4 AND restriction='private')
       THEN 'chat_shareable' ELSE 'private_only' END,$10,$11,$12,CASE WHEN $13 THEN 'candidate' END)
  ON CONFLICT DO NOTHING RETURNING id
 ), evidence AS (
   SELECT id FROM f UNION ALL SELECT id FROM memory_fact_contents WHERE source_id=$1 AND thread_id=$2 AND subject=$3
   AND fact_key=$4 AND full_body=$5 AND visibility=$6 AND active
 ) INSERT INTO memory_evidence(memory_id,event_id) SELECT id,$8 FROM evidence ON CONFLICT DO NOTHING`, a.Source, a.Thread, a.Actor, n.Key, n.Body, visibility, epoch, event, shareable, n.Format, n.Kind, card, n.FromTrajectory)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO memory_relations(source_id,thread_id,subject) VALUES($1,$2,$3)
   ON CONFLICT(source_id,thread_id,subject) DO UPDATE SET updated_at=now()`, a.Source, a.Thread, a.Actor)
	return err
}
func editArtifact(ctx context.Context, tx pgx.Tx, a AccessScope, event string, i memory.Intent) (string, error) {
	if i.Kind == "file" {
		id, err := saveArtifact(ctx, tx, a, i.Key, i.Value, event, false, false)
		if errors.Is(err, errArtifact) {
			return "请提供 .txt 或 .md 文件名及不超过 16 KiB 的文本，或先清理旧资料。", nil
		}
		return "已保存临时资料 " + strconv.FormatInt(id, 10) + "，可用「查看资料：" + strconv.FormatInt(id, 10) + "」。", err
	}
	id, err := strconv.ParseInt(i.Key, 10, 64)
	if err != nil || id < 1 {
		return "请填写资料编号。", nil
	}
	if i.Kind == "delete" {
		if _, err = bumpMemory(ctx, tx); err != nil {
			return "", err
		}
	}
	var body, name string
	err = tx.QueryRow(ctx, `SELECT d.name,d.body FROM memory_artifacts d JOIN memory_collections c ON c.id=d.collection_id
    WHERE d.id=$1 AND c.source_id=$2 AND ((c.thread_id=$3 AND c.owner_id=$4) OR ($5 AND c.scope='BOT_PUBLIC'))
    AND (d.expires_at IS NULL OR d.expires_at>now()) FOR UPDATE OF d`, id, a.Source, a.Thread, a.Actor, i.Kind == "read").Scan(&name, &body)
	if errors.Is(err, pgx.ErrNoRows) {
		return "当前会话没有这份资料，或资料已到期。", nil
	}
	if err != nil {
		return "", err
	}
	switch i.Kind {
	case "read":
		return name + "：\n" + memory.Bound(body, 1800), nil
	case "keep":
		_, err = tx.Exec(ctx, `UPDATE memory_artifacts SET expires_at=NULL,version=version+1 WHERE id=$1`, id)
		return "已保存到这个会话。", err
	default:
		_, err = tx.Exec(ctx, `DELETE FROM memory_artifacts WHERE id=$1`, id)
		return "已删除资料。", err
	}
}
