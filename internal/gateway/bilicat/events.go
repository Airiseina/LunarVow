package bilicat

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"time"

	"lunarvow/internal/gateway"
	"lunarvow/internal/gateway/bilicat/internal/v1"
	"lunarvow/internal/store"
)

func (s *Session) alert(a gateway.PlatformAlert) {
	a.SourceID = s.source
	a.Platform = s.Platform()
	a.AccountID = s.AccountID()
	s.hub.Alert(a)
}

func parsed(t *v1.UTC) *time.Time {
	if t == nil {
		return nil
	}
	v, _ := time.Parse(time.RFC3339Nano, string(*t))
	return &v
}

func (s *Session) process() {
	if s.health.Auth == "expired" || s.health.Auth == "missing" {
		s.alert(gateway.PlatformAlert{Scope: "auth", Current: s.health.Auth})
	}
	for _, c := range s.health.Circuits {
		if c.State == "open" {
			s.alert(gateway.PlatformAlert{Scope: string(c.Bucket), Current: c.State, Until: parsed(c.Until), Revision: c.Revision})
		}
	}
	for {
		select {
		case <-s.ctx.Done():
			return
		case f := <-s.events:
			ctx, cancel := context.WithTimeout(s.ctx, 8*time.Second)
			err := s.handle(ctx, f)
			cancel()
			if err != nil {
				if err == gateway.ErrUnsupported {
					slog.Warn("gateway rejected ungranted frame", "source_id", s.source, "platform", s.Platform(), "frame_type", frameType(f), "capability", "im.receive", "err", err)
				} else {
					slog.Warn("gateway frame handling failed", "source_id", s.source, "platform", s.Platform(), "frame_type", frameType(f), "err", logReason(err))
				}
				s.cancel(err)
				return
			}
		}
	}
}

func frameType(f v1.Frame) string {
	switch v := f.(type) {
	case *v1.Heartbeat:
		return v.Type
	case *v1.Lifecycle:
		return v.Type
	case *v1.Status:
		return v.Type
	case *v1.Incoming:
		return v.Type
	case *v1.Observed:
		return v.Type
	case *v1.Revoked:
		return v.Type
	case *v1.WindowEnd:
		return v.Type
	default:
		return "unexpected"
	}
}

func (s *Session) handle(ctx context.Context, f v1.Frame) error {
	online := true
	switch v := f.(type) {
	case *v1.Heartbeat:
		// Sera accepts WS pong, not a server meta.heartbeat. coder handles ping automatically.
		s.health.State = v.Data.State
		s.health.PendingEvents = v.Data.PendingEvents
		s.health.UnknownWrites = v.Data.Unconfirmed
		s.health.LastPollAt = v.Data.LastPollAt
	case *v1.Lifecycle:
		if v.Data.Phase == "connected" || string(v.Data.StoreID) != s.installation || string(v.Data.InstanceID) != s.instance {
			return errProtocol
		}
		s.health = v.Data.Health
		online = false
		s.alert(gateway.PlatformAlert{Scope: "link", Current: v.Data.Phase})
	case *v1.Status:
		d := v.Data
		a := gateway.PlatformAlert{Scope: d.Scope, Previous: d.Previous, Current: d.Current, Reason: d.Reason, Until: parsed(d.Until), Revision: d.Revision}
		if d.PeerID != nil {
			a.PeerID = string(*d.PeerID)
		}
		s.alert(a)
		if d.Scope == "auth" && (d.Current == "ok" || d.Current == "expired" || d.Current == "missing") {
			s.health.Auth = d.Current
		}
		if slices.Contains([]string{"open", "closed", "half_open"}, d.Current) {
			c := v1.Circuit{Bucket: v1.Bucket(d.Scope), State: d.Current, Reason: &d.Reason, Until: d.Until, Revision: d.Revision}
			idx := slices.IndexFunc(s.health.Circuits, func(b v1.Circuit) bool { return b.Bucket == c.Bucket })
			if idx < 0 {
				s.health.Circuits = append(s.health.Circuits, c)
			} else {
				s.health.Circuits[idx] = c
			}
		}
	default:
		if !s.HasCapability("im.receive") {
			return gateway.ErrUnsupported
		}
		return s.reliable(ctx, f)
	}
	b, _ := json.Marshal(s.health)
	err := s.hub.Store.UpdateGatewayPresence(ctx, s.source, online, b)
	if !online {
		return gateway.ErrOffline
	}
	return err
}

func (s *Session) reliable(ctx context.Context, f v1.Frame) error {
	var head v1.ReliableHead
	var msg v1.MsgHead
	var window *v1.WindowEndData
	var e store.ChannelInboxEvent
	switch v := f.(type) {
	case *v1.Incoming:
		d := v.Data
		head, msg = d.ReliableHead, d.MsgHead
		e.Kind = v.Type
		if d.SenderID != d.PeerID || d.ReceiverID != s.base.SelfID {
			return errProtocol
		}
		e.Filtered = d.Eligibility != v1.Eligible
		switch c := d.Content.(type) {
		case *v1.TextContent:
			e.MsgType = "text"
			e.Text = c.Text
		default:
			var content struct{ Kind string }
			raw, _ := json.Marshal(c)
			json.Unmarshal(raw, &content)
			e.MsgType = content.Kind
			e.Attachments, _ = json.Marshal([]any{c})
		}
	case *v1.Observed:
		head, msg = v.Data.ReliableHead, v.Data.MsgHead
		e.Kind = v.Type
	case *v1.Revoked:
		head, msg = v.Data.ReliableHead, v.Data.MsgHead
		e.Kind = v.Type
		e.TargetMessageID = string(v.Data.TargetMsgKey)
	case *v1.WindowEnd:
		window = &v.Data
		head.EventID = window.EventID
		head.WindowID = window.WindowID
		msg.PeerID = window.PeerID
	default:
		return errProtocol
	}
	wid := string(head.WindowID)
	var r store.ChannelInboxResult
	var err error
	if window == nil {
		e.SourceID = s.source
		e.WireEventID = head.EventID
		e.WindowID = &wid
		e.Ordinal = head.Ordinal
		e.PeerID = string(msg.PeerID)
		e.Seq = string(msg.Seq)
		e.PlatformMessageID = string(msg.MsgKey)
		e.PlatformAt = parsed(msg.OccurredAt)
		r, err = s.hub.Store.RecordChannelInboxEvent(ctx, e)
	} else {
		w := store.ChannelWindowEnd{
			SourceID:    s.source,
			WindowID:    wid,
			PeerID:      string(msg.PeerID),
			OldAnchor:   string(window.OldAnchor),
			TopSeq:      string(window.TopSeq),
			CoveredTo:   string(window.CoveredTo),
			Coverage:    window.Coverage,
			RecordCount: window.RecordCount,
			BaselineAt:  parsed(&window.BaselineAt),
		}
		if window.GapReason != nil {
			w.GapReason = *window.GapReason
		}
		r, err = s.hub.Store.CloseChannelWindow(ctx, w)
	}
	if err != nil || r.OutOfOrder || window != nil && r.ReceivedThrough != window.RecordCount {
		nack := v1.NackData{EventID: head.EventID, WindowID: head.WindowID, PeerID: msg.PeerID, Code: v1.NackStorage}
		if err == nil {
			nack.Code = v1.NackOutOfOrder
			nack.ExpectedOrdinal = new(r.ReceivedThrough + 1)
			nack.ReceivedThrough = &r.ReceivedThrough
		}
		if writeErr := s.write(ctx, "dm.nack", nack); writeErr != nil {
			return writeErr
		}
		slog.Warn("gateway sent nack", "source_id", s.source, "platform", s.Platform(), "peer_id", msg.PeerID,
			"code", nack.Code, "err", logReason(err))
		return nil
	}
	disposition := v1.AckDisposition(r.Disposition)
	if window != nil {
		disposition = v1.AckClosed
	} else {
		slog.Info("gateway inbound frame recorded", "source_id", s.source, "platform", s.Platform(), "peer_id", msg.PeerID,
			"kind", e.Kind, "disposition", r.Disposition, "eligibility", msg.Eligibility, "msg_type", e.MsgType)
	}
	err = s.write(ctx, "dm.ack", v1.AckData{
		EventID:         head.EventID,
		WindowID:        head.WindowID,
		PeerID:          msg.PeerID,
		Disposition:     disposition,
		ReceivedThrough: r.ReceivedThrough,
		CommittedAt:     utc(time.Now()),
	})
	if window == nil {
		return err
	}
	triggered := err == nil && window.Coverage == "complete" && r.Disposition != "duplicate" && r.EventID != "" && s.hub.OnInboundReady != nil
	slog.Info("gateway window closed", "source_id", s.source, "platform", s.Platform(), "peer_id", msg.PeerID,
		"coverage", window.Coverage, "records", window.RecordCount, "triggered_reply", triggered)
	if triggered {
		c := r.Candidate
		s.hub.OnInboundReady(gateway.InboundMessage{
			SourceID:     s.source,
			Platform:     s.Platform(),
			AccountID:    s.AccountID(),
			ThreadKey:    store.GatewayThreadKey(s.Platform(), s.AccountID(), string(msg.PeerID)),
			ThreadID:     r.ThreadID,
			EventID:      r.EventID,
			PeerID:       string(msg.PeerID),
			PeerName:     c.SenderName,
			WireEventID:  c.WireEventID,
			WindowID:     wid,
			Ordinal:      c.Ordinal,
			Seq:          c.Seq,
			MsgKey:       c.PlatformMessageID,
			Kind:         c.MsgType,
			Text:         c.Text,
			Attachments:  c.Attachments,
			OccurredAt:   c.PlatformAt,
			Eligibility:  "eligible",
			WindowClosed: true,
		})
	}
	return err
}
