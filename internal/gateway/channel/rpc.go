package channel

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"time"

	"lunarvow/internal/gateway"
)

// Like bilicat.v1, action.request and action.response carry echo in data.
type response struct {
	Echo, Action, Outcome, Status, Code string
	ActionID                            string `json:"action_id"`
	PlatformID                          string `json:"platform_msg_id"`
	Retryable                           bool
	RetryAfter                          int64 `json:"retry_after_ms"`
	Result                              json.RawMessage
}

func (s *Session) call(ctx context.Context, action string, params any) (response, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	echo := rand.Text()
	ch := make(chan response, 1)
	s.pending.Store(echo, ch)
	defer s.pending.Delete(echo)
	if err := s.write(ctx, "action.request", map[string]any{"action": action, "params": params, "echo": echo}); err != nil {
		return response{}, err
	}
	select {
	case <-ctx.Done():
		return response{}, ctx.Err()
	case <-s.ctx.Done():
		return response{}, gateway.ErrOffline
	case a := <-ch:
		if a.Action != "" && a.Action != action {
			return response{}, errProtocol
		}
		if a.Status == "failed" && a.Outcome == "" && action != "im.send" && action != "im.get_delivery" {
			return a, errors.New("channel action failed: " + a.Code)
		}
		return a, nil
	}
}
func (s *Session) delivery(ctx context.Context, op, id, key string, p map[string]any) (gateway.OutboundResult, error) {
	r := gateway.OutboundResult{ActionID: id, Outcome: "unknown"}
	if id == "" || key == "" {
		return r, errProtocol
	}
	p["action_id"], p["idempotency_key"] = id, key
	a, err := s.call(ctx, op, p)
	if err != nil {
		return r, err
	}
	if a.ActionID != "" && a.ActionID != id {
		return r, errProtocol
	}
	receipt := a.Result
	if len(receipt) > 0 && json.Unmarshal(receipt, &a) != nil {
		return r, errProtocol
	}
	if a.ActionID != "" && a.ActionID != id {
		return r, errProtocol
	}
	r.Code = a.Code
	switch a.Outcome {
	case "confirmed":
		if a.PlatformID == "" {
			return r, errProtocol
		}
		r.Outcome, r.PlatformMessageID, r.ReceiptJSON = a.Outcome, a.PlatformID, receipt
	case "not_sent":
		r.Outcome, r.Retryable, r.RetryAfterMS = a.Outcome, a.Retryable, a.RetryAfter
	case "unconfirmed", "unknown":
	default:
		return r, errProtocol
	}
	return r, nil
}
func (s *Session) SendDM(ctx context.Context, q gateway.OutboundRequest) (gateway.OutboundResult, error) {
	failed := gateway.OutboundResult{Outcome: "not_sent", ActionID: q.ActionID}
	if !s.HasCapability("im.send_text") {
		return failed, gateway.ErrUnsupported
	}
	if q.ExpiresAt.IsZero() || q.PeerID == "" || q.ReplyTo.PeerID != "" && q.ReplyTo.PeerID != q.PeerID {
		return failed, errProtocol
	}
	p := map[string]any{"peer_id": q.PeerID, "reply_to_id": q.ReplyTo.MsgKey, "text": q.Text, "expires_at": q.ExpiresAt}
	if q.MediaRef != nil {
		p["media_ref"] = q.MediaRef
	}
	return s.delivery(ctx, "im.send", q.ActionID, q.IdempotencyKey, p)
}
func (s *Session) GetDelivery(ctx context.Context, id, key string) (gateway.OutboundResult, error) {
	if !s.HasCapability("im.send_text") && !s.HasCapability("im.get_delivery") {
		return gateway.OutboundResult{Outcome: "unknown"}, gateway.ErrUnsupported
	}
	return s.delivery(ctx, "im.get_delivery", id, key, map[string]any{})
}
func (s *Session) BrowseFeed(ctx context.Context, q gateway.BrowseRequest) (r gateway.BrowseResult, err error) {
	if !s.HasCapability("content.browse") {
		return r, gateway.ErrUnsupported
	}
	p := map[string]any{"limit": q.Limit, "options": q.Options}
	if q.Cursor != "" {
		p["cursor"] = q.Cursor
	}
	a, err := s.call(ctx, "content.browse", p)
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(a.Result, &r)
	return r, err
}
func (s *Session) InspectVideo(ctx context.Context, ref gateway.VideoRef, timeout time.Duration) (r gateway.InspectEvidence, err error) {
	if !s.HasCapability("content.inspect") && !s.HasCapability("video.inspect") {
		return r, gateway.ErrUnsupported
	}
	if timeout <= 0 {
		timeout = 6 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, min(timeout, 6*time.Second))
	defer cancel()
	deadline, _ := ctx.Deadline()
	a, err := s.call(ctx, "content.inspect", map[string]any{"ref": ref, "timeout_ms": max(1, time.Until(deadline).Milliseconds())})
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(a.Result, &r)
	return r, err
}
func (s *Session) ResetCircuit(ctx context.Context, bucket string, revision int64) error {
	if !s.HasCapability("admin.reset") && !s.HasCapability("admin.reset_circuit") {
		return gateway.ErrUnsupported
	}
	_, err := s.call(ctx, "admin.reset_circuit", map[string]any{"bucket": bucket, "expected_revision": revision})
	return err
}
