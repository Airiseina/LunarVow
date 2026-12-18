package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"time"
)

func (h *Hub) InspectVideoBySource(ctx context.Context, sourceID string, r VideoRef) (InspectEvidence, error) {
	s := h.Session(sourceID)
	if s == nil {
		return InspectEvidence{}, ErrOffline
	}
	if !s.HasCapability("video.inspect") && !s.HasCapability("content.inspect") {
		return InspectEvidence{}, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	return s.InspectVideo(ctx, r, time.Until(deadline))
}

func (h *Hub) GetHealth(ctx context.Context, sourceID string) (json.RawMessage, error) {
	s := h.Session(sourceID)
	var raw json.RawMessage
	var err error
	switch rpc := s.(type) {
	case nil:
		return nil, ErrOffline
	case interface {
		GetHealthRaw(context.Context) (json.RawMessage, error)
	}:
		raw, err = rpc.GetHealthRaw(ctx)
	case interface {
		GetHealth(context.Context) (HealthSnapshot, error)
	}:
		var snapshot HealthSnapshot
		snapshot, err = rpc.GetHealth(ctx)
		if err == nil {
			raw, err = json.Marshal(snapshot)
		}
	default:
		return nil, ErrUnsupported
	}
	if err == nil && h.Store != nil && json.Valid(raw) && bytes.TrimSpace(raw)[0] == '{' {
		_ = h.Store.UpdateGatewayPresence(ctx, sourceID, true, raw)
	}
	return raw, err
}

func (h *Hub) GetSelfInfo(ctx context.Context, sourceID string) (json.RawMessage, error) {
	s := h.Session(sourceID)
	if s == nil {
		return nil, ErrOffline
	}
	rpc, ok := s.(interface {
		GetSelfInfo(context.Context) (json.RawMessage, error)
	})
	if !ok {
		return nil, ErrUnsupported
	}
	return rpc.GetSelfInfo(ctx)
}

func (h *Hub) GetRelation(ctx context.Context, sourceID string, peerID string) (json.RawMessage, error) {
	s := h.Session(sourceID)
	if s == nil {
		return nil, ErrOffline
	}
	rpc, ok := s.(interface {
		GetRelation(context.Context, string) (json.RawMessage, error)
	})
	if !ok || !s.HasCapability("relation") {
		return nil, ErrUnsupported
	}
	return rpc.GetRelation(ctx, peerID)
}

func (h *Hub) VerifyDMReplied(ctx context.Context, sourceID string, target ReplyTarget) (json.RawMessage, error) {
	s := h.Session(sourceID)
	if s == nil {
		return nil, ErrOffline
	}
	rpc, ok := s.(interface {
		VerifyDMReplied(context.Context, ReplyTarget) (json.RawMessage, error)
	})
	if !ok || !s.HasCapability("dm.verify") {
		return nil, ErrUnsupported
	}
	return rpc.VerifyDMReplied(ctx, target)
}

func (h *Hub) GetVideoComments(ctx context.Context, sourceID string, aid string, cursor string) (json.RawMessage, error) {
	s := h.Session(sourceID)
	if s == nil {
		return nil, ErrOffline
	}
	rpc, ok := s.(interface {
		GetVideoComments(context.Context, string, string) (json.RawMessage, error)
	})
	if !ok || !s.HasCapability("video.comments") {
		return nil, ErrUnsupported
	}
	return rpc.GetVideoComments(ctx, aid, cursor)
}

func (h *Hub) GetVideoDanmaku(ctx context.Context, sourceID string, aid string, cid string) (json.RawMessage, error) {
	s := h.Session(sourceID)
	if s == nil {
		return nil, ErrOffline
	}
	rpc, ok := s.(interface {
		GetVideoDanmaku(context.Context, string, string) (json.RawMessage, error)
	})
	if !ok || !s.HasCapability("video.danmaku") {
		return nil, ErrUnsupported
	}
	return rpc.GetVideoDanmaku(ctx, aid, cid)
}

// DeliveryReceipt projects only fields acknowledged by the platform.
type DeliveryReceipt struct {
	MsgKey  string `json:"msg_key"`
	MsgType int64  `json:"msg_type"`
	Format  string `json:"format"`
}

func (r OutboundResult) DeliveryReceipt() *DeliveryReceipt {
	var receipt DeliveryReceipt
	if json.Unmarshal(r.ReceiptJSON, &receipt) != nil || receipt.MsgKey == "" {
		return nil
	}
	return &receipt
}
