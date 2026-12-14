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

func TestForwardNodeShapesAndSafeSegments(t *testing.T) {
	nodes, err := parseForwardMessages([]byte(`{"messages":[{"type":"node","data":{"name":" 小白\n","uin":9007199254740993,"content":[{"type":"text","data":{"text":"看看"}},{"type":"image","data":{"file":"C:/secret.jpg","url":"https://gchat.qpic.cn/a","unknown":"secret"}},{"type":"record","data":{"file":"/etc/passwd"}},{"type":"forward","data":{"id":" nested "}}]}},{"sender":{"card":"小黑","user_id":"20002"},"message":[],"raw_message":"消息回退"}]}`))
	if err != nil || len(nodes) != 2 {
		t.Fatal(nodes, err)
	}
	if nodes[0].SenderName != "小白" || nodes[0].SenderID != "9007199254740993" || nodes[1].SenderName != "小黑" || SegmentSummary(nodes[1].Segments) != "消息回退" {
		t.Fatal(nodes)
	}
	if got := SegmentSummary(nodes[0].Segments); got != "看看[图片][语音][合并转发消息]" {
		t.Fatal(got)
	}
	if nodes[0].Segments[1].Data["file"] != "" || nodes[0].Segments[1].Data["unknown"] != "" || len(nodes[0].Segments[2].Data) != 0 || nodes[0].Segments[3].Data["id"] != "nested" {
		t.Fatal(nodes[0].Segments)
	}
}

func TestReadStringMessageExpandsCQWithoutRetainingLocalPaths(t *testing.T) {
	raw, _ := json.Marshal(`看看[CQ:image,file=C:/local.jpg,url=https://gchat.qpic.cn/a?x=1&#44;2][CQ:forward,id=nested]&amp;好`)
	segments := readSegments(raw, "")
	if len(segments) != 4 || SegmentSummary(segments) != "看看[图片][合并转发消息]&好" || segments[1].Data["file"] != "" || segments[1].Data["url"] != "https://gchat.qpic.cn/a?x=1,2" || segments[2].Data["id"] != "nested" {
		t.Fatal(segments)
	}
}

func TestGetMsgAndForwardProtocol(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			var req struct {
				Action, Echo string
				Params       map[string]json.RawMessage
			}
			if wsjson.Read(r.Context(), conn, &req) != nil {
				return
			}
			var data any
			switch req.Action {
			case "get_login_info":
				data = map[string]any{"user_id": 10001}
			case "get_status":
				data = map[string]any{"online": true}
			case "get_msg":
				id := string(req.Params["message_id"])
				if id != "-123" && id != `"opaque"` {
					t.Error("wrong ID encoding", id)
				}
				data = map[string]any{"sender": map[string]any{"user_id": 10001, "card": " 星奈\n"}, "message": []any{}, "raw_message": strings.Repeat("好", 260)}
			case "get_forward_msg":
				if string(req.Params["id"]) != `"forward"` || string(req.Params["message_id"]) != `"forward"` {
					t.Error(req.Params)
				}
				data = map[string]any{"messages": []any{map[string]any{"sender": map[string]any{"nickname": "友人", "user_id": 20001}, "message": "一条消息"}}}
			default:
				t.Error(req.Action)
			}
			if wsjson.Write(r.Context(), conn, map[string]any{"status": "ok", "retcode": 0, "echo": req.Echo, "data": data}) != nil {
				return
			}
		}
	}))
	defer server.Close()
	c := New("ws"+strings.TrimPrefix(server.URL, "http"), "token", "10001", time.Second, server.Client())
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx, func(context.Context, json.RawMessage) error { return nil }, func(context.Context, bool) error { return nil })
	}()
	defer func() { cancel(); <-done }()
	for deadline := time.Now().Add(3 * time.Second); !c.Ready() && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	for _, id := range []string{"-123", "opaque"} {
		msg, err := c.GetMsg(ctx, id)
		if err != nil || !msg.IsBot || msg.SenderName != "星奈" || len([]rune(msg.Text)) != 240 {
			t.Fatal(msg, err)
		}
	}
	nodes, err := c.ForwardMessages(ctx, "forward")
	if err != nil || len(nodes) != 1 || SegmentSummary(nodes[0].Segments) != "一条消息" {
		t.Fatal(nodes, err)
	}
}
