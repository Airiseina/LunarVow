package store

import (
	"context"
	"sort"
	"strings"
	"time"

	"lunarvow/internal/memory"
	"lunarvow/internal/model"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
)

// Merge only at DM prompt assembly. Group and cold summary readers never see this window.
func (s *QQStore) mergeFriendHistory(ctx context.Context, t *Turn, history []model.Message) ([]model.Message, error) {
	rows, err := s.Pool.Query(ctx, `SELECT h.id::text,h.role,left(h.body,1600),h.received_at,b.platform,m.attachments
 FROM (`+gatewayTimeline+`) h JOIN platform_identity_bindings b ON b.gateway_source_id=h.source_id AND b.external_user_id=h.peer_id
 JOIN channel_messages m ON m.event_id=h.id AND m.source_id=h.source_id
 JOIN qq_relations r ON r.source_id=b.qq_source_id AND r.actor_id=b.qq_actor_id
 WHERE b.qq_source_id=$1 AND b.qq_actor_id=$2 AND b.status='approved' AND r.score>=60 AND NOT h.revoked
 AND h.id<>$3 AND h.received_at<=$4 AND (h.body<>'' OR h.role='user' AND m.attachments <> '[]'::jsonb) AND NOT EXISTS(SELECT FROM memory_hidden_events mh WHERE mh.event_id=h.id)
 ORDER BY h.received_at DESC LIMIT 20`, s.SourceID, t.Message.Actor, t.Event, t.received)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var extra []model.Message
	for rows.Next() {
		var m model.Message
		var attachments []byte
		if err = rows.Scan(&m.EventID, &m.Role, &m.Text, &m.Timestamp, &m.Channel, &attachments); err != nil {
			return nil, err
		}
		if m.Role == "user" {
			m.Text = ChannelMessageText(m.Text, attachments)
		}
		m.Kind = "dialogue"
		m.OriginalText = m.Text
		extra = append(extra, m)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(extra) == 0 && t.EventKind != "gateway_dm" {
		return history, nil
	}
	for i := range history {
		history[i].Channel = "qq"
		if history[i].OriginalText != "" {
			history[i].Text = history[i].OriginalText
		}
	}
	all := append(history, extra...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].Timestamp.Before(all[j].Timestamp) })
	return all[max(0, len(all)-20):], nil
}

// GatewayContextCurrent checks the exact QQ identity and its scoped memory
// epoch in one snapshot, without holding a transaction across delivery.
func (s *Store) GatewayContextCurrent(ctx context.Context, source, peer, binding string, epoch int64) (bool, error) {
	var current bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1`+eligibleBinding+`
 AND b.id=$3 AND EXISTS(SELECT FROM sources s JOIN threads t ON t.logical_key='qq:'||s.account_id||':dm:'||b.qq_actor_id
 WHERE s.id=b.qq_source_id AND memory_epoch(s.id,t.id,b.qq_actor_id)=$4))`, source, peer, binding, epoch).Scan(&current)
	return current, err
}

// Gateway turns do not own a QQ turns row. Reuse the QQ readers without writing QQ turn dependencies.
func (s *QQStore) GatewayContext(ctx context.Context, b PlatformBinding, event, text string) ([]model.Message, error) {
	db := Store{Pool: s.Pool}
	current, err := db.ApprovedGatewayBinding(ctx, b.GatewaySourceID, b.ExternalUserID)
	if err != nil {
		return nil, err
	}
	if current == nil || current.ID != b.ID || current.QQSourceID != s.SourceID || current.QQActorID != b.QQActorID {
		return nil, nil
	}
	if s.Memory.Resolve != nil {
		copy := *s
		copy.Memory, err = s.Memory.Resolve(ctx)
		if err != nil {
			return nil, err
		}
		s = &copy
	}
	thread, err := s.ensureFriendThread(ctx, b.QQActorID)
	if err != nil {
		return nil, err
	}
	a := AccessScope{Source: s.SourceID, Thread: thread, Actor: b.QQActorID, Kind: "dm", Event: event}
	epoch, err := currentMemory(ctx, s.Pool, a, false)
	if err != nil {
		return nil, err
	}
	t := &Turn{Thread: thread, Event: event, EventKind: "gateway_dm", Message: qq.Message{Kind: "dm", Actor: a.Actor, Text: text}, received: time.Now()}
	err = s.Pool.QueryRow(ctx, `SELECT e.received_at,coalesce((SELECT max(seq) FROM events WHERE thread_id=$1 AND received_at<=e.received_at),0) FROM events e JOIN channel_messages m ON m.event_id=e.id WHERE e.id=$2 AND m.source_id=$3 AND m.peer_id=$4 AND NOT m.revoked`, thread, event, b.GatewaySourceID, b.ExternalUserID).Scan(&t.received, &t.Watermark)
	if err != nil {
		return nil, err
	}
	hot, err := s.readChatHistory(ctx, t, 0, true)
	if err != nil {
		return nil, err
	}
	history, err := s.mergeFriendHistory(ctx, t, hot.messages)
	if err != nil {
		return nil, err
	}
	nav, err := s.memoryOpening(ctx, a)
	if err != nil {
		return nil, err
	}
	session := &model.ChatContext{CurrentPlatform: current.Platform, MemoryEpoch: epoch, EventKind: "gateway_dm", EventID: event, ActorScore: current.Score, Score: current.Score, ActorFriend: true, Navigation: memory.Bound(strings.Join(nav, "\n"), 1500)}
	result := []model.Message{{Kind: "settings", Context: session}}
	add := func(tag, source, body string) {
		if body != "" {
			result = append(result, model.Message{Role: "user", Kind: "context", Text: prompt.Background(tag, source, "internal", body)})
		}
	}
	// AssembleChat inserts session.Navigation into the persona prefix.
	if text != "" && !memory.Greeting(text) {
		var vector []float32
		query := contextualMemoryQuery(history, text)
		facts, lines, e := s.recall(ctx, a, query, epoch, &vector)
		if e != nil {
			return nil, e
		}
		body, _ := memoryFactsContext(facts[:min(5, len(facts))], a.Actor)
		add("memory_facts", "bot_memory_l1", body)
		add("memory_graph_raptor", "bot_memory_l2", strings.Join(lines[:min(3, len(lines))], "\n"))
		episodes, e := s.recallEpisodes(ctx, a, query, vector)
		if e != nil {
			return nil, e
		}
		for _, ep := range episodes {
			add("memory_episodes", "bot_memory_l0", ep.Label+"\n"+ep.Summary)
		}
		docs, e := s.documents(ctx, a, text, vector)
		if e != nil {
			return nil, e
		}
		for _, doc := range docs {
			add("knowledge_base", "admin_kb", doc.Body)
		}
	}
	if !s.MemoryCurrent(ctx, thread, a.Actor, epoch) {
		return nil, context.Canceled
	}
	return append(result, history...), nil
}
