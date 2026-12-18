package bilicat

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"lunarvow/internal/gateway"
	"lunarvow/internal/gateway/bilicat/internal/v1"
	"lunarvow/internal/store"
)

var errProtocol = errors.New("invalid bilicat frame")

func rejectHandshake(w http.ResponseWriter, status int, reason string) {
	slog.Warn("gateway handshake rejected", "platform", "bilibili", "status", status, "reason", reason)
	w.WriteHeader(status)
}

func capabilities(names []string) []v1.Cap {
	caps := make([]v1.Cap, len(names))
	for i, c := range names {
		caps[i] = v1.Cap(c)
	}
	return v1.IntersectCapabilities(caps)
}

func (s *Session) handshake(p store.GatewayPlatform) error {
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	welcome := v1.WelcomeData{
		HeartbeatMS:   20000,
		AckTimeoutMS:  10000,
		MaxFrameBytes: v1.MaxFrameBytes,
		MaxUnacked:    32,
		MaxActions:    8,
		Granted:       capabilities(p.GrantedCapabilities),
	}
	if err := s.write(ctx, "meta.welcome", welcome); err != nil {
		return err
	}
	f, err := s.read(ctx)
	if err != nil {
		return err
	}
	l, ok := f.(*v1.Lifecycle)
	if !ok || l.Data.Phase != "connected" || string(l.Data.InstanceID) != s.instance || string(l.Data.StoreID) != s.installation {
		return errProtocol
	}
	p.AdvertisedCapabilities = make([]string, len(l.Data.Capabilities))
	for i, c := range l.Data.Capabilities {
		p.AdvertisedCapabilities[i] = string(c)
	}
	s.caps = gateway.IntersectCapabilities(p.AdvertisedCapabilities, p.GrantedCapabilities)
	enabled := capabilities(s.caps)
	s.health = l.Data.Health
	p.HealthJSON, _ = json.Marshal(s.health)
	if p.StoreID != s.installation || p.BaselineAt == nil || p.CheckpointRevision != l.Data.CheckpointRevision {
		if err = s.restore(ctx, &p, l.Data.CheckpointRevision, enabled); err != nil {
			return err
		}
	}
	if err = s.hub.Store.RecordGatewayHandshake(ctx, p); err != nil {
		return err
	}
	return s.write(ctx, "meta.ready", v1.ReadyResumeData{Mode: "resume", Enabled: enabled, CheckpointRevision: p.CheckpointRevision})
}

// All baseline modes leave Sera gated until the matching resume after durable commit.
func (s *Session) restore(ctx context.Context, p *store.GatewayPlatform, clientRev int64, enabled []v1.Cap) error {
	now := time.Now().UTC()
	rev := max(p.CheckpointRevision, clientRev) + 1
	id := v1.UUID(uuid())
	base := v1.ReadyBaselineData{Enabled: enabled, Mode: "bootstrap", RestoreID: id, CheckpointRevision: rev, BaselineAt: utc(now)}
	var ready any = base
	if p.StoreID != "" {
		points, err := s.hub.Store.LoadGatewayResumePoints(ctx, s.source)
		if err != nil {
			return err
		}
		if points == nil {
			points = []store.GatewayResumePoint{}
		}
		restored := struct {
			v1.ReadyBaselineData
			Points []store.GatewayResumePoint `json:"points"`
		}{base, points}
		restored.Mode = "restored"
		b, err := json.Marshal(s.frame("meta.ready", restored))
		if err != nil {
			return err
		}
		if len(b) <= v1.MaxFrameBytes {
			ready = restored
		} else {
			base.Mode = "reset"
			ready = base
			s.alert(gateway.PlatformAlert{Scope: "storage", Current: "reset", Reason: "resume points exceed frame budget"})
		}
	}
	if err := s.write(ctx, "meta.ready", ready); err != nil {
		return err
	}
	f, err := s.read(ctx)
	if err != nil {
		return err
	}
	ack, ok := f.(*v1.RestoredAck)
	if !ok || ack.Data.RestoreID != id || string(ack.Data.StoreID) != s.installation || ack.Data.CheckpointRevision != rev {
		return errProtocol
	}
	p.StoreID = s.installation
	p.CheckpointRevision = rev
	p.BaselineAt = &now
	return nil
}
