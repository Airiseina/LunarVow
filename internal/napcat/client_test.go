package napcat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"lunarvow/internal/diagnostics"
)

func TestWebSocketMatchesConcurrentReceiptsAndDoesNotRetryUncertainSend(t *testing.T) {
	var sends, links atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing bearer token")
			w.WriteHeader(401)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			var req struct {
				Action, Echo string
				Params       map[string]any
			}
			if wsjson.Read(r.Context(), c, &req) != nil {
				return
			}
			var data any
			switch req.Action {
			case "get_login_info":
				data = map[string]any{"user_id": 10001}
			case "get_status":
				data = map[string]any{"online": true}
			case "get_friend_list":
				data = []map[string]any{{"user_id": int64(9007199254740993), "nickname": "test"}, {"user_id": "20001"}, {"user_id": 10001}}
			default:
				sends.Add(1)
				if req.Echo == "never-reply" {
					continue
				}
				data = map[string]any{"message_id": 321}
			}
			if wsjson.Write(r.Context(), c, map[string]any{"status": "ok", "retcode": 0, "echo": req.Echo, "data": data}) != nil {
				return
			}
		}
	}))
	defer server.Close()
	httpClient := diagnostics.NewClient()
	defer httpClient.CloseIdleConnections()
	c := New("ws"+strings.TrimPrefix(server.URL, "http"), "test-token", "10001", 200*time.Millisecond, httpClient)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx, func(context.Context, json.RawMessage) error { return nil }, func(_ context.Context, online bool) error {
			if online {
				links.Add(1)
			}
			return nil
		})
	}()
	defer func() { cancel(); <-done }()
	until := time.Now().Add(3 * time.Second)
	for !c.Ready() && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if !c.Ready() {
		t.Fatal("did not connect")
	}
	friends, err := c.FriendIDs(ctx)
	if err != nil || len(friends) != 2 || friends[0] != "9007199254740993" || friends[1] != "20001" {
		t.Fatalf("verified friend IDs: %v, %v", friends, err)
	}
	results := make(chan Response, 2)
	for _, echo := range []string{"one", "two"} {
		go func() {
			r, attempted, err := c.Send(ctx, "send_group_msg", map[string]any{}, echo)
			if err != nil || !attempted {
				t.Error("send failed", err)
			}
			results <- r
		}()
	}
	for range 2 {
		r := <-results
		if r.Echo != "one" && r.Echo != "two" {
			t.Fatal("wrong receipt")
		}
		if state, _, _ := r.Outcome(); state != "confirmed" {
			t.Fatal("unconfirmed receipt")
		}
	}
	_, attempted, err := c.Send(ctx, "send_group_msg", map[string]any{}, "never-reply")
	if err == nil || !attempted {
		t.Fatal("timeout did not preserve uncertainty")
	}
	if sends.Load() != 3 || links.Load() != 1 {
		t.Fatal("transport retried or reconnected", sends.Load(), links.Load())
	}
	cancel()
	<-done
	if _, attempted, err := c.Send(context.Background(), "send_msg", nil, "offline"); err == nil || attempted {
		t.Fatal("offline request marked submitted")
	}
}
func TestResponseRequiresARealReceipt(t *testing.T) {
	for _, tt := range []struct{ raw, state string }{
		{`{"status":"ok","retcode":0,"data":{"message_id":-1}}`, "confirmed"},
		{`{"status":"ok","data":{"message_id":1}}`, "unknown"},
		{`{"status":"ok","retcode":0,"data":{}}`, "unknown"},
		{`{"status":"async","retcode":1}`, "unknown"},
		{`{"status":"failed","retcode":100}`, "not_sent"},
		{`{"status":"failed","retcode":0}`, "unknown"},
	} {
		var r Response
		if err := json.Unmarshal([]byte(tt.raw), &r); err != nil {
			t.Fatal(err)
		}
		if state, _, _ := r.Outcome(); state != tt.state {
			t.Fatal(tt.raw, state)
		}
	}
}

func TestAccountMismatchDoesNotReleaseQueuedMessages(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		_ = wsjson.Write(r.Context(), c, map[string]any{"post_type": "message", "message": "must not pass"})
		var req struct{ Echo string }
		if wsjson.Read(r.Context(), c, &req) != nil {
			return
		}
		_ = wsjson.Write(r.Context(), c, map[string]any{"echo": req.Echo, "status": "ok", "retcode": 0, "data": map[string]any{"user_id": 99999}})
		_, _, _ = c.Read(r.Context())
	}))
	defer server.Close()
	httpClient := diagnostics.NewClient()
	defer httpClient.CloseIdleConnections()
	c := New("ws"+strings.TrimPrefix(server.URL, "http"), "test-token", "10001", time.Second, httpClient)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	var calls atomic.Int32
	go func() {
		defer close(done)
		c.Run(ctx, func(context.Context, json.RawMessage) error { calls.Add(1); return nil }, func(context.Context, bool) error { return nil })
	}()
	end := time.Now().Add(2 * time.Second)
	for c.Probe(ctx).Code != "account_mismatch_or_login_failed" && time.Now().Before(end) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if c.Ready() || calls.Load() != 0 {
		t.Fatal("mismatched account admitted messages")
	}
}
