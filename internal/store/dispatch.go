package store

import (
	"context"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
	"lunarvow/internal/task"
)

type taskReply struct {
	Video            *qq.VideoShare
	Ticket, Revision int64
	Part             int
	Kind             string
	MemoryEpoch      int64
	Proactive        string
	MediaID          int64
	MediaVersion     int64
	PokeTarget       string
}

func assign(ctx context.Context, tx pgx.Tx, event, actor, handler string, ticket int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO event_assignments(event_id,intent_part,actor_id,handler,ticket_id)
        VALUES($1,0,$2,$3,NULLIF($4::bigint,0))
        ON CONFLICT(event_id,intent_part) DO UPDATE SET handler=EXCLUDED.handler,ticket_id=EXCLUDED.ticket_id`, event, actor, handler, ticket)
	return err
}

type ChatIngress struct {
	BotName       string // Group card read before the database transaction.
	LookupEnabled bool
	AdminID       string
	Roster        qq.GroupRoster
}

func (s *QQStore) dispatch(ctx context.Context, tx pgx.Tx, m qq.Message, event, thread string, in ChatIngress) error {
	text := strings.TrimSpace(m.Text)
	if text == "" {
		for _, seg := range m.Segments {
			if seg.Type == "bilibili_video" || seg.Type == "poke" || seg.Type == "image" || seg.Type == "mface" || seg.Type == "face" || seg.Type == "forward" && seg.Data["id"] != "" {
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
	if isAdminDM(m, in) {
		if handled, err := s.adminParticipation(ctx, tx, m, event, thread, text); handled || err != nil {
			return err
		}
		if body, ok := stickerBookmarkText(text); ok {
			return s.bookmarkSticker(ctx, tx, m, event, thread, body)
		}
	}
	if err := s.observeMemory(ctx, tx, s.scope(thread, m), event, text); err != nil {
		return err
	}
	if err := s.assignTopic(ctx, tx, m, event, thread); err != nil {
		return err
	}
	slog.InfoContext(ctx, "对话分流与话题已确定", "event", event, "thread", thread, "lookup_enabled", in.LookupEnabled)
	if m.Kind == "dm" && task.MayNeedVideoFeed(text) || !in.LookupEnabled || m.Anonymous || !task.MayNeedLookup(text) {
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
