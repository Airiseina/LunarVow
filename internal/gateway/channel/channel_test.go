package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"lunarvow/internal/gateway"
	"lunarvow/internal/model"
	"lunarvow/internal/store"
)

type fixture struct {
	turns chan *store.GatewayTurn
	*store.Store
	gateway.Models
	p       store.GatewayPlatform
	saved   chan store.GatewayPlatform
	seen    bool
	actions chan store.GatewayAction
	settled chan string
	alerts  chan gateway.PlatformAlert
	health  chan json.RawMessage
}

func (d *fixture) LookupGatewayPlatformByTokenHash(context.Context, string) (store.GatewayPlatform, error) {
	return d.p, nil
}
func (d *fixture) GetGatewayPlatformBySourceID(context.Context, string) (store.GatewayPlatform, error) {
	return d.p, nil
}
func (d *fixture) RecordGatewayHandshake(_ context.Context, p store.GatewayPlatform) error {
	d.saved <- p
	return nil
}
func (d *fixture) UpdateGatewayPresence(_ context.Context, _ string, on bool, b json.RawMessage) error {
	if on {
		d.health <- b
	}
	return nil
}
func (d *fixture) RecordChannelInboxEvent(_ context.Context, e store.ChannelInboxEvent) (store.ChannelInboxResult, error) {
	r := store.ChannelInboxResult{Disposition: "stored", ThreadID: "thread", EventID: "event", Seq: "1"}
	if d.seen {
		r.Disposition = "duplicate"
	} else if e.Filtered {
		r.Disposition = "filtered"
	}
	if r.Disposition == "stored" && len(d.turns) < cap(d.turns) {
		d.turns <- &store.GatewayTurn{EventID: r.EventID, ThreadID: r.ThreadID, AccountID: d.p.AccountID, Platform: d.p.Platform, Message: e, Deadline: time.Now().Add(time.Minute)}
	}
	d.seen = true
	return r, nil
}
func (d *fixture) ClaimGatewayTurn(context.Context, string) (*store.GatewayTurn, error) {
	select {
	case t := <-d.turns:
		return t, nil
	default:
		return nil, nil
	}
}
func (d *fixture) SweepGatewayTurns(context.Context) ([]string, error) { return nil, nil }
func (d *fixture) SweepGatewayActions(context.Context) error           { return nil }
func (d *fixture) TransitionGatewayTurn(context.Context, store.GatewayTurn, string, string) error {
	return nil
}
func (d *fixture) ApprovedGatewayBinding(context.Context, string, string) (*store.PlatformBinding, error) {
	return nil, nil
}
func (d *fixture) GetChannelSendState(context.Context, string, string) (store.ChannelSendState, error) {
	return store.ChannelSendState{}, nil
}
func (d *fixture) ListChannelL0History(context.Context, string, string, int) ([]store.ChannelHistoryMessage, error) {
	return nil, nil
}
func (d *fixture) ListBotPublicMemories(context.Context, int) ([]string, error) { return nil, nil }
func (d *fixture) ListUnresolvedGatewayActions(context.Context, string) ([]store.GatewayAction, error) {
	return nil, nil
}
func (d *fixture) Chat(_ context.Context, _ string, m []model.Message, _ func(context.Context) bool) (string, error) {
	return "reply " + m[len(m)-1].Text, nil
}
func (d *fixture) EnqueueGatewayOutboundAction(_ context.Context, a store.GatewayAction) (string, error) {
	a.ActionID = a.Operation
	d.actions <- a
	return a.ActionID, nil
}
func (d *fixture) ClaimGatewayOutbox(context.Context, string) (*store.GatewayAction, error) {
	select {
	case a := <-d.actions:
		return &a, nil
	default:
		return nil, nil
	}
}
func (d *fixture) SettleGatewayOutboxConfirmed(_ context.Context, _ store.GatewayAction, id, _ string) error {
	d.settled <- id
	return nil
}
func (d *fixture) SettleGatewayOutboxUnknown(context.Context, store.GatewayAction, string) error {
	d.settled <- "unknown"
	return nil
}

type client struct {
	*testing.T
	*fixture
	hub  *gateway.Hub
	ctx  context.Context
	conn *websocket.Conn
	url  string
}

func setup(t *testing.T, platform string, timeout time.Duration) *client {
	d := &fixture{turns: make(chan *store.GatewayTurn, 2), p: store.GatewayPlatform{SourceID: "src", AccountID: "42", Platform: platform, Protocol: "channel.v1", Enabled: true, TokenHash: store.GatewayTokenHash("token"), GrantedCapabilities: []string{"im.receive", "im.send_text", "content.inspect", "content.browse", "admin.reset_circuit", "extra"}, Settings: store.GatewayPlatformSettings{DMEnabled: true, DMReplyMaxChars: 100}}, saved: make(chan store.GatewayPlatform, 3), actions: make(chan store.GatewayAction, 2), settled: make(chan string, 2), alerts: make(chan gateway.PlatformAlert, 2), health: make(chan json.RawMessage, 4)}
	h := gateway.NewHub(d)
	h.OnAlert = func(a gateway.PlatformAlert) { d.alerts <- a }
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	handler := NewHandler(h)
	if timeout > 0 {
		handler.watchdog = timeout
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	t.Cleanup(stop)
	return &client{T: t, fixture: d, hub: h, ctx: ctx, url: "ws" + strings.TrimPrefix(srv.URL, "http") + Path}
}
func (c *client) headers() http.Header {
	h := http.Header{}
	h.Set("Authorization", "Bearer token")
	h.Set("X-Account-ID", "42")
	h.Set("X-Platform", c.p.Platform)
	return h
}
func (c *client) dial() {
	conn, _, err := websocket.Dial(c.ctx, c.url, &websocket.DialOptions{HTTPHeader: c.headers(), Subprotocols: []string{Subprotocol}})
	if err != nil {
		c.Fatal(err)
	}
	c.conn = conn
	c.Cleanup(func() { conn.CloseNow() })
}
func (c *client) write(kind string, d any) {
	raw, err := json.Marshal(d)
	if err != nil {
		c.Fatal(err)
	}
	if err = wsjson.Write(c.ctx, c.conn, frame{"1.0", kind, "session", time.Now(), raw}); err != nil {
		c.Fatal(err)
	}
}
func (c *client) read(kind string) map[string]any {
	c.Helper()
	var f frame
	if err := wsjson.Read(c.ctx, c.conn, &f); err != nil {
		c.Fatal(err)
	}
	var m map[string]any
	if f.Type != kind || json.Unmarshal(f.Data, &m) != nil {
		c.Fatalf("%s %s", f.Type, f.Data)
	}
	return m
}
func (c *client) hello(id string) {
	c.write("meta.hello", map[string]any{"platform": c.p.Platform, "account_id": "42", "display_name": "name", "store_id": id, "instance_id": "instance", "version": "1", "browse_schema": []any{map[string]string{"key": "forums"}}, "capabilities": []string{"im.receive", "im.send_text", "content.inspect", "content.browse", "admin.reset_circuit", "not_granted"}, "health": map[string]any{"state": "ready"}})
}
func (c *client) connect() {
	c.dial()
	c.hello("00112233-4455-4677-8899-aabbccddeeff")
	ready := c.read("meta.ready")
	p := <-c.saved
	if !slices.Equal(p.GrantedCapabilities, c.p.GrantedCapabilities) || !slices.Contains(p.AdvertisedCapabilities, "not_granted") || string(p.BrowseSchema) != `[{"key":"forums"}]` || p.DisplayName != "name" || ready["heartbeat_ms"] != float64(20000) || ready["max_unacked"] != float64(32) {
		c.Fatal(p, ready)
	}
	b, _ := json.Marshal(ready["granted_capabilities"])
	if string(b) != `["im.receive","im.send_text","content.inspect","content.browse","admin.reset_circuit"]` {
		c.Fatal(string(b))
	}
	for !c.hub.OnlineStatus("src") {
		select {
		case <-c.ctx.Done():
			c.Fatal("not activated")
		case <-time.After(time.Millisecond):
		}
	}
}
func TestDiscoveryAndAuth(t *testing.T) {
	for _, platform := range []string{"douyin", "tieba"} {
		t.Run(platform, func(t *testing.T) {
			c := setup(t, platform, 0)
			c.connect()
			for _, tc := range []struct {
				k, v   string
				status int
			}{{"Authorization", "", 401}, {"Authorization", "Bearer bad", 401}, {"X-Account-ID", "x", 403}, {"X-Platform", "x", 403}, {"Sec-WebSocket-Protocol", "x", 426}, {"X-Store-ID", "other", 409}} {
				req, _ := http.NewRequestWithContext(c.ctx, "GET", "http"+strings.TrimPrefix(c.url, "ws"), nil)
				req.Header = c.headers()
				req.Header.Set("Sec-WebSocket-Protocol", Subprotocol)
				req.Header.Set(tc.k, tc.v)
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				res.Body.Close()
				if res.StatusCode != tc.status {
					t.Fatal(tc, res.StatusCode)
				}
			}
			c.dial()
			c.hello("other")
			if _, _, err := c.conn.Read(c.ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
				t.Fatal(err)
			}
			c.connect()
		})
	}
}
func TestDisabledOrWrongProtocol(t *testing.T) {
	for _, disabled := range []bool{true, false} {
		c := setup(t, "tieba", 0)
		if disabled {
			c.p.Enabled = false
		} else {
			c.p.Protocol = "bilicat.v1"
		}
		_, resp, err := websocket.Dial(c.ctx, c.url, &websocket.DialOptions{HTTPHeader: c.headers(), Subprotocols: []string{Subprotocol}})
		if err == nil || resp == nil || resp.StatusCode != 403 {
			t.Fatal(resp, err)
		}
	}
}
func TestRejectedFrames(t *testing.T) {
	for _, data := range []string{`{"v":"1.0","type":"meta.hello","session_id":"s","at":"2026-12-16T00:00:00Z","data":{"platform":"tieba","account_id":"42","store_id":"a","instance_id":"b","browse_schema":[{"key":1,"k\u0065y":2}]}}`, strings.Repeat(" ", 256<<10) + "{}", "{}{}", string([]byte{255}), "binary"} {
		c := setup(t, "tieba", 0)
		c.dial()
		typ := websocket.MessageText
		if data == "binary" {
			typ = websocket.MessageBinary
		}
		c.conn.Write(c.ctx, typ, []byte(data))
		if _, _, err := c.conn.Read(c.ctx); err == nil || c.ctx.Err() != nil {
			t.Fatal(err)
		}
	}
}
func (c *client) respond(op string, result any) map[string]any {
	m := c.read("action.request")
	if m["action"] != op || m["echo"] == "" {
		c.Fatal(m)
	}
	c.write("action.response", map[string]any{"echo": m["echo"], "action": op, "status": "ok", "result": result})
	return m["params"].(map[string]any)
}
func TestRuntimeReply(t *testing.T) {
	c := setup(t, "douyin", 0)
	runtime := gateway.NewRuntime(c.hub, c.fixture, c.fixture)
	go runtime.Run(c.ctx)
	c.connect()
	msg := map[string]any{"event_id": "wire", "thread_kind": "dm", "peer_id": "peer", "text": "hi", "occurred_at": time.Now()}
	c.write("im.message", msg)
	if c.read("im.ack")["disposition"] != "stored" {
		t.Fatal("not stored")
	}
	p := c.respond("im.send", map[string]any{"outcome": "confirmed", "platform_msg_id": "sent"})
	if p["action_id"] != "im.send" || p["reply_to_id"] != "wire" || p["text"] != "reply hi" {
		t.Fatal(p)
	}
	select {
	case id := <-c.settled:
		if id != "sent" {
			t.Fatal(id)
		}
	case <-c.ctx.Done():
		t.Fatal("no settlement")
	}
	c.write("im.message", msg)
	if c.read("im.ack")["disposition"] != "duplicate" {
		t.Fatal("not duplicate")
	}
}
func TestActionsAndHealth(t *testing.T) {
	c := setup(t, "tieba", 0)
	c.connect()
	done := make(chan gateway.OutboundResult, 1)
	for _, outcome := range []string{"confirmed", "not_sent", "unconfirmed", "lookup"} {
		op := "im.send"
		if outcome == "lookup" {
			op = "im.get_delivery"
			go func() { r, _ := c.hub.GetDelivery(c.ctx, "src", "id", "key"); done <- r }()
		} else {
			go func() {
				r, _ := c.hub.SendDM(c.ctx, "src", gateway.OutboundRequest{ActionID: "id", IdempotencyKey: "key", PeerID: "42", ExpiresAt: time.Now().Add(time.Minute)})
				done <- r
			}()
		}
		want := outcome
		if outcome == "lookup" {
			want = "confirmed"
		}
		c.respond(op, map[string]any{"outcome": want, "platform_msg_id": "msg", "retryable": true, "retry_after_ms": 200, "code": "test"})
		if want == "unconfirmed" {
			want = "unknown"
		}
		if r := <-done; r.Outcome != want || r.Retryable != (want == "not_sent") || want == "not_sent" && r.RetryAfterMS != 200 {
			t.Fatal(r)
		}
	}
	browsed := make(chan gateway.BrowseResult, 1)
	go func() {
		r, _ := c.hub.BrowseFeed(c.ctx, "src", gateway.BrowseRequest{Limit: 2, Cursor: "page"})
		browsed <- r
	}()
	p := c.respond("content.browse", map[string]any{"items": []any{map[string]any{"external_id": "post", "cover": "ignored"}}})
	if r := <-browsed; p["cursor"] != "page" || len(r.Items) != 1 || r.Items[0].ExternalID != "post" {
		t.Fatal(p, r)
	}
	inspected := make(chan gateway.InspectEvidence, 1)
	go func() {
		r, _ := c.hub.InspectVideo(c.ctx, gateway.VideoRef{Platform: "tieba", URL: "url"})
		inspected <- r
	}()
	p = c.respond("content.inspect", map[string]any{"official_summary": "summary"})
	if r := <-inspected; r.OfficialSummary != "summary" || p["timeout_ms"].(float64) > 6000 {
		t.Fatal(p, r)
	}
	reset := make(chan error, 1)
	go func() { reset <- c.hub.ResetCircuit(c.ctx, "src", "browse", 3) }()
	p = c.respond("admin.reset_circuit", map[string]any{})
	if err := <-reset; err != nil || p["expected_revision"] != float64(3) {
		t.Fatal(p, err)
	}
	c.write("status.changed", map[string]any{"scope": "browse", "current": "open"})
	select {
	case a := <-c.alerts:
		if a.Current != "open" {
			t.Fatal(a)
		}
	case <-c.ctx.Done():
		t.Fatal("no alert")
	}
	c.write("meta.heartbeat", map[string]any{})
	for range 2 {
		select {
		case h := <-c.health:
			if !strings.Contains(string(h), "open") {
				t.Fatal(string(h))
			}
		case <-c.ctx.Done():
			t.Fatal("no health")
		}
	}
}
func TestHeartbeatTimeout(t *testing.T) {
	c := setup(t, "tieba", 150*time.Millisecond)
	c.connect()
	if _, _, err := c.conn.Read(c.ctx); err == nil || c.ctx.Err() != nil {
		t.Fatal(err)
	}
}
