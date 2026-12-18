package bilicat

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"lunarvow/internal/gateway/bilicat/internal/v1"
)

func incomingMessage() v1.IncomingData {
	return v1.IncomingData{
		ReliableHead: v1.ReliableHead{EventID: "dm:1:2:3",
			WindowID: other,
			Ordinal:  1},
		MsgHead: v1.MsgHead{PeerID: "2",
			MsgKey:      "3",
			Seq:         "4",
			Mode:        "poll",
			Eligibility: "eligible",
			OccurredAt:  new(utc(time.Now()))},
		SenderID:   "2",
		ReceiverID: "1",
		MsgType:    1,
		Content: v1.TextContent{Kind: "text",
			Text: "hello"},
		ReadStatus: "unread",
	}
}

// Hijacked WebSocket handlers from earlier tests can still log during cleanup.
type logCapture struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logCapture) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logCapture) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func TestUngrantedDMDisconnect(t *testing.T) {
	var logs logCapture
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	c := setup(t, "resume")
	c.db.p.GrantedCapabilities = nil
	c.dial("Authorization", "Bearer secret-token", v1.Subprotocol, 401)
	c.connect("resume")
	msg := incomingMessage()
	msg.Content = v1.TextContent{Kind: "text", Text: "private-message"}
	c.send("dm.message", msg)
	if _, _, err := c.conn.Read(c.ctx); err == nil || c.ctx.Err() != nil {
		t.Fatal("expected disconnect", err)
	}
	select {
	case <-c.db.presence:
	case <-c.ctx.Done():
		t.Fatal("session not released")
	}
	if c.db.through != 0 || len(c.ready) != 0 || c.hub.OnlineStatus("source") {
		t.Fatal("ungranted message accepted")
	}
	got := logs.String()
	for _, want := range []string{"status=401", "effective_capabilities=0", "gateway rejected ungranted frame", "frame_type=dm.message", "source_id=source", "capability=im.receive", "gateway session disconnected", `reason="unsupported or ungranted capability"`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in logs", want)
		}
	}
	if strings.Contains(got, "private-message") || strings.Contains(got, "secret-token") {
		t.Fatal("sensitive data logged")
	}
}

func TestReliable(t *testing.T) {
	c := setup(t, "resume")
	c.connect("resume")
	msg := incomingMessage()
	ack := func(want v1.AckDisposition, n int64) {
		t.Helper()
		a := c.read().(*v1.Ack).Data
		if a.Disposition != want || a.ReceivedThrough != n || a.PeerID != "2" || a.WindowID != other {
			t.Fatal(a)
		}
	}
	c.send("dm.message", msg)
	ack("stored", 1)
	c.send("dm.message", msg)
	ack("duplicate", 1)
	obs := v1.ObservedData{
		ReliableHead: v1.ReliableHead{EventID: "self:1:2:5",
			WindowID: other,
			Ordinal:  3},
		MsgHead: v1.MsgHead{PeerID: "2",
			MsgKey:      "5",
			Seq:         "2",
			Mode:        "poll",
			Eligibility: "ineligible"},
		MsgType: 1,
	}
	c.send("dm.self_observed", obs)
	n := c.read().(*v1.Nack).Data
	if n.Code != "out_of_order" || *n.ExpectedOrdinal != 2 || *n.ReceivedThrough != 1 {
		t.Fatal(n)
	}
	obs.Ordinal = 2
	c.send("dm.self_observed", obs)
	ack("stored", 2)
	c.send("dm.revoked", v1.RevokedData{ReliableHead: v1.ReliableHead{EventID: "revoke:1:2:6", WindowID: other, Ordinal: 3}, MsgHead: v1.MsgHead{PeerID: "2", MsgKey: "6", Seq: "5", Mode: "poll", Eligibility: "ineligible"}, TargetMsgKey: "8", SenderID: "2"})
	ack("stored", 3)
	msg.Ordinal = 4
	msg.EventID = "dm:1:2:7"
	msg.MsgKey = "7"
	msg.Eligibility = "ineligible"
	c.send("dm.message", msg)
	ack("filtered", 4)
	end := v1.WindowEndData{
		EventID:     "end:" + other,
		WindowID:    other,
		PeerID:      "2",
		OldAnchor:   "0",
		TopSeq:      "6",
		CoveredTo:   "6",
		Coverage:    "complete",
		RecordCount: 5,
		BaselineAt:  utc(time.Now()),
	}
	c.send("dm.window_end", end)
	if *c.read().(*v1.Nack).Data.ExpectedOrdinal != 5 {
		t.Fatal("count mismatch")
	}
	if len(c.ready) != 0 {
		t.Fatal("premature reply")
	}
	end.RecordCount = 4
	c.send("dm.window_end", end)
	ack("closed", 4)
	select {
	case m := <-c.ready:
		if !m.WindowClosed || m.Text != "hello" || m.ThreadKey != "bilibili_im:1:dm:2" {
			t.Fatal(m)
		}
	case <-c.ctx.Done():
		t.Fatal("missing callback")
	}
	c.send("dm.window_end", end)
	ack("closed", 4)
	c.send("meta.heartbeat", v1.HeartbeatData{State: "ready"})
	if !<-c.db.presence || len(c.ready) > 0 {
		t.Fatal("presence or duplicate callback")
	}
	for _, scope := range []string{"video.popular", "video.recommend"} {
		c.send("status.changed", v1.StatusData{Scope: scope, Previous: "closed", Current: "open", Reason: "RISK"})
		if (<-c.alerts).Scope != scope || !<-c.db.presence {
			t.Fatal(scope)
		}
	}
	c.send("status.changed", v1.StatusData{Scope: "dm.write", Previous: "closed", Current: "open", Reason: "risk"})
	if (<-c.alerts).Current != "open" || !<-c.db.presence {
		t.Fatal("status")
	}
	c.lifecycle("draining")
	if (<-c.alerts).Current != "draining" || <-c.db.presence {
		t.Fatal("drain")
	}
	if _, _, err := c.conn.Read(c.ctx); err == nil || c.ctx.Err() != nil {
		t.Fatal("expected disconnect", err)
	}
}

func TestStrict(t *testing.T) {
	for _, b := range []string{`{"a":[{"n":1,"\u006e":2}]}`, `{} {}`, "\xff", strings.Repeat(" ", v1.MaxFrameBytes+1)} {
		if _, err := v1.DecodeWSFrame([]byte(b)); err == nil {
			t.Fatal("bad JSON accepted")
		}
	}
	for _, m := range []string{"duplicate", "oversize", "binary"} {
		t.Run(m, func(t *testing.T) {
			c := setup(t, "resume")
			c.connect("resume")
			b, err := v1.EncodeFrame(v1.Heartbeat{WSBase: c.base, Type: "meta.heartbeat", At: utc(time.Now()), Data: v1.HeartbeatData{State: "ready"}})
			if err != nil {
				t.Fatal(err)
			}
			typ := websocket.MessageText
			switch m {
			case "duplicate":
				b = []byte(strings.Replace(string(b), `"state":`, `"state":"ready","state":`, 1))
			case "oversize":
				b = append(b, []byte(strings.Repeat(" ", v1.MaxFrameBytes))...)
			case "binary":
				typ = websocket.MessageBinary
			}
			c.conn.Write(c.ctx, typ, b)
			if _, _, err = c.conn.Read(c.ctx); err == nil || c.ctx.Err() != nil {
				t.Fatal("invalid frame did not disconnect", err)
			}
		})
	}
}
