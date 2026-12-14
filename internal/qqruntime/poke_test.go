package qqruntime

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

type pokeDeliveryLedger struct {
	*traceFixture
	state, code, receipt string
}

func (*pokeDeliveryLedger) TaskDeliveryActive(context.Context, *store.QQDelivery) (bool, error) {
	return true, nil
}
func (*pokeDeliveryLedger) DeliveryParticipationActive(context.Context, *store.QQDelivery, qq.Policy) (bool, error) {
	return true, nil
}
func (f *pokeDeliveryLedger) Finish(_ context.Context, _ string, _ int64, state, code, receipt string, _ ...string) error {
	f.state, f.code, f.receipt = state, code, receipt
	return nil
}

func TestFailedPokeKeepsConfirmedTextDelivery(t *testing.T) {
	actions := make(chan string, 8)
	ready := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			var req struct{ Action, Echo string }
			if wsjson.Read(r.Context(), conn, &req) != nil {
				return
			}
			status, code := "ok", 0
			var data any
			switch req.Action {
			case "get_login_info":
				data = map[string]any{"user_id": 10001}
			case "get_status":
				data = map[string]any{"online": true}
			case "send_private_msg":
				data = map[string]any{"message_id": 42}
				actions <- req.Action
			default:
				status, code = "failed", 1404
				actions <- req.Action
			}
			if wsjson.Write(r.Context(), conn, map[string]any{"status": status, "retcode": code, "data": data, "echo": req.Echo}) != nil {
				return
			}
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c := napcat.New("ws"+strings.TrimPrefix(server.URL, "http"), "", "10001", time.Second, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx, func(context.Context, json.RawMessage) error { return nil }, func(_ context.Context, online bool) error {
			if online {
				ready <- struct{}{}
			}
			return nil
		})
	}()
	defer func() { cancel(); <-done }()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// The observer precedes the ready flag by only a few instructions.
	for !c.Ready() {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	r := Runtime{Client: c, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	f := &pokeDeliveryLedger{traceFixture: &traceFixture{}}
	expires := time.Now().Add(time.Minute)
	d := &store.QQDelivery{ActionID: "poke", Kind: "dm", Operation: "send_private_msg", Text: "喝水去", PokeTarget: "20001", ExpiresAt: &expires, Payload: []byte(`{"user_id":20001,"message":[{"type":"text","data":{"text":"喝水去"}}]}`)}
	r.deliver(ctx, f, d)
	if f.state != "confirmed" || f.receipt != "42" {
		t.Fatal(f.state, f.code, f.receipt)
	}
	for _, want := range []string{"send_private_msg", "friend_poke", "send_poke"} {
		select {
		case got := <-actions:
			if got != want {
				t.Fatal(got, want)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
