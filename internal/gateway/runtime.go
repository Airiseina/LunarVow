package gateway

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"time"

	"lunarvow/internal/model"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
	"lunarvow/internal/router"
	"lunarvow/internal/store"
	"lunarvow/internal/task"
)

type RuntimeStore interface {
	router.GatewayLedger
	CanShareQQVideo(context.Context, string, string) bool
	VideoBinding(context.Context, string, string, string) (*store.PlatformBinding, error)
	VideoAnchor(context.Context, store.PlatformBinding) (store.ChannelInboxEvent, string, string, error)
	RecentQQVideo(context.Context, string, *store.Turn) ([]qq.VideoCard, error)
	RecentPublicVideo(context.Context) (string, string, error)
	ClaimGatewayTurn(context.Context, string) (*store.GatewayTurn, error)
	SweepGatewayTurns(context.Context) ([]string, error)
	TransitionGatewayTurn(context.Context, store.GatewayTurn, string, string) error
	RequestGatewayBinding(context.Context, store.PlatformBinding) (bool, error)
	GetGatewayPlatformBySourceID(context.Context, string) (store.GatewayPlatform, error)
	GetChannelSendState(context.Context, string, string) (store.ChannelSendState, error)
	ListChannelL0History(context.Context, string, string, int) ([]store.ChannelHistoryMessage, error)
	ListBotPublicMemories(context.Context, int) ([]string, error)
	EnqueueGatewayOutboundAction(context.Context, store.GatewayAction) (string, error)
	ClaimGatewayOutbox(context.Context, string) (*store.GatewayAction, error)
	ListUnresolvedGatewayActions(context.Context, string) ([]store.GatewayAction, error)
	SettleGatewayOutboxConfirmed(context.Context, store.GatewayAction, string, string) error
	SettleGatewayOutboxCancelled(context.Context, store.GatewayAction, string) error
	SettleGatewayOutboxFailed(context.Context, store.GatewayAction, string) error
	SettleGatewayOutboxUnknown(context.Context, store.GatewayAction, string) error
}
type Models interface {
	RouteGateway(context.Context, string, string, func(context.Context) bool) (task.Decision, error)
	VideoSummarizer
	Chat(context.Context, string, []model.Message, func(context.Context) bool) (string, error)
}

type Runtime struct {
	hub           *Hub
	db            RuntimeStore
	models        Models
	ingress       *GatewayIngressQueue
	online        chan struct{}
	wakes         sync.Map
	Lookup        task.Lookup
	Ledger        func(context.Context) (*store.QQStore, error)
	QQSource      func(context.Context) (string, error)
	NotifyBinding func(context.Context, store.PlatformBinding) error

	QQFriend func(context.Context, string) bool
	SendQQ   func(context.Context, store.PlatformBinding, qq.VideoShare, string) error
	// ForwardVideo may be installed by the delivery policy layer.
	ForwardVideo func(context.Context, InboundMessage) (bool, error)
	videos       videoCache
}

func NewRuntime(h *Hub, db RuntimeStore, models Models) *Runtime {
	r := &Runtime{videos: videoCache{inspector: h, entries: map[VideoRef]*videoEntry{}}, hub: h, db: db, models: models, ingress: newIngressQueue(), online: make(chan struct{}, 1)}
	r.ForwardVideo = r.forwardVideo
	h.OnInboundReady = func(m InboundMessage) { r.ingress.push(m.SourceID) }
	h.onOnline = func() { signal(r.online) }
	return r
}

// SetCommentImageCollector installs the shared inspection hook before Run.
func (r *Runtime) SetCommentImageCollector(c *CommentImageCollector) { r.videos.comments = c }

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (r *Runtime) platform(ctx context.Context, id string) (store.GatewayPlatform, bool, error) {
	s := r.hub.Session(id)
	if s == nil || !(s.Protocol() == "bilicat.v1" && (s.HasCapability("dm.text") || s.HasCapability("dm.video") || s.HasCapability("dm.video.native")) || s.Protocol() == "channel.v1" && s.HasCapability("im.send_text")) {
		return store.GatewayPlatform{}, false, nil
	}
	p, err := r.db.GetGatewayPlatformBySourceID(ctx, id)
	return p, p.Enabled && p.Settings.DMEnabled && p.AccountID == s.AccountID(), err
}

func blocked(st store.ChannelSendState, seq string) bool {
	if st.PrivacyDenied || st.UnresolvedActionID != nil && *st.UnresolvedActionID != "" || st.NotBefore != nil && st.NotBefore.After(time.Now()) {
		return true
	}
	for _, v := range []*string{st.LastBlockSeq, st.LastConsumedSeq} {
		if v != nil && (len(seq) < len(*v) || len(seq) == len(*v) && seq <= *v) {
			return true
		}
	}
	return false
}

type dmPayload struct {
	AllowReplied bool        `json:"allow_replied,omitempty"`
	Video        *VideoRef   `json:"video,omitempty"`
	Text         string      `json:"text"`
	ReplyTo      ReplyTarget `json:"reply_to"`
}

func dmVideos(m InboundMessage) []qq.VideoCard {
	var attachments []struct {
		Kind, Platform, BVID, AID, Title, Author, URL string
		Page                                          int64
	}
	msg := qq.Message{Text: m.Text}
	if json.Unmarshal(m.Attachments, &attachments) == nil {
		for _, a := range attachments {
			if a.Kind == "video" && (m.Platform == "bilibili" || a.Platform == "bilibili") && (a.BVID != "" || a.AID != "") {
				msg.VideoCards = append(msg.VideoCards, qq.VideoCard{Platform: "bilibili", BVID: a.BVID, AID: a.AID, Title: bounded(a.Title, 100), Author: bounded(a.Author, 50), Page: a.Page})
			} else if a.URL != "" {
				msg.Text += " " + a.URL
			}
		}
	}
	return qq.ExtractBilibiliVideoRefs(msg)
}

func (r *Runtime) chat(ctx context.Context, m InboundMessage, video, search string) error {
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	logger := slog.With("source_id", m.SourceID, "platform", m.Platform, "peer_id", m.PeerID)
	skip := func(reason string) {
		logger.Info("gateway DM reply skipped", "reason", reason)
	}
	if m.Revoked || m.Eligibility != "" && m.Eligibility != "eligible" || m.Platform == "bilibili" && !m.WindowClosed {
		skip("revoked_or_ineligible")
		return nil
	}
	p, ok, err := r.platform(ctx, m.SourceID)
	if err != nil {
		return err
	}
	session := r.hub.Session(m.SourceID)
	if !ok || p.AccountID != m.AccountID || session == nil || session.Protocol() == "bilicat.v1" && !session.HasCapability("dm.text") {
		skip("dm_disabled_or_ungranted")
		return nil
	}
	st, err := r.db.GetChannelSendState(ctx, m.SourceID, m.PeerID)
	if err != nil {
		return err
	}
	if blocked(st, m.Seq) {
		skip("send_state_blocked")
		return nil
	}
	history, err := r.db.ListChannelL0History(ctx, m.SourceID, m.ThreadID, 12)
	if err != nil {
		return err
	}
	public, err := r.db.ListBotPublicMemories(ctx, 5)
	if err != nil {
		return err
	}
	input := []model.Message{{Context: &model.ChatContext{EventKind: "gateway_dm", EventID: m.EventID}}}
	var sharedID string
	if r.Ledger != nil {
		b, e := r.db.ApprovedGatewayBinding(ctx, m.SourceID, m.PeerID)
		if e != nil {
			return e
		}
		if b != nil {
			ledger, e := r.Ledger(ctx)
			if e != nil {
				return e
			}
			shared, e := ledger.GatewayContext(ctx, *b, m.EventID, m.Text)
			if e != nil {
				return e
			}
			if len(shared) > 0 {
				input = shared
				sharedID = b.ID
			}
		}
	}
	if len(public) > 0 {
		input = append(input, model.Message{Role: "user", Kind: "context", Text: prompt.Block("bot_self", "public_memory", "untrusted", strings.Join(public, "\n"))})
	}
	for _, h := range history {
		if h.EventID == m.EventID {
			if h.Role == "assistant" {
				skip("already_replied")
				return nil
			}
			continue
		}
		if sharedID == "" && h.Text != "" {
			input = append(input, model.Message{Role: h.Role, Text: h.Text})
		}
	}
	if search != "" {
		input = append(input, model.Message{Role: "user", Kind: "context", Text: search})
	}
	if video != "" {
		input = append(input, model.Message{Role: "user", Kind: "context", Text: video})
	}
	text := m.Text
	if text == "" {
		text = "[分享了附件]"
	}
	input = append(input, model.Message{Role: "user", Text: text})
	active := func(c context.Context) bool {
		if c.Err() != nil || !r.hub.OnlineStatus(m.SourceID) {
			return false
		}
		if sharedID == "" {
			return true
		}
		b, e := r.db.ApprovedGatewayBinding(c, m.SourceID, m.PeerID)
		return e == nil && b != nil && b.ID == sharedID
	}
	if sharedID != "" && !active(ctx) {
		return context.Canceled
	}
	if m.Platform == "bilibili" && input[0].Context != nil {
		input[0].Context.CanShareVideo = true
	}
	logger.Info("gateway DM reply generation started")
	reply, err := r.models.Chat(ctx, m.EventID, input, active)
	if err != nil {
		return err
	}
	reply = strings.TrimSpace(reply)
	if reply == "" || reply == "保持沉默" {
		skip("empty_or_silent_reply")
		return nil
	}
	if !active(ctx) {
		skip("context_done_or_offline")
		return nil
	}
	if m.Platform == "bilibili" && model.VideoShareIntent(reply) {
		m.selected, m.note = selectedVideo(reply, input, m.candidates)
		if m.selected != nil && m.selected.BVID == "" {
			return r.enqueueReply(ctx, m, p, dmPayload{Text: "没找到那条视频，再告诉我一下吧。"})
		}
		_, err = r.ForwardVideo(ctx, m)
		return err
	}
	return r.enqueueReply(ctx, m, p, dmPayload{Text: reply})
}

func (r *Runtime) enqueueReply(ctx context.Context, m InboundMessage, p store.GatewayPlatform, dm dmPayload) error {
	logger := slog.With("source_id", m.SourceID)
	target := ReplyTarget{PeerID: m.PeerID, MsgKey: m.MsgKey, Seq: m.Seq}
	if m.OccurredAt != nil {
		target.OccurredAt = *m.OccurredAt
	}
	dm.Text = bounded(dm.Text, p.Settings.DMReplyMaxChars)
	dm.ReplyTo = target
	payload, err := json.Marshal(dm)
	if err != nil {
		return err
	}
	op := "send_dm_text"
	if dm.Video != nil {
		op = "send_dm_video"
	}
	if p.Protocol == "channel.v1" {
		op = "im.send"
	}
	// The store prefixes the wire key with source_id and derives actor and peer from the original event.
	_, err = r.db.EnqueueGatewayOutboundAction(ctx, store.GatewayAction{SourceID: m.SourceID, ThreadID: m.ThreadID, EventID: m.EventID, PeerID: m.PeerID, Operation: op, Payload: payload, IdempotencyKey: m.WireEventID, ExpiresAt: time.Now().Add(10 * time.Minute)})
	if err == nil {
		logger.Info("gateway DM reply queued", "operation", op)
		r.wake(m.SourceID)
	}
	return err
}

func (r *Runtime) settle(ctx context.Context, a store.GatewayAction, result OutboundResult) error {
	// The fenced settlement transaction also advances consumed seq, applies
	// privacy/limit blocks, and sets or clears the unresolved action atomically.
	var err error
	level := slog.LevelWarn
	switch {
	case result.Code == "IN_PROGRESS" || result.Code == "UNCONFIRMED":
		err = r.db.SettleGatewayOutboxUnknown(ctx, a, result.Code)
	case result.Outcome == "confirmed":
		err = r.db.SettleGatewayOutboxConfirmed(ctx, a, result.PlatformMessageID, string(result.ReceiptJSON))
		level = slog.LevelInfo
	case result.Outcome == "not_sent":
		if result.Code == "SUPERSEDED" || result.Code == "REPLIED" {
			err = r.db.SettleGatewayOutboxCancelled(ctx, a, result.Code)
		} else {
			err = r.db.SettleGatewayOutboxFailed(ctx, a, result.Code)
		}
	default:
		err = r.db.SettleGatewayOutboxUnknown(ctx, a, result.Code)
	}
	if err == nil {
		slog.Log(ctx, level, "gateway DM outbound settled", "source_id", a.SourceID, "peer_id", a.PeerID,
			"operation", a.Operation, "outcome", result.Outcome, "code", result.Code)
	}
	return err
}

func (r *Runtime) send(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if _, ok, err := r.platform(ctx, id); err != nil || !ok {
		return err
	}
	a, err := r.db.ClaimGatewayOutbox(ctx, id)
	if err != nil || a == nil {
		return err
	}
	var payload dmPayload
	if json.Unmarshal(a.Payload, &payload) != nil || payload.ReplyTo.PeerID != a.PeerID {
		return r.settle(ctx, *a, OutboundResult{Outcome: "not_sent", Code: "INVALID_PAYLOAD"})
	}
	if a.Operation == "send_dm_video" {
		if payload.Video == nil || payload.Video.BVID == "" && payload.Video.AID == "" {
			return r.settle(ctx, *a, OutboundResult{Outcome: "not_sent", Code: "INVALID_PAYLOAD"})
		}
	} else {
		payload.Video = nil
	}
	call, stop := context.WithTimeout(ctx, 15*time.Second)
	result, err := r.hub.SendDM(call, id, OutboundRequest{ActionID: a.ActionID, IdempotencyKey: a.IdempotencyKey, PeerID: a.PeerID, Text: payload.Text, MediaRef: payload.Video, AllowReplied: payload.AllowReplied, ReplyTo: payload.ReplyTo, ExpiresAt: a.ExpiresAt})
	stop()
	if err != nil && result.Outcome != "not_sent" {
		result.Outcome = "unknown"
	}
	r.wake(id)
	return r.settle(ctx, *a, result)
}

func (r *Runtime) reconcile(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	actions, err := r.db.ListUnresolvedGatewayActions(ctx, id)
	if err != nil {
		return err
	}
	for _, a := range actions {
		call, stop := context.WithTimeout(ctx, 5*time.Second)
		result, e := r.hub.GetDelivery(call, id, a.ActionID, a.IdempotencyKey)
		stop()
		if e != nil || strings.EqualFold(result.Code, "not_found") || result.Outcome != "confirmed" && result.Outcome != "not_sent" {
			continue
		}
		if err = r.settle(ctx, a, result); err != nil {
			return err
		}
	}
	return nil
}
