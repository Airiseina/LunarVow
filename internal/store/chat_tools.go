package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
)

type ChatToolJob struct {
	ID                                                        int64
	PluginID, TriggerID, ThreadID, ChatKind, GroupID, ActorID string
	PlatformMessageID, ReplyToMessageID, Text                 string
	Segments                                                  []qq.Segment
	RequireImage                                              bool
}

// matchChatAlias requires a word boundary, preserving any extra command arguments.
func matchChatAlias(text, alias string) (string, bool) {
	text = strings.TrimSpace(text)
	if text == alias {
		return "", true
	}
	if !strings.HasPrefix(text, alias) {
		return "", false
	}
	rest := text[len(alias):]
	r, _ := utf8.DecodeRuneInString(rest)
	if !unicode.IsSpace(r) {
		return "", false
	}
	return strings.TrimSpace(rest), true
}

// enqueueChatTool only reads/writes local state under the ingress transaction.
func (s *QQStore) enqueueChatTool(ctx context.Context, tx pgx.Tx, m qq.Message, p qq.Policy, thread string, friend bool) (bool, error) {
	if !friend || m.Anonymous || !p.CanSend(m.Kind, m.Group) || (m.Kind != "dm" && m.Kind != "group") {
		return false, nil
	}
	var eligible bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM qq_relations WHERE source_id=$1 AND actor_id=$2 AND score>=60)`, s.SourceID, m.Actor).Scan(&eligible); err != nil {
		return false, err
	}
	if !eligible {
		return false, nil
	}
	if m.Kind == "group" {
		if err := tx.QueryRow(ctx, `SELECT NOT coalesce(muted_until>now(),false) AND (score>=60 OR $2) FROM qq_group_activity WHERE thread_id=$1`, thread, m.Mentioned).Scan(&eligible); err != nil {
			return false, err
		}
		if !eligible {
			return false, nil
		}
	}
	rows, err := tx.Query(ctx, `SELECT plugin_id,chat_triggers FROM external_plugins WHERE enabled AND mode='http' AND granted_capabilities ? 'chat_tool' ORDER BY plugin_id ASC`)
	if err != nil {
		return false, err
	}
	var pluginID string
	var trigger PluginChatTrigger
	var args string
	found := false
	for rows.Next() {
		var id string
		var triggers []PluginChatTrigger
		if err = rows.Scan(&id, &triggers); err != nil {
			rows.Close()
			return false, err
		}
		for _, t := range triggers {
			if (m.Kind == "dm" && !t.AllowDM) || (m.Kind == "group" && !t.AllowGroup) {
				continue
			}
			for _, alias := range t.Aliases {
				if tail, ok := matchChatAlias(m.Text, alias); ok {
					pluginID, trigger, args, found = id, t, tail, true
					break
				}
			}
			if found {
				break
			}
		}
		if found {
			break
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil || !found {
		return false, err
	}
	segments := m.Segments
	if segments == nil {
		segments = []qq.Segment{}
	}
	raw, err := json.Marshal(segments)
	if err != nil {
		return false, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO plugin_chat_jobs(source_id,plugin_id,trigger_id,thread_id,dedup_key,chat_kind,group_id,actor_id,platform_message_id,reply_to_message_id,text_body,segments,require_image)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) ON CONFLICT(source_id,dedup_key) DO NOTHING`, s.SourceID, pluginID, trigger.ID, thread, m.DedupKey, m.Kind, m.Group, m.Actor, m.MessageID, m.ReplyID, args, raw, trigger.RequireImage)
	return err == nil, err
}

func (s *QQStore) ClaimChatToolJob(ctx context.Context, worker string, lease time.Duration) (*ChatToolJob, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	// Expired invocations are never replayed: their upstream or send outcome is unknown.
	if _, err = tx.Exec(ctx, `UPDATE plugin_chat_jobs SET state='failed',error_code='lease_expired',finished_at=now() WHERE source_id=$1 AND state='running' AND lease_until<=now()`, s.SourceID); err != nil {
		return nil, err
	}
	var j ChatToolJob
	err = tx.QueryRow(ctx, `UPDATE plugin_chat_jobs SET state='running',lease_owner=$2,lease_until=now()+$3*interval '1 second'
 WHERE id=(SELECT id FROM plugin_chat_jobs WHERE source_id=$1 AND state='queued' ORDER BY created_at,id FOR UPDATE SKIP LOCKED LIMIT 1)
 RETURNING id,plugin_id,trigger_id,thread_id::text,chat_kind,group_id,actor_id,platform_message_id,reply_to_message_id,text_body,segments,require_image`, s.SourceID, worker, lease.Seconds()).Scan(&j.ID, &j.PluginID, &j.TriggerID, &j.ThreadID, &j.ChatKind, &j.GroupID, &j.ActorID, &j.PlatformMessageID, &j.ReplyToMessageID, &j.Text, &j.Segments, &j.RequireImage)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, tx.Commit(ctx)
	}
	if err != nil {
		return nil, err
	}
	return &j, tx.Commit(ctx)
}

func (s *QQStore) CompleteChatToolJob(ctx context.Context, id int64, state, resultText, receiptID, errorCode string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE plugin_chat_jobs SET state=$3,result_text=$4,receipt_id=$5,error_code=$6,finished_at=now(),lease_owner=NULL,lease_until=NULL WHERE source_id=$1 AND id=$2 AND state='running' AND lease_until>now()`, s.SourceID, id, state, resultText, receiptID, errorCode)
	return err
}

func (s *QQStore) FindQuotedMessageSegments(ctx context.Context, threadID, platformMessageID string) ([]qq.Segment, bool, error) {
	var segments []qq.Segment
	err := s.Pool.QueryRow(ctx, `SELECT coalesce(c.segments,m.segments) FROM qq_messages m JOIN events e ON e.id=m.event_id LEFT JOIN conversation_messages_cold c ON c.event_id=m.event_id WHERE e.source_id=$1 AND e.thread_id=$2 AND m.platform_message_id=$3 ORDER BY e.seq DESC LIMIT 1`, s.SourceID, threadID, platformMessageID).Scan(&segments)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	return segments, err == nil, err
}

func (s *QQStore) GroupMuted(ctx context.Context, threadID string) (bool, error) {
	var muted bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM qq_group_activity g JOIN threads t ON t.id=g.thread_id JOIN sources s ON s.id=$1 WHERE g.thread_id=$2 AND t.logical_key='qq:'||s.account_id||':group:'||t.group_id AND g.muted_until>now())`, s.SourceID, threadID).Scan(&muted)
	return muted, err
}
