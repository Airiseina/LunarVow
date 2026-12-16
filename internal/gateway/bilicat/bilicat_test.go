package bilicat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"

	"testing"
	"time"

	"github.com/coder/websocket"
	"lunarvow/internal/gateway"
	"lunarvow/internal/gateway/bilicat/internal/v1"
	"lunarvow/internal/store"
)

const installation = "00112233-4455-4677-8899-aabbccddeeff"
const other = "00112233-4455-4677-8899-aabbccddeefa"

type db struct {
	gateway.Store
	p         store.GatewayPlatform
	points    []store.GatewayResumePoint
	through   int64
	candidate store.ChannelInboxEvent
	closed    bool
	presence  chan bool
	saved     chan store.GatewayPlatform
}

func (d *db) LookupGatewayPlatformByTokenHash(context.Context, string) (store.GatewayPlatform, error) {
	return d.p, nil
}

func (d *db) RecordGatewayHandshake(_ context.Context, p store.GatewayPlatform) error {
	d.saved <- p
	return nil
}

func (d *db) LoadGatewayResumePoints(context.Context, string) ([]store.GatewayResumePoint, error) {
	return d.points, nil
}

func (d *db) UpdateGatewayPresence(_ context.Context, _ string, b bool, _ json.RawMessage) error {
	d.presence <- b
	return nil
}

func (d *db) RecordChannelInboxEvent(_ context.Context, e store.ChannelInboxEvent) (store.ChannelInboxResult, error) {
	r := store.ChannelInboxResult{ReceivedThrough: d.through, Disposition: "stored"}
	switch {
	case e.Ordinal <= d.through:
		r.Disposition = "duplicate"
	case e.Ordinal != d.through+1:
		r.OutOfOrder = true
	default:
		d.through++
		r.ReceivedThrough++
		if e.Filtered {
			r.Disposition = "filtered"
		} else if e.Kind == "dm.message" {
			d.candidate = e
		}
	}
	return r, nil
}

func (d *db) CloseChannelWindow(_ context.Context, w store.ChannelWindowEnd) (store.ChannelInboxResult, error) {
	r := store.ChannelInboxResult{ReceivedThrough: d.through, OutOfOrder: w.RecordCount != d.through}
	if !r.OutOfOrder && !d.closed {
		r.Disposition = "stored"
		r.Candidate = d.candidate
		r.EventID = "event"
		d.closed = true
	} else {
		r.Disposition = "duplicate"
	}
	return r, nil
}

type client struct {
	*testing.T
	hub    *gateway.Hub
	db     *db
	url    string
	ctx    context.Context
	conn   *websocket.Conn
	base   v1.WSBase
	ready  chan gateway.InboundMessage
	alerts chan gateway.PlatformAlert
}

func setup(t *testing.T, mode string) *client {
	t.Helper()
	d := &db{
		p: store.GatewayPlatform{SourceID: "source",
			Platform:            "bilibili",
			Protocol:            v1.Subprotocol,
			AccountID:           "1",
			Enabled:             true,
			TokenHash:           store.GatewayTokenHash("test"),
			GrantedCapabilities: []string{"im.receive", "video.inspect", "dm.text", "dm.delivery", "admin.reset"}},
		presence: make(chan bool, 16),
		saved:    make(chan store.GatewayPlatform, 4),
	}
	if mode != "bootstrap" {
		d.p.StoreID = installation
		d.p.CheckpointRevision = 2
		d.p.BaselineAt = new(time.Now())
	}
	if mode == "restored" || mode == "reset" {
		d.p.StoreID = other
		n := 1
		if mode == "reset" {
			n = 2500
		}
		for i := range n {
			d.points = append(d.points, store.GatewayResumePoint{PeerID: strconv.Itoa(i + 2), Watermark: "5", Anchor: "complete"})
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	t.Cleanup(cancel)
	c := &client{T: t, ctx: ctx, hub: gateway.NewHub(d), db: d, ready: make(chan gateway.InboundMessage, 8), alerts: make(chan gateway.PlatformAlert, 8)}
	c.hub.OnInboundReady = func(m gateway.InboundMessage) { c.ready <- m }
	c.hub.OnAlert = func(a gateway.PlatformAlert) { c.alerts <- a }
	srv := httptest.NewServer(NewHandler(c.hub))
	t.Cleanup(srv.Close)
	c.url = "ws" + srv.URL[4:] + Path
	return c
}

func (c *client) dial(header, val, proto string, want int) {
	c.Helper()
	h := http.Header{}
	for k, v := range map[string]string{"Authorization": "Bearer test", "X-Client-Role": "Universal", "X-Self-ID": "1", "X-Instance-ID": other, "X-Store-ID": installation} {
		h.Set(k, v)
	}
	if header != "" {
		h.Set(header, val)
	}
	conn, res, err := websocket.Dial(c.ctx, c.url, &websocket.DialOptions{HTTPHeader: h, Subprotocols: []string{proto}})
	if res == nil || res.StatusCode != want {
		c.Fatalf("want %d got %v %v", want, res, err)
	}
	if want != 101 {
		return
	}
	if err != nil || conn.Subprotocol() != v1.Subprotocol {
		c.Fatal(err)
	}
	c.conn = conn
	c.Cleanup(func() { conn.CloseNow() })
	conn.SetReadLimit(v1.MaxFrameBytes)
	w := c.read().(*v1.Welcome)
	if w.Data.MaxActions != 8 || w.Data.HeartbeatMS != 20000 || w.Data.MaxUnacked != 32 || w.Data.AckTimeoutMS != 10000 || w.Data.MaxFrameBytes != 262144 {
		c.Fatal(w)
	}
	c.base = w.WSBase
}

func (c *client) read() v1.Frame {
	c.Helper()
	_, b, err := c.conn.Read(c.ctx)
	if err != nil {
		c.Fatal(err)
	}
	f, err := v1.DecodeWSFrame(b)
	if err != nil {
		c.Fatal(err)
	}
	return f
}

func (c *client) send(kind string, d any) {
	c.Helper()
	b, err := v1.EncodeFrame(v1.Wire[any]{WSBase: c.base, Type: kind, At: utc(time.Now()), Data: d})
	if err != nil {
		c.Fatal(err)
	}
	if err = c.conn.Write(c.ctx, websocket.MessageText, b); err != nil {
		c.Fatal(err)
	}
}

func (c *client) lifecycle(phase string) {
	rev := int64(0)
	if c.db.p.StoreID == installation {
		rev = c.db.p.CheckpointRevision
	}
	c.send("meta.lifecycle", v1.LifecycleData{Phase: phase, InstanceID: other, StoreID: installation, CheckpointRevision: rev, Version: "1", Capabilities: append(capabilities(c.db.p.GrantedCapabilities), v1.CapRelation), Health: v1.Health{State: "ready", Auth: "ok", Baseline: "ready", Circuits: []v1.Circuit{}}})
}

func (c *client) connect(mode string) {
	c.Helper()
	c.dial("", "", v1.Subprotocol, 101)
	c.lifecycle("connected")
	rev := c.db.p.CheckpointRevision
	if mode != "resume" {
		rev++
		var id v1.UUID
		switch f := c.read().(type) {
		case *v1.ReadyBaseline:
			if f.Data.Mode != mode {
				c.Fatal(f)
			}
			id = f.Data.RestoreID
		case *v1.ReadyRestored:
			if mode != "restored" || len(f.Data.Points) != 1 || f.Data.Points[0].Watermark != "5" {
				c.Fatal(f)
			}
			id = f.Data.RestoreID
		default:
			c.Fatal(f)
		}
		if len(c.db.saved) != 0 || c.hub.OnlineStatus("source") {
			c.Fatal("early commit")
		}
		c.send("meta.restored_ack", v1.RestoredAckData{RestoreID: id, StoreID: installation, CheckpointRevision: rev})
	}
	f := c.read().(*v1.ReadyResume)
	if f.Data.CheckpointRevision != rev || slices.Contains(f.Data.Enabled, v1.CapRelation) {
		c.Fatal(f)
	}
	if p := <-c.db.saved; p.StoreID != installation || p.BaselineAt == nil || p.CheckpointRevision != rev {
		c.Fatal(p)
	}
	for !c.hub.OnlineStatus("source") {
		select {
		case <-c.ctx.Done():
			c.Fatal("offline")
		case <-time.After(time.Millisecond):
		}
	}
}

func TestHandshake(t *testing.T) {
	for _, m := range []string{"bootstrap", "resume", "restored", "reset"} {
		t.Run(m, func(t *testing.T) {
			c := setup(t, m)
			c.connect(m)
			if m == "reset" && (<-c.alerts).Scope != "storage" {
				t.Fatal("missing alert")
			}
			c.dial("X-Store-ID", other, v1.Subprotocol, 409)
		})
	}
}

func TestAuth(t *testing.T) {
	c := setup(t, "resume")
	c.dial("Authorization", "Bearer bad", v1.Subprotocol, 401)
	c.dial("Authorization", "", v1.Subprotocol, 401)
	c.dial("X-Client-Role", "wrong", v1.Subprotocol, 403)
	c.dial("X-Store-ID", "wrong", v1.Subprotocol, 403)
	c.dial("X-Self-ID", "2", v1.Subprotocol, 403)
	c.dial("", "", "bilicat.v2", 426)
}

func TestWrongRestoreAck(t *testing.T) {
	c := setup(t, "bootstrap")
	c.dial("", "", v1.Subprotocol, 101)
	c.lifecycle("connected")
	f := c.read().(*v1.ReadyBaseline)
	c.send("meta.restored_ack", v1.RestoredAckData{RestoreID: f.Data.RestoreID, StoreID: other, CheckpointRevision: f.Data.CheckpointRevision})
	if _, _, err := c.conn.Read(c.ctx); err == nil || c.ctx.Err() != nil || len(c.db.saved) != 0 || c.hub.OnlineStatus("source") {
		t.Fatal("accepted wrong restore identity", err)
	}
}

func TestReconnect(t *testing.T) {
	c := setup(t, "resume")
	c.connect("resume")
	old := c.conn
	c.connect("resume")
	if _, _, err := old.Read(c.ctx); err == nil || c.ctx.Err() != nil || !c.hub.OnlineStatus("source") {
		t.Fatal("replacement lost", err)
	}
	if err := c.hub.Disconnect("source", "rotated"); err != nil || c.hub.OnlineStatus("source") {
		t.Fatal(err)
	}
	if _, _, err := c.conn.Read(c.ctx); err == nil || c.ctx.Err() != nil {
		t.Fatal("still connected", err)
	}
}
