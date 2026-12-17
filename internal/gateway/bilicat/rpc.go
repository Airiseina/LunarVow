package bilicat

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"lunarvow/internal/gateway"
	"lunarvow/internal/gateway/bilicat/internal/v1"
)

type response struct {
	Echo, Status, Outcome, Code string
	Action                      v1.Action
	ActionID                    string `json:"action_id"`
	Retryable                   bool
	RetryAfterMS                int64 `json:"retry_after_ms"`
	Result                      json.RawMessage
}

type request struct {
	Echo      string    `json:"echo"`
	Action    v1.Action `json:"action"`
	TimeoutMS int64     `json:"timeout_ms"`
	Params    any       `json:"params"`
	ActionID  string    `json:"action_id,omitempty"`
	Key       string    `json:"idempotency_key,omitempty"`
	ExpiresAt v1.UTC    `json:"expires_at,omitempty"`
}

func (s *Session) call(ctx context.Context, q request) (response, error) {
	var include []string
	if p, ok := q.Params.(v1.InspectVideoParams); ok {
		include = p.Include
	}
	if v1.AuthorizeAction(q.Action, include, capabilities(s.caps)) != nil {
		return response{Outcome: "not_sent"}, gateway.ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return response{Outcome: "not_sent"}, ctx.Err()
	case <-s.ctx.Done():
		return response{Outcome: "not_sent"}, gateway.ErrOffline
	}
	deadline, _ := ctx.Deadline()
	q.TimeoutMS = max(1, time.Until(deadline).Milliseconds())
	q.Echo = uuid()
	ch := make(chan response, 1)
	s.pending.Store(q.Echo, ch)
	defer s.pending.Delete(q.Echo)
	if err := s.write(ctx, "action.request", q); err != nil {
		return response{Outcome: "unknown"}, err
	}
	select {
	case a := <-ch:
		if a.Action != q.Action || a.ActionID != q.ActionID {
			return response{Outcome: "unknown"}, errProtocol
		}
		if a.Status == "failed" && q.ActionID == "" {
			return a, errors.New(a.Code)
		}
		return a, nil
	case <-ctx.Done():
		return response{Outcome: "unknown"}, ctx.Err()
	case <-s.ctx.Done():
		return response{Outcome: "unknown"}, gateway.ErrOffline
	}
}

func (s *Session) SendDM(ctx context.Context, r gateway.OutboundRequest) (gateway.OutboundResult, error) {
	peer := r.PeerID
	if peer == "" {
		peer = r.ReplyTo.PeerID
	}
	if r.ActionID == "" || r.IdempotencyKey == "" || r.ExpiresAt.IsZero() || r.ReplyTo.OccurredAt.IsZero() || r.ReplyTo.PeerID != "" && r.ReplyTo.PeerID != peer {
		return gateway.OutboundResult{Outcome: "not_sent"}, errProtocol
	}
	target := v1.ReplyTarget{PeerID: v1.ID(peer), MsgKey: v1.ID(r.ReplyTo.MsgKey), Seq: v1.Seq(r.ReplyTo.Seq), OccurredAt: utc(r.ReplyTo.OccurredAt)}
	q := request{
		Action:    v1.SendDMText,
		ActionID:  r.ActionID,
		Key:       r.IdempotencyKey,
		ExpiresAt: utc(r.ExpiresAt),
		Params:    v1.SendDMTextParams{ReplyTo: target, Text: r.Text},
	}
	if m := r.MediaRef; m != nil {
		q.Action = v1.SendDMVideo
		q.Params = v1.SendDMVideoParams{ReplyTo: target, Video: v1.SendVideoRef{AID: optional(v1.ID(m.AID)), BVID: optional(m.BVID)}}
	}
	a, err := s.call(ctx, q)
	out := gateway.OutboundResult{ActionID: r.ActionID, Outcome: a.Outcome, Code: a.Code, Retryable: a.Outcome == "not_sent" && a.Retryable, RetryAfterMS: a.RetryAfterMS}
	if a.Outcome == "confirmed" {
		return receipt(out, a.Result, peer)
	}
	return out, err
}

func receipt(out gateway.OutboundResult, b json.RawMessage, peer string) (gateway.OutboundResult, error) {
	var r v1.Receipt
	if json.Unmarshal(b, &r) != nil || string(r.ActionID) != out.ActionID || peer != "" && string(r.PeerID) != peer {
		out.Outcome = "unknown"
		return out, errProtocol
	}
	out.PlatformMessageID = string(r.MsgKey)
	out.ReceiptJSON = b
	return out, nil
}

func (s *Session) GetDelivery(ctx context.Context, id, key string) (gateway.OutboundResult, error) {
	a, err := s.call(ctx, request{Action: v1.GetDelivery, Params: v1.GetDeliveryParams{ActionID: v1.UUID(id), IdempotencyKey: key}})
	out := gateway.OutboundResult{ActionID: id, Outcome: "unknown", Code: a.Code, RetryAfterMS: a.RetryAfterMS}
	if err != nil {
		return out, err
	}
	var d struct {
		State, Code string
		Retryable   bool
		Receipt     json.RawMessage
	}
	if err = json.Unmarshal(a.Result, &d); err != nil {
		return out, err
	}
	switch d.State {
	case "confirmed":
		out.Outcome = d.State
		return receipt(out, d.Receipt, "")
	case "not_sent":
		out.Outcome = d.State
		out.Code = d.Code
		out.Retryable = d.Retryable
	default:
		out.Code = strings.ToUpper(d.State)
	}
	return out, nil
}

func (s *Session) ResetCircuit(ctx context.Context, b string, rev int64) error {
	_, err := s.call(ctx, request{Action: v1.ResetCircuit, Params: v1.ResetCircuitParams{Bucket: v1.Bucket(b), ExpectedRevision: rev}})
	return err
}

func (s *Session) BrowseFeed(context.Context, gateway.BrowseRequest) (gateway.BrowseResult, error) {
	return gateway.BrowseResult{}, gateway.ErrUnsupported
}

func (s *Session) readAction(ctx context.Context, action v1.Action, p any) (json.RawMessage, error) {
	a, err := s.call(ctx, request{Action: action, Params: p})
	return a.Result, err
}

func (s *Session) GetSelfInfo(ctx context.Context) (json.RawMessage, error) {
	return s.readAction(ctx, v1.GetSelfInfo, v1.GetSelfInfoParams{})
}

func (s *Session) GetHealthRaw(ctx context.Context) (json.RawMessage, error) {
	return s.readAction(ctx, v1.GetHealth, v1.GetHealthParams{})
}

func (s *Session) GetHealth(ctx context.Context) (gateway.HealthSnapshot, error) {
	var h gateway.HealthSnapshot
	b, err := s.GetHealthRaw(ctx)
	if err == nil {
		err = json.Unmarshal(b, &h)
	}
	return h, err
}

func (s *Session) GetRelation(ctx context.Context, peer string) (json.RawMessage, error) {
	return s.readAction(ctx, v1.GetRelation, v1.GetRelationParams{PeerID: v1.ID(peer)})
}

func (s *Session) VerifyDMReplied(ctx context.Context, t gateway.ReplyTarget) (json.RawMessage, error) {
	target := v1.InspectTarget{PeerID: v1.ID(t.PeerID), Seq: v1.Seq(t.Seq), MsgKey: v1.ID(t.MsgKey)}
	if !t.OccurredAt.IsZero() {
		target.OccurredAt = new(utc(t.OccurredAt))
	}
	return s.readAction(ctx, v1.VerifyDMReplied, v1.VerifyDMRepliedParams{Target: target})
}

func (s *Session) GetVideoComments(ctx context.Context, aid, cursor string) (json.RawMessage, error) {
	return s.readAction(ctx, v1.GetVideoComments, v1.GetVideoCommentsParams{AID: v1.ID(aid), Cursor: optional(cursor)})
}

func (s *Session) GetVideoDanmaku(ctx context.Context, aid, cid string) (json.RawMessage, error) {
	return s.readAction(ctx, v1.GetVideoDanmaku, v1.GetVideoDanmakuParams{AID: v1.ID(aid), CID: v1.ID(cid)})
}

func optional[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}
