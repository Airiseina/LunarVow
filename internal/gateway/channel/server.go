// Package channel serves the generic channel.v1 reverse WebSocket protocol.
package channel

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"lunarvow/internal/gateway"
	"lunarvow/internal/gateway/internal/strictjson"
	"lunarvow/internal/store"
)

const Path = "/gateway/v1/ws"
const Subprotocol = "lunarvow.channel.v1"

var errProtocol = errors.New("invalid channel.v1 frame")

type Handler struct {
	Hub      *gateway.Hub
	watchdog time.Duration
}

func NewHandler(h *gateway.Hub) *Handler { return &Handler{h, 60 * time.Second} }

type Session struct {
	hub          *gateway.Hub
	ctx          context.Context
	cancel       context.CancelFunc
	conn         *websocket.Conn
	platform     store.GatewayPlatform
	id, instance string
	caps         []string
	pending      sync.Map
}

func (s *Session) SourceID() string                { return s.platform.SourceID }
func (s *Session) Platform() string                { return s.platform.Platform }
func (s *Session) Protocol() string                { return "channel.v1" }
func (s *Session) AccountID() string               { return s.platform.AccountID }
func (s *Session) StoreID() string                 { return s.platform.StoreID }
func (s *Session) InstanceID() string              { return s.instance }
func (s *Session) EffectiveCapabilities() []string { return slices.Clone(s.caps) }
func (s *Session) HasCapability(c string) bool     { return slices.Contains(s.caps, c) }
func (s *Session) Close(string) error              { s.cancel(); return nil }

type frame struct {
	V         string          `json:"v"`
	Type      string          `json:"type"`
	SessionID string          `json:"session_id"`
	At        time.Time       `json:"at"`
	Data      json.RawMessage `json:"data"`
}

func (s *Session) read(ctx context.Context) (f frame, err error) {
	typ, b, err := s.conn.Read(ctx)
	if err != nil {
		return f, err
	}
	if typ != websocket.MessageText {
		return f, errProtocol
	}
	if _, err = strictjson.Parse(b); err != nil {
		return f, err
	}
	if json.Unmarshal(b, &f) != nil || f.V != "1.0" || f.At.IsZero() || f.SessionID == "" || s.id != "" && s.id != f.SessionID || len(f.Data) == 0 || f.Data[0] != '{' {
		return f, errProtocol
	}
	return f, nil
}
func (s *Session) write(ctx context.Context, kind string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	b, err := json.Marshal(frame{"1.0", kind, s.id, time.Now().UTC(), raw})
	if err != nil || len(b) > strictjson.MaxFrameBytes {
		return errProtocol
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if s.ctx.Err() != nil {
		return gateway.ErrOffline
	}
	return s.conn.Write(ctx, websocket.MessageText, b)
}

type hello struct {
	Platform, Version string
	Account           string `json:"account_id"`
	Name              string `json:"display_name"`
	Instance          string `json:"instance_id"`
	Store             string `json:"store_id"`
	Capabilities      []string
	Schema            json.RawMessage `json:"browse_schema"`
	Health            json.RawMessage
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		w.WriteHeader(401)
		return
	}
	hash := store.GatewayTokenHash(token)
	auth, stop := context.WithTimeout(r.Context(), 5*time.Second)
	p, err := h.Hub.Store.LookupGatewayPlatformByTokenHash(auth, hash)
	stop()
	if err != nil || subtle.ConstantTimeCompare([]byte(hash), []byte(p.TokenHash)) != 1 {
		w.WriteHeader(401)
		return
	}
	if !p.Enabled || p.Protocol != "channel.v1" || p.Platform != r.Header.Get("X-Platform") || p.AccountID != r.Header.Get("X-Account-ID") {
		w.WriteHeader(403)
		return
	}
	offered := strings.Split(strings.Join(r.Header.Values("Sec-WebSocket-Protocol"), ","), ",")
	if !slices.ContainsFunc(offered, func(v string) bool { return strings.TrimSpace(v) == Subprotocol }) {
		w.WriteHeader(426)
		return
	}
	// Optional preflight hint. Without this header the store is first known after upgrade.
	hint := r.Header.Get("X-Store-ID")
	if old := h.Hub.Session(p.SourceID); hint != "" && old != nil && hint != old.StoreID() {
		w.WriteHeader(409)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{Subprotocol}})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(strictjson.MaxFrameBytes)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	s := &Session{hub: h.Hub, conn: conn, ctx: ctx, cancel: cancel}
	handshake, done := context.WithTimeout(ctx, 5*time.Second)
	defer done()
	f, err := s.read(handshake)
	var d hello
	if err != nil || f.Type != "meta.hello" || json.Unmarshal(f.Data, &d) != nil {
		return
	}
	if d.Platform != p.Platform || d.Account != p.AccountID || d.Store == "" || d.Instance == "" || hint != "" && hint != d.Store {
		return
	}
	if len(d.Schema) > 0 && d.Schema[0] != '[' || len(d.Health) > 0 && d.Health[0] != '{' {
		return
	}
	p.DisplayName, p.StoreID, p.Online = d.Name, d.Store, true
	p.AdvertisedCapabilities, p.BrowseSchema, p.HealthJSON = d.Capabilities, d.Schema, d.Health
	p.TokenHash = ""
	s.platform, s.id, s.instance = p, f.SessionID, d.Instance
	s.caps = gateway.IntersectCapabilities(d.Capabilities, p.GrantedCapabilities)
	if h.Hub.Reserve(s) != nil {
		conn.Close(websocket.StatusPolicyViolation, "409 store conflict")
		return
	}
	defer func() {
		if h.Hub.Release(s) {
			db, stop := context.WithTimeout(context.Background(), 3*time.Second)
			defer stop()
			h.Hub.Store.UpdateGatewayPresence(db, p.SourceID, false, nil)
		}
	}()
	if h.Hub.Store.RecordGatewayHandshake(handshake, p) != nil {
		return
	}
	ready := map[string]any{"granted_capabilities": s.caps, "heartbeat_ms": 20000, "max_unacked": 32}
	if s.write(handshake, "meta.ready", ready) != nil || !h.Hub.Activate(s) {
		return
	}
	done()
	watchdog := h.watchdog
	if watchdog == 0 {
		watchdog = 60 * time.Second
	}
	deadline := time.Now().Add(watchdog)
	for {
		read, stop := context.WithDeadline(ctx, deadline)
		f, err := s.read(read)
		stop()
		if err != nil {
			return
		}
		if f.Type == "meta.heartbeat" {
			deadline = time.Now().Add(watchdog)
		}
		work, end := context.WithTimeout(ctx, 5*time.Second)
		err = s.handle(work, f)
		end()
		if err != nil {
			return
		}
	}
}

func (s *Session) handle(ctx context.Context, f frame) error {
	switch f.Type {
	case "action.response":
		var a response
		if json.Unmarshal(f.Data, &a) != nil || a.Echo == "" {
			return errProtocol
		}
		if ch, ok := s.pending.LoadAndDelete(a.Echo); ok {
			ch.(chan response) <- a
		}
		return nil
	case "im.message":
		var d struct {
			ID          string `json:"event_id"`
			Peer        string `json:"peer_id"`
			Name        string `json:"peer_name"`
			Kind        string `json:"thread_kind"`
			Text        string
			Attachments json.RawMessage
			At          *time.Time `json:"occurred_at"`
		}
		if json.Unmarshal(f.Data, &d) != nil || d.ID == "" || d.Peer == "" || d.Kind != "dm" && d.Kind != "comment_mention" || len(d.Attachments) > 0 && d.Attachments[0] != '[' {
			return errProtocol
		}
		event := store.ChannelInboxEvent{SourceID: s.SourceID(), Kind: f.Type, WireEventID: d.ID, PeerID: d.Peer, SenderName: d.Name, PlatformMessageID: d.ID, MsgType: d.Kind, Text: d.Text, Attachments: d.Attachments, PlatformAt: d.At, Filtered: !s.HasCapability("im.receive")}
		r, err := s.hub.Store.RecordChannelInboxEvent(ctx, event)
		if err != nil {
			return err
		}
		err = s.write(ctx, "im.ack", map[string]string{"event_id": d.ID, "disposition": r.Disposition})
		if r.Disposition == "stored" && s.hub.OnInboundReady != nil {
			s.hub.OnInboundReady(gateway.InboundMessage{SourceID: s.SourceID(), Platform: s.Platform(), AccountID: s.AccountID(), ThreadKey: store.GatewayThreadKey(s.Platform(), s.AccountID(), d.Peer), ThreadID: r.ThreadID, EventID: r.EventID, WireEventID: d.ID, MsgKey: d.ID, Seq: r.Seq, PeerID: d.Peer, PeerName: d.Name, Kind: d.Kind, Text: d.Text, Attachments: d.Attachments, OccurredAt: d.At, WindowClosed: true})
		}
		return err
	case "status.changed", "meta.heartbeat":
		return s.presence(ctx, f)
	}
	return errProtocol
}

func (s *Session) presence(ctx context.Context, f frame) error {
	var d struct {
		Scope, Previous, Current, Reason, State string
		Revision                                int64
		Until                                   *time.Time
		Health                                  json.RawMessage
	}
	if json.Unmarshal(f.Data, &d) != nil {
		return errProtocol
	}
	health := d.Health
	if health == nil {
		var snapshot map[string]json.RawMessage
		if json.Unmarshal(s.platform.HealthJSON, &snapshot) != nil || snapshot == nil {
			snapshot = make(map[string]json.RawMessage)
		}
		var fields map[string]json.RawMessage
		json.Unmarshal(f.Data, &fields)
		for _, k := range []string{"state", "auth", "circuits", "last_poll_at", "pending_events"} {
			if v := fields[k]; v != nil {
				snapshot[k] = v
			}
		}
		if d.Current != "" {
			switch d.Scope {
			case "auth", "state":
				snapshot[d.Scope] = fields["current"]
			case "":
				snapshot["state"] = fields["current"]
			default:
				var circuits []gateway.CircuitStatus
				json.Unmarshal(snapshot["circuits"], &circuits)
				circuits = slices.DeleteFunc(circuits, func(c gateway.CircuitStatus) bool { return c.Bucket == d.Scope })
				snapshot["circuits"], _ = json.Marshal(append(circuits, gateway.CircuitStatus{Bucket: d.Scope, State: d.Current, Reason: d.Reason, Revision: d.Revision, Until: d.Until}))
			}
		}
		health, _ = json.Marshal(snapshot)
	}
	if health[0] != '{' {
		return errProtocol
	}
	if err := s.hub.Store.UpdateGatewayPresence(ctx, s.SourceID(), true, health); err != nil {
		return err
	}
	s.platform.HealthJSON = health
	if f.Type == "status.changed" {
		if d.Current == "" {
			d.Current = d.State
			if d.Current == "" {
				var snapshot gateway.HealthSnapshot
				if json.Unmarshal(health, &snapshot) == nil {
					d.Current = snapshot.State
					if d.Scope == "auth" {
						d.Current = snapshot.Auth
					}
				}
			}
		}
		s.hub.Alert(gateway.PlatformAlert{SourceID: s.SourceID(), Platform: s.Platform(), AccountID: s.AccountID(), Scope: d.Scope, Previous: d.Previous, Current: d.Current, Reason: d.Reason, Revision: d.Revision, Until: d.Until})
	}
	return nil
}
