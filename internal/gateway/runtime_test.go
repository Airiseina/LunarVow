package gateway

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/model"
	"lunarvow/internal/store"
)

type dmFixture struct {
	*store.Store
	Models
	fakeSession
	t                       *testing.T
	state                   store.ChannelSendState
	action                  store.GatewayAction
	sent                    OutboundRequest
	result, delivery        OutboundResult
	pending                 bool
	settled, code, chatText string
	sends, checks           int
	replyLimit              int
}

func (f *dmFixture) Protocol() string  { return "bilicat.v1" }
func (f *dmFixture) AccountID() string { return "self" }
func (f *dmFixture) HasCapability(c string) bool {
	return c == "dm.text" || c == "dm.delivery" || c == "video.inspect"
}
func (f *dmFixture) SendDM(ctx context.Context, q OutboundRequest) (OutboundResult, error) {
	f.sends++
	f.sent = q
	return f.result, nil
}
func (f *dmFixture) GetDelivery(ctx context.Context, id, key string) (OutboundResult, error) {
	if id != f.action.ActionID || key != f.action.IdempotencyKey {
		f.t.Fatal(id, key)
	}
	f.checks++
	return f.delivery, nil
}
func (f *dmFixture) GetGatewayPlatformBySourceID(context.Context, string) (store.GatewayPlatform, error) {
	return store.GatewayPlatform{Enabled: true, AccountID: "self", Protocol: f.Protocol(), Settings: store.GatewayPlatformSettings{DMEnabled: true, DMReplyMaxChars: max(3, f.replyLimit)}}, nil
}
func (f *dmFixture) GetChannelSendState(context.Context, string, string) (store.ChannelSendState, error) {
	return f.state, nil
}
func (f *dmFixture) ListChannelL0History(_ context.Context, source, thread string, n int) ([]store.ChannelHistoryMessage, error) {
	if source != "source" || thread != "thread" || n != 12 {
		return []store.ChannelHistoryMessage{{Role: "user", Text: "private_only"}}, nil
	}
	return []store.ChannelHistoryMessage{{Role: "user", Text: "同源历史"}, {Role: "user", EventID: "event", Text: "新消息"}}, nil
}
func (f *dmFixture) ListBotPublicMemories(context.Context, int) ([]string, error) {
	return []string{"公开见闻"}, nil
}
func (f *dmFixture) Chat(ctx context.Context, id string, m []model.Message, active func(context.Context) bool) (string, error) {
	if !active(ctx) {
		f.t.Fatal("inactive")
	}
	for _, v := range m {
		f.chatText += v.Text
	}
	return " 你好呀！ ", nil
}
func (f *dmFixture) SummarizeVideo(context.Context, model.VideoEvidence) (string, error) {
	return "视频摘要", nil
}
func (f *dmFixture) EnqueueGatewayOutboundAction(_ context.Context, a store.GatewayAction) (string, error) {
	a.ActionID = "action"
	f.pending = true
	f.action = a
	return a.ActionID, nil
}
func (f *dmFixture) ClaimGatewayOutbox(_ context.Context, id string) (*store.GatewayAction, error) {
	if id != "source" {
		f.t.Fatal(id)
	}
	if !f.pending {
		return nil, nil
	}
	f.pending = false
	return &f.action, nil
}
func (f *dmFixture) ListUnresolvedGatewayActions(context.Context, string) ([]store.GatewayAction, error) {
	if f.settled == "unknown" {
		return []store.GatewayAction{f.action}, nil
	}
	return nil, nil
}
func (f *dmFixture) SettleGatewayOutboxConfirmed(_ context.Context, a store.GatewayAction, id, receipt string) error {
	f.settled = "confirmed"
	return nil
}
func (f *dmFixture) SettleGatewayOutboxCancelled(_ context.Context, a store.GatewayAction, code string) error {
	f.settled = "cancelled"
	f.code = code
	return nil
}
func (f *dmFixture) SettleGatewayOutboxFailed(_ context.Context, a store.GatewayAction, code string) error {
	f.settled = "failed"
	f.code = code
	return nil
}
func (f *dmFixture) SettleGatewayOutboxUnknown(_ context.Context, a store.GatewayAction, code string) error {
	f.settled = "unknown"
	f.code = code
	return nil
}

func dmTest(t *testing.T) (*Runtime, *dmFixture, InboundMessage) {
	h := NewHub(nil)
	f := &dmFixture{t: t}
	r := NewRuntime(h, f, f)
	if h.Reserve(f) != nil || !h.Activate(f) {
		t.Fatal("activate")
	}
	now := time.Now().UTC()
	return r, f, InboundMessage{Platform: "bilibili", AccountID: "self", SourceID: "source", ThreadID: "thread", PeerID: "peer", WireEventID: "wire", EventID: "event", MsgKey: "key", Seq: "42", OccurredAt: &now, WindowClosed: true, Text: "新消息", Attachments: json.RawMessage(`[{"kind":"video","aid":"123"}]`)}
}

func TestDMDeliveryAndReconciliation(t *testing.T) {
	for _, tc := range []struct{ outcome, code, want string }{
		{"confirmed", "", "confirmed"}, {"not_sent", "REPLIED", "cancelled"}, {"not_sent", "SUPERSEDED", "cancelled"}, {"not_sent", "NON_MUTUAL_LIMIT", "failed"}, {"not_sent", "PEER_DENIED", "failed"}, {"unknown", "IN_PROGRESS", "unknown"}, {"unknown", "UNCONFIRMED", "unknown"},
	} {
		t.Run(tc.code+tc.outcome, func(t *testing.T) {
			r, f, m := dmTest(t)
			f.result = OutboundResult{Outcome: tc.outcome, Code: tc.code}
			r.hub.OnInboundReady(m)
			if e := r.chat(t.Context(), m, VideoContext(t.Context(), r.hub, r.models, dmVideos(m)), ""); e != nil {
				t.Fatal(e)
			}
			for _, s := range []string{"同源历史", "公开见闻", "视频摘要", "新消息"} {
				if strings.Count(f.chatText, s) != 1 {
					t.Fatal(f.chatText)
				}
			}
			if strings.Contains(f.chatText, "private_only") || f.action.Operation != "send_dm_text" || f.action.IdempotencyKey != "wire" || time.Until(f.action.ExpiresAt) < 9*time.Minute {
				t.Fatal(f.chatText, f.action)
			}
			if e := r.send(t.Context(), "source"); e != nil || f.settled != tc.want || f.code != tc.code || f.sent.AllowReplied || f.sent.Text != "你好呀" || f.sent.PeerID != "peer" || f.sent.ReplyTo.MsgKey != "key" || f.sent.ReplyTo.Seq != "42" || !f.sent.ReplyTo.OccurredAt.Equal(*m.OccurredAt) {
				t.Fatal(e, f.settled, f.sent)
			}
			if f.settled == "unknown" {
				f.delivery = OutboundResult{Outcome: "unknown", Code: "NOT_FOUND"}
				if e := r.reconcile(t.Context(), "source"); e != nil || f.settled != "unknown" {
					t.Fatal(e, f.settled)
				}
				if e := r.send(t.Context(), "source"); e != nil || f.sends != 1 {
					t.Fatal("re-POST")
				}
				f.delivery = OutboundResult{Outcome: "confirmed"}
				if e := r.reconcile(t.Context(), "source"); e != nil || f.settled != "confirmed" || f.checks != 2 || f.sends != 1 {
					t.Fatal(e, f.settled)
				}
			}
		})
	}
}

func TestDMBlockedBeforeGeneration(t *testing.T) {
	seq := "42"
	later := time.Now().Add(time.Hour)
	for _, st := range []store.ChannelSendState{{PrivacyDenied: true}, {LastBlockSeq: &seq}, {LastConsumedSeq: &seq}, {NotBefore: &later}, {UnresolvedActionID: &seq}} {
		r, f, m := dmTest(t)
		f.state = st
		if e := r.chat(t.Context(), m, "", ""); e != nil || f.chatText != "" || f.pending {
			t.Fatal(e, st)
		}
	}
}

func TestDMVideoFailureStreak(t *testing.T) {
	r, f, m := dmTest(t)
	m.Text = ""
	f.replyLimit = 100
	m.videoAttempt = true
	for i := 1; i <= 7; i++ {
		f.pending = false
		f.chatText = ""
		if err := r.chat(t.Context(), m, "", ""); err != nil || f.pending != (i == 5) || f.chatText != "" {
			t.Fatal(i, err, f.chatText, f.pending)
		}
		if i == 5 && !strings.Contains(string(f.action.Payload), "这啥垃圾网络") {
			t.Fatal(string(f.action.Payload))
		}
		if i == 2 {
			plain := m
			plain.videoAttempt = false
			plain.Attachments = nil
			plain.Text = "普通消息"
			if err := r.chat(t.Context(), plain, "", ""); err != nil || !strings.Contains(f.chatText, plain.Text) {
				t.Fatal(err)
			}
		}
	}
	m.videoOK = true
	for i := range 2 {
		f.chatText = ""
		if err := r.chat(t.Context(), m, "摘要", ""); err != nil || strings.Contains(f.chatText, "网好了") != (i == 0) {
			t.Fatal(err, f.chatText)
		}
	}
}
