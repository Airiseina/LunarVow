package bilicat

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"lunarvow/internal/gateway"
	"lunarvow/internal/gateway/bilicat/internal/v1"
	"lunarvow/internal/store"
)

const Path = "/bilicat/v1/ws"

type Handler struct{ Hub *gateway.Hub }

func NewHandler(h *gateway.Hub) *Handler { return &Handler{Hub: h} }

type Session struct {
	hub                            *gateway.Hub
	ctx                            context.Context
	cancel                         context.CancelCauseFunc
	conn                           *websocket.Conn
	base                           v1.WSBase
	source, installation, instance string
	caps                           []string
	health                         v1.Health
	control, requests              chan packet
	events                         chan v1.Frame
	pending                        sync.Map
	slots                          chan struct{}
}

func (s *Session) SourceID() string                { return s.source }
func (s *Session) Platform() string                { return "bilibili" }
func (s *Session) Protocol() string                { return v1.Subprotocol }
func (s *Session) AccountID() string               { return string(s.base.SelfID) }
func (s *Session) StoreID() string                 { return s.installation }
func (s *Session) InstanceID() string              { return s.instance }
func (s *Session) EffectiveCapabilities() []string { return slices.Clone(s.caps) }
func (s *Session) HasCapability(c string) bool     { return slices.Contains(s.caps, c) }
func (s *Session) Close(reason string) error       { s.cancel(gateway.ErrOffline); return nil }
func uuid() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func utc(t time.Time) v1.UTC { return v1.UTC(t.UTC().Format(time.RFC3339Nano)) }
func (s *Session) frame(kind string, data any) v1.Wire[any] {
	return v1.Wire[any]{WSBase: s.base, Type: kind, At: utc(time.Now()), Data: data}
}

// Peer close reasons, decoder errors and database errors may contain private data.
func logReason(err error) string {
	for _, known := range []error{errProtocol, gateway.ErrUnsupported, gateway.ErrOffline, context.Canceled, context.DeadlineExceeded, errQueueFull, errActivation} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	if code := websocket.CloseStatus(err); code != -1 {
		return fmt.Sprintf("websocket close %d", code)
	}
	return fmt.Sprintf("%T", err)
}

var errQueueFull = errors.New("event queue full")
var errActivation = errors.New("session reservation lost")

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		rejectHandshake(w, 401, "missing_bearer")
		return
	}
	hash := store.GatewayTokenHash(token)
	auth, stop := context.WithTimeout(r.Context(), 5*time.Second)
	p, err := h.Hub.Store.LookupGatewayPlatformByTokenHash(auth, hash)
	stop()
	if err != nil || subtle.ConstantTimeCompare([]byte(hash), []byte(p.TokenHash)) != 1 {
		rejectHandshake(w, 401, "authentication_failed")
		return
	}
	installation, instance := r.Header.Get("X-Store-ID"), r.Header.Get("X-Instance-ID")
	if !p.Enabled || p.Platform != "bilibili" || p.AccountID != r.Header.Get("X-Self-ID") || r.Header.Get("X-Client-Role") != "Universal" || v1.UUID(installation).Validate() != nil || v1.UUID(instance).Validate() != nil {
		rejectHandshake(w, 403, "platform_or_headers")
		return
	}
	offered := false
	for _, line := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, v := range strings.Split(line, ",") {
			if strings.TrimSpace(v) == v1.Subprotocol {
				offered = true
			}
		}
	}
	if !offered || p.Protocol != v1.Subprotocol || r.Header.Get("Sec-WebSocket-Version") != "13" {
		rejectHandshake(w, 426, "protocol_mismatch")
		return
	}
	ctx, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	s := &Session{
		hub:          h.Hub,
		ctx:          ctx,
		cancel:       cancel,
		source:       p.SourceID,
		installation: installation,
		instance:     instance,
		base: v1.WSBase{V: "1.0",
			SelfID:    v1.ID(p.AccountID),
			SessionID: v1.UUID(uuid())},
		control:  make(chan packet, 32),
		requests: make(chan packet, 8),
		events:   make(chan v1.Frame, 64),
		slots:    make(chan struct{}, 8),
	}
	if h.Hub.Reserve(s) != nil {
		rejectHandshake(w, 409, "store_conflict")
		return
	}
	defer func() {
		released := h.Hub.Release(s)
		slog.Info("gateway session disconnected", "source_id", s.source, "platform", s.Platform(), "reason", logReason(context.Cause(ctx)), "released", released)
		if released {
			dbctx, done := context.WithTimeout(context.Background(), 3*time.Second)
			defer done()
			h.Hub.Store.UpdateGatewayPresence(dbctx, s.source, false, nil)
		}
	}()
	s.conn, err = websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{v1.Subprotocol}})
	if err != nil {
		cancel(err)
		slog.Warn("gateway websocket upgrade failed", "source_id", s.source, "platform", s.Platform(), "err", logReason(err))
		return
	}
	defer s.conn.CloseNow()
	s.conn.SetReadLimit(v1.MaxFrameBytes)
	var wg sync.WaitGroup
	defer func() { cancel(nil); wg.Wait() }()
	wg.Go(s.writer)
	if err = s.handshake(p); err != nil {
		cancel(err)
		slog.Warn("gateway handshake failed", "source_id", s.source, "platform", s.Platform(), "err", logReason(err))
		return
	}
	if !h.Hub.Activate(s) {
		cancel(errActivation)
		slog.Warn("gateway activation failed", "source_id", s.source, "platform", s.Platform(), "err", errActivation)
		return
	}
	slog.Info("gateway session online", "source_id", s.source, "platform", s.Platform(), "account_id", s.AccountID(), "effective_capabilities", len(s.caps))
	wg.Go(s.process)
	if err = s.readLoop(); err != nil {
		cancel(err)
		slog.Warn("gateway read loop failed", "source_id", s.source, "platform", s.Platform(), "err", logReason(err))
	}
}

func (s *Session) read(ctx context.Context) (v1.Frame, error) {
	typ, b, err := s.conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	if typ != websocket.MessageText {
		return nil, errProtocol
	}
	f, err := v1.DecodeWSFrame(b)
	if err != nil {
		return nil, errProtocol
	}
	var envelope struct {
		v1.WSBase
		Type string
		Data json.RawMessage
	}
	if json.Unmarshal(b, &envelope) != nil || envelope.WSBase != s.base {
		return nil, errProtocol
	}
	if envelope.Type == "action.response" {
		var a response
		if json.Unmarshal(envelope.Data, &a) != nil {
			return nil, errProtocol
		}
		if ch, ok := s.pending.LoadAndDelete(a.Echo); ok {
			ch.(chan response) <- a
		}
		return nil, nil
	}
	return f, nil
}

func (s *Session) readLoop() error {
	for {
		ctx, done := context.WithTimeout(s.ctx, 60*time.Second)
		f, err := s.read(ctx)
		done()
		if err != nil {
			if s.ctx.Err() != nil {
				return nil
			}
			return err
		}
		if f != nil {
			select {
			case s.events <- f:
			default:
				return errQueueFull
			}
		}
	}
}

type packet struct {
	ctx  context.Context
	data []byte
	done chan error
}

func (s *Session) write(ctx context.Context, kind string, data any) error {
	b, err := v1.EncodeFrame(s.frame(kind, data))
	if err != nil {
		return err
	}
	q := s.control
	if kind == "action.request" {
		q = s.requests
	}
	pkt := packet{ctx, b, make(chan error, 1)}
	select {
	case q <- pkt:
	case <-ctx.Done():
		return ctx.Err()
	case <-s.ctx.Done():
		return gateway.ErrOffline
	}
	select {
	case err := <-pkt.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-s.ctx.Done():
		return gateway.ErrOffline
	}
}

func (s *Session) writer() {
	for {
		var p packet
		select {
		case p = <-s.control:
		default:
			select {
			case <-s.ctx.Done():
				return
			case p = <-s.control:
			case p = <-s.requests:
			}
		}
		if s.ctx.Err() != nil {
			return
		}
		if p.ctx.Err() != nil {
			p.done <- p.ctx.Err()
			continue
		}
		ctx, done := context.WithTimeout(p.ctx, 5*time.Second)
		err := s.conn.Write(ctx, websocket.MessageText, p.data)
		done()
		p.done <- err
		if err != nil {
			s.cancel(err)
			return
		}
	}
}
