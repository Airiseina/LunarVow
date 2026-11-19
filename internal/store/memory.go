package store

import (
	"context"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
	"lunarvow/internal/qq"
)

type AccessScope struct{ Source, Thread, Actor, Kind, Group string }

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
	if i.Kind == "extract" {
		if _, _, ok := memory.Extract(i.Value); !ok {
			return "请给出一句明确的偏好，例如「允许模型提炼：我喜欢星露谷」。", nil
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM jobs j JOIN events e ON e.id=j.owner_id WHERE e.thread_id=$1
		     AND j.kind='a5_extract' AND j.status IN ('queued','running')`, thread).Scan(&n); err != nil {
			return "", err
		}
		if n >= 4 {
			return "当前会话的记忆提炼已在排队，请稍后再试。", nil
		}
		_, err := tx.Exec(ctx, `INSERT INTO jobs(kind,owner_kind,owner_id,status,max_attempts,dedup_key)
		     VALUES('a5_extract','event',$1,'queued',1,$2)`, event, "memory-extract:"+event)
		return "已排队提炼；通过后只作为本地记忆保存。", err
	}
	if i.Kind == "file" || i.Kind == "read" || i.Kind == "keep" || i.Kind == "delete" {
		return editArtifact(ctx, tx, a, event, i)
	}
	if i.Key == "" || len([]rune(i.Key)) > 50 {
		return "请填写不超过 50 字的记忆名称。", nil
	}
	if i.Kind == "share" && (m.Kind != "dm" || !qq.ID(i.Group).Positive()) {
		return "请在好友私聊使用「分享记忆：名称=群号」。", nil
	}
	if i.Kind == "unshare" && m.Kind != "dm" {
		return "请在好友私聊撤回自己的共享。", nil
	}
	if i.Kind == "read_fact" {
		var value string
		err := tx.QueryRow(ctx, `SELECT body FROM memories WHERE source_id=$1 AND subject=$3 AND fact_key=$4 AND active AND
      ((thread_id=$2 AND visibility IN ('PRIVATE','GROUP_ONLY')) OR (visibility='SHAREABLE' AND $5<>'' AND allowed_group=$5))
      ORDER BY (visibility='SHAREABLE'),id DESC LIMIT 1`, a.Source, a.Thread, a.Actor, i.Key, a.Group).Scan(&value)
		if errors.Is(err, pgx.ErrNoRows) {
			return "本会话没有这条记忆。", nil
		}
		return "记忆「" + i.Key + "」：" + value, err
	}
	if (i.Kind == "put" || i.Kind == "correct") && (i.Value == "" || len(i.Value) > 1200) {
		return "请填写要保存的内容（最长 1200 字节）。", nil
	}
	// Even local edits invalidate a conservative shared epoch. Bound edits so a
	// single sender cannot continuously revoke other conversations' replies.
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
	epoch, err := bumpMemory(ctx, tx)
	if err != nil {
		return "", err
	}
	if i.Kind == "share" {
		var n int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM memories WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND fact_key=$4
		    AND visibility='SHAREABLE' AND active`, a.Source, a.Thread, a.Actor, i.Key).Scan(&n); err != nil {
			return "", err
		}
		if n >= 16 {
			return "这条记忆的共享群数量已达上限。", nil
		}
		// Sharing is a separate, explicit authorization. The derivative inherits model-processing consent.
		tag, err := tx.Exec(ctx, `INSERT INTO memories(source_id,thread_id,subject,fact_key,body,visibility,allowed_group,external_allowed,revision,source_event_id)
      SELECT source_id,thread_id,subject,fact_key,body,'SHAREABLE',$5,external_allowed,$6,$7
      FROM memories WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND fact_key=$4 AND visibility='PRIVATE' AND active
      ON CONFLICT(source_id,thread_id,subject,fact_key,visibility,allowed_group) WHERE active DO NOTHING`, a.Source, a.Thread, a.Actor, i.Key, i.Group, epoch, event)
		if err != nil {
			return "", err
		}
		if tag.RowsAffected() == 0 {
			return "没有可新分享的私聊记忆，或该群已获准使用。", nil
		}
		return "已允许这个群在与你对话时使用这条记忆。", nil
	}
	if i.Kind == "unshare" {
		_, err = tx.Exec(ctx, `UPDATE memories SET active=false,body='',valid_to=now() WHERE source_id=$1 AND thread_id=$2 AND subject=$3
      AND fact_key=$4 AND visibility='SHAREABLE' AND active`, a.Source, a.Thread, a.Actor, i.Key)
		return "已撤回该记忆的群共享。", err
	}
	var previousExternal bool
	err = tx.QueryRow(ctx, `SELECT external_allowed FROM memories WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND fact_key=$4
   AND visibility IN ('PRIVATE','GROUP_ONLY') AND active`, a.Source, a.Thread, a.Actor, i.Key).Scan(&previousExternal)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if i.Kind != "forget" && !previousExternal {
		// A scoped cap keeps identity-card retrieval and storage predictable.
		var n int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM memories WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND active
    AND visibility IN ('PRIVATE','GROUP_ONLY') AND fact_key<>$4`, a.Source, a.Thread, a.Actor, i.Key).Scan(&n); err != nil {
			return "", err
		}
		if n >= 80 {
			return "记忆已满，请先忘记一条。", nil
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO memory_hidden_events
   SELECT DISTINCT me.event_id FROM memory_evidence me JOIN memories m ON m.id=me.memory_id
   WHERE m.source_id=$1 AND m.thread_id=$2 AND m.subject=$3 AND m.fact_key=$4 ON CONFLICT DO NOTHING`, a.Source, a.Thread, a.Actor, i.Key); err != nil {
		return "", err
	}
	if _, err = tx.Exec(ctx, `UPDATE memories SET active=false,body='',valid_to=now() WHERE source_id=$1 AND thread_id=$2 AND subject=$3
   AND fact_key=$4 AND active`, a.Source, a.Thread, a.Actor, i.Key); err != nil {
		return "", err
	}
	if i.Kind == "forget" {
		_, err = tx.Exec(ctx, `INSERT INTO memory_suppressions(source_id,thread_id,subject,fact_key) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, a.Source, a.Thread, a.Actor, i.Key)
		return "已忘记这条记忆并撤回其共享。", err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM memory_suppressions WHERE source_id=$1 AND thread_id=$2 AND subject=$3 AND fact_key=$4`, a.Source, a.Thread, a.Actor, i.Key); err != nil {
		return "", err
	}
	visibility := "PRIVATE"
	if m.Kind == "group" {
		visibility = "GROUP_ONLY"
	}
	external := i.External
	if err = insertMemory(ctx, tx, a, visibility, i.Key, i.Value, event, epoch, external); err != nil {
		return "", err
	}
	if external {
		return "已记住，允许在这个会话通过模型使用。", nil
	}
	return "已记住，仅在本地保存。", nil
}
func insertMemory(ctx context.Context, tx pgx.Tx, a AccessScope, visibility, key, body, event string, epoch int64, external bool) error {
	_, err := tx.Exec(ctx, `WITH f AS (
  INSERT INTO memories(source_id,thread_id,subject,fact_key,body,visibility,external_allowed,revision,source_event_id)
  VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT DO NOTHING RETURNING id
 ) INSERT INTO memory_evidence(memory_id,event_id) SELECT id,$9 FROM f`, a.Source, a.Thread, a.Actor, key, body, visibility, external, epoch, event)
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
