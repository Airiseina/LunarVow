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
)

func TestGetMessageSegments(t *testing.T) {
	var gets atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			var q struct {
				Action, Echo string
				Params       map[string]json.RawMessage
			}
			if wsjson.Read(r.Context(), c, &q) != nil {
				return
			}
			var data any
			switch q.Action {
			case "get_login_info":
				data = map[string]any{"user_id": 10001}
			case "get_status":
				data = map[string]any{"online": true}
			case "get_msg":
				gets.Add(1)
				switch string(q.Params["message_id"]) {
				case "-123":
					data = json.RawMessage(`{"message":[{"type":"image","data":{"url":"https://gchat.qpic.cn/image","file_id":123,"secret":"discard"}},{"type":"forward","data":{"id":"fwd-1","secret":"discard"}},{"type":"json","data":{"data":"discard"}}]}`)
				case "124":
					data = map[string]any{"message": "literal [CQ:image,url=bad]"}
				default:
					data = map[string]any{"message": 42}
				}
			}
			if wsjson.Write(r.Context(), c, map[string]any{"status": "ok", "retcode": 0, "echo": q.Echo, "data": data}) != nil {
				return
			}
		}
	}))
	defer server.Close()
	c := New("ws"+strings.TrimPrefix(server.URL, "http"), "", "10001", time.Second, nil)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx, func(context.Context, json.RawMessage) error { return nil }, func(context.Context, bool) error { return nil })
	}()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(3 * time.Second)
	for !c.Ready() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !c.Ready() {
		t.Fatal("not ready")
	}
	segments, err := c.GetMessageSegments(ctx, "-123")
	if err != nil || len(segments) != 3 || segments[0].Data["file_id"] != "123" || segments[0].Data["secret"] != "" || segments[1].Data["id"] != "fwd-1" || segments[1].Data["secret"] != "" || len(segments[2].Data) != 0 {
		t.Fatal(segments, err)
	}
	segments, err = c.GetMessageSegments(ctx, "124")
	if err != nil || len(segments) != 1 || segments[0].Type != "text" || segments[0].Data["text"] != "literal [CQ:image,url=bad]" {
		t.Fatal(segments, err)
	}
	if _, err = c.GetMessageSegments(ctx, "125"); err == nil {
		t.Fatal("invalid data accepted")
	}
	for _, id := range []string{"0", "abc", "1;DROP", "9223372036854775808"} {
		if _, err = c.GetMessageSegments(ctx, id); err == nil {
			t.Fatal("invalid ID", id)
		}
	}
	if gets.Load() != 3 {
		t.Fatal("invalid ID called OneBot")
	}
}
