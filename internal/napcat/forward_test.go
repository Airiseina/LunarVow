package napcat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestForwardReceiptShapes(t *testing.T) {
	for _, v := range []struct{ data, want string }{
		{`{"message_id":123}`, "123"}, {`{"message_id":"9007199254740993"}`, "9007199254740993"}, {`{"message_id":-2}`, "-2"},
		{`{"res_id":"forward-resource-123"}`, "forward-resource-123"}, {`123`, "123"}, {`"forward-id"`, "forward-id"}, {`9223372036854775808`, "9223372036854775808"},
		{`{"message_id":0,"res_id":"resource"}`, "resource"}, {`{"message_id":0}`, ""}, {`{"res_id":""}`, ""}, {`0`, ""}, {`-0`, ""}, {`"0"`, ""}, {`null`, ""}, {`true`, ""}, {`[]`, ""}, {`{}`, ""}, {`1.5`, ""},
	} {
		t.Run(v.data, func(t *testing.T) {
			zero := 0
			r := Response{Status: "ok", Retcode: &zero, Data: json.RawMessage(v.data)}
			state, _, id := r.Outcome()
			if v.want != "" {
				if state != "confirmed" || id != v.want {
					t.Fatal(state, id)
				}
			} else if state != "unknown" || id != "" {
				t.Fatal(state, id)
			}
		})
	}
}

func TestForwardMayOutliveDefaultRequestTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			var req struct{ Action, Echo string }
			if wsjson.Read(ctx, conn, &req) != nil {
				return
			}
			var data any
			switch req.Action {
			case "get_login_info":
				data = map[string]int{"user_id": 10001}
			case "get_status":
				data = map[string]bool{"online": true}
			default:
				select {
				case <-ctx.Done():
					return
				case <-time.After(80 * time.Millisecond):
				}
				data = map[string]string{"res_id": "forward-receipt"}
			}
			if wsjson.Write(ctx, conn, map[string]any{"status": "ok", "retcode": 0, "echo": req.Echo, "data": data}) != nil {
				return
			}
		}
	}))
	defer server.Close()
	c := New("ws"+strings.TrimPrefix(server.URL, "http"), "test-token", "10001", 25*time.Millisecond, server.Client())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx, func(context.Context, json.RawMessage) error { return nil }, func(context.Context, bool) error { return nil })
	}()
	defer func() { cancel(); <-done }()
	until := time.Now().Add(time.Second)
	for !c.Ready() && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if !c.Ready() {
		t.Fatal("client not ready")
	}
	r, attempted, err := c.Send(ctx, "send_group_forward_msg", nil, "forward")
	if err != nil || !attempted {
		t.Fatal("forward hit the ordinary timeout", err)
	}
	if state, _, _ := r.Outcome(); state != "confirmed" {
		t.Fatal(r)
	}
	if c.Timeout != 25*time.Millisecond || c.requestTimeout("send_private_msg") != c.Timeout || c.requestTimeout("send_private_forward_msg") != 30*time.Second {
		t.Fatal("default timeout changed")
	}
	short, stop := context.WithTimeout(ctx, 5*time.Millisecond)
	defer stop()
	if _, attempted, err = c.Send(short, "send_private_forward_msg", nil, "short-forward"); err == nil || !attempted {
		t.Fatal("explicit shorter deadline ignored", err)
	}
}
