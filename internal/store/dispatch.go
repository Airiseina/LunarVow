package store

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
	"lunarvow/internal/qq"
	"lunarvow/internal/task"
)

type taskReply struct {
	Ticket, Revision int64
	Part             int
	Kind             string
	MemoryEpoch      int64
	Proactive        string
	MediaID          int64
	MediaVersion     int64
}

func assign(ctx context.Context, tx pgx.Tx, event, actor, handler string, ticket int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO event_assignments(event_id,intent_part,actor_id,handler,ticket_id)
        VALUES($1,0,$2,$3,NULLIF($4::bigint,0))
        ON CONFLICT(event_id,intent_part) DO UPDATE SET handler=EXCLUDED.handler,ticket_id=EXCLUDED.ticket_id`, event, actor, handler, ticket)
	return err
}

type ChatIngress struct {
	LookupEnabled bool
	AdminID       string
	Roster        qq.GroupRoster
}

func (s *QQStore) dispatch(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread string, in ChatIngress) error {
	text := strings.TrimSpace(m.Text)
	if text == "" {
		for _, seg := range m.Segments {
			if seg.Type == "image" {
				if err := s.assignTopic(ctx, tx, m, event, thread); err != nil {
					return err
				}
				if err := assign(ctx, tx, event, m.Actor, "chat", 0); err != nil {
					return err
				}
				return s.acceptChat(ctx, tx, m, event, thread)
			}
		}
		return nil
	}
	if m.Kind == "dm" && !m.Anonymous && in.AdminID != "" && m.Actor == in.AdminID {
		if handled, err := s.adminParticipation(ctx, tx, m, event, thread, text); handled || err != nil {
			return err
		}
	}
	if strings.HasPrefix(text, "收藏表情：") && !m.Anonymous && in.AdminID != "" && m.Actor == in.AdminID &&
		(m.Kind == "dm" || m.Kind == "group" && m.Mentioned) {
		return s.bookmarkSticker(ctx, tx, m, event, thread, strings.TrimSpace(strings.TrimPrefix(text, "收藏表情：")))
	}
	if handled, err := s.participationIntent(ctx, tx, m, event, thread, text); handled || err != nil {
		return err
	}
	i, isMemory := memory.Parse(text)
	if memory.LocalOnly(text) {
		if err := assign(ctx, tx, event, m.Actor, "clarification", 0); err != nil {
			return err
		}
		return s.enqueue(ctx, tx, m, event, thread, "", "这句话只留在本地对话记录里。", nil)
	}
	if isMemory && i.Kind != "extract" {
		if err := assign(ctx, tx, event, m.Actor, "clarification", 0); err != nil {
			return err
		}
		var epoch int64
		var err error
		if i.Kind == "read" || i.Kind == "read_fact" {
			epoch, err = currentMemory(ctx, tx, s.scope(thread, m), true)
			if err != nil {
				return err
			}
		}
		reply, err := s.memoryIntent(ctx, tx, m, event, thread, i)
		if err != nil {
			return err
		}
		return s.enqueue(ctx, tx, m, event, thread, "", reply, nil, taskReply{MemoryEpoch: epoch})
	}
	if err := s.observeMemory(ctx, tx, s.scope(thread, m), event, text); err != nil {
		return err
	}
	word := strings.Fields(text)[0]
	if word == "/bot" || word == "/task" || word == "/status" || word == "/cancel" || word == "/memory" {
		// No user-facing task commands. Identity comes from the OneBot envelope.
		if text == "/bot status" && in.AdminID != "" && m.Actor == in.AdminID && m.Kind == "dm" && !m.Anonymous {
			status := "服务正常。联网查询未启用。"
			if in.LookupEnabled {
				status = "服务正常。联网查询已启用。"
			}
			return s.enqueue(ctx, tx, m, event, thread, "", status, nil)
		}
		return assign(ctx, tx, event, m.Actor, "clarification", 0)
	}
	control := text == "停止回复" || text == "回复进度"
	if !control {
		if err := s.assignTopic(ctx, tx, m, event, thread); err != nil {
			return err
		}
	}
	if !in.LookupEnabled || m.Anonymous || control || !task.MayNeedLookup(text) {
		if err := assign(ctx, tx, event, m.Actor, "chat", 0); err != nil {
			return err
		}
		return s.acceptChat(ctx, tx, m, event, thread)
	}
	if err := assign(ctx, tx, event, m.Actor, "router", 0); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO jobs(kind,owner_kind,owner_id,status,max_attempts,dedup_key)
            VALUES('chat_lookup_route','event',$1,'queued',2,$2) ON CONFLICT(dedup_key) DO NOTHING`, event, "chat-route:"+event)
	return err
}
