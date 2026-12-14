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

func TestPokeActionsAndNoticeFiltering(t *testing.T) {
	for _, kind := range []string{"dm", "group"} {
		for _, fallback := range []bool{false, true} {
			t.Run(kind+map[bool]string{false: " native", true: " fallback"}[fallback], func(t *testing.T) {
				actions := make(chan string, 8)
				inbound := make(chan string, 8)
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
						data := any(map[string]any{})
						status, code := "ok", 0
						switch req.Action {
						case "get_login_info":
							data = map[string]any{"user_id": 10001}
						case "get_status":
							data = map[string]any{"online": true}
						default:
							actions <- req.Action
							if string(req.Params["user_id"]) != "9007199254740993" {
								t.Error("lost numeric precision", req.Params)
							}
							if kind == "group" && string(req.Params["group_id"]) != "30001" {
								t.Error(req.Params)
							}
							if kind == "dm" && req.Params["group_id"] != nil {
								t.Error(req.Params)
							}
							if fallback && req.Action != "send_poke" {
								status, code = "failed", 1404
							}
						}
						if wsjson.Write(r.Context(), conn, map[string]any{"echo": req.Echo, "status": status, "retcode": code, "data": data}) != nil {
							return
						}
						if req.Action == "get_status" {
							for range 160 {
								if wsjson.Write(r.Context(), conn, map[string]any{"post_type": "notice", "notice_type": "notify", "sub_type": "honor"}) != nil {
									return
								}
							}
							for _, post := range []string{"notice", "message"} {
								if wsjson.Write(r.Context(), conn, map[string]any{"post_type": post, "notice_type": "notify", "sub_type": "poke"}) != nil {
									return
								}
							}
						}
					}
				}))
				defer server.Close()
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				c := New("ws"+strings.TrimPrefix(server.URL, "http"), "", "10001", time.Second, nil)
				done := make(chan struct{})
				go func() {
					defer close(done)
					c.Run(ctx, func(_ context.Context, raw json.RawMessage) error {
						var h struct {
							PostType string `json:"post_type"`
						}
						_ = json.Unmarshal(raw, &h)
						inbound <- h.PostType
						return nil
					}, func(context.Context, bool) error { return nil })
				}()
				defer func() { cancel(); <-done }()
				for _, want := range []string{"notice", "message"} {
					select {
					case got := <-inbound:
						if got != want {
							t.Fatal(got)
						}
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
				}
				if err := c.Poke(ctx, kind, "30001", "9007199254740993"); err != nil {
					t.Fatal(err)
				}
				want := "friend_poke"
				if kind == "group" {
					want = "group_poke"
				}
				if got := <-actions; got != want {
					t.Fatal(got)
				}
				if fallback {
					if got := <-actions; got != "send_poke" {
						t.Fatal(got)
					}
				}
				if err := c.Poke(ctx, kind, "30001", "bad"); err == nil {
					t.Fatal("accepted invalid target")
				}
				if err := c.Poke(ctx, "group", "0", "20001"); err == nil {
					t.Fatal("accepted invalid group")
				}
				canceled, stop := context.WithCancel(ctx)
				stop()
				if err := c.Poke(canceled, kind, "30001", "9007199254740993"); err != context.Canceled {
					t.Fatal("canceled poke", err)
				}
				select {
				case got := <-actions:
					t.Fatal("extra action", got)
				default:
				}
			})
		}
	}
}
