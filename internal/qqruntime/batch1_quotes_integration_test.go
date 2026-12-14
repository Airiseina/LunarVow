//go:build integration

package qqruntime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
	"lunarvow/internal/router"
	"lunarvow/internal/store"
)

func TestVerifiedBotQuoteDirectAndOrdinaryForwardQueued(t *testing.T) {
	f := phaseOneDB(t, "38101")
	const actor, group = "38102", "38103"
	f.set("group", group, 85)
	accept := func(id int, segments []qq.Segment) (qq.Message, bool) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"post_type": "message", "self_id": f.p.Account, "user_id": actor, "message_id": id, "message_type": "group", "group_id": group, "time": time.Now().Unix(), "message": segments})
		m, reason := f.p.Normalize(raw)
		if reason != "" {
			t.Fatal(reason)
		}
		// Only trusted ingress may attach the verified fallback snapshot.
		if id == 2 {
			for i := range m.Segments {
				if m.Segments[i].Type == "reply" {
					m.Segments[i].Data["quoted_bot"] = "1"
					m.Segments[i].Data["quoted_text"] = "bot snapshot"
				}
			}
		}
		ok, err := f.s.AcceptChat(f.ctx, m, f.p, store.ChatIngress{})
		if err != nil {
			t.Fatal(err)
		}
		return m, ok
	}
	_, ok := accept(1, []qq.Segment{{Type: "forward", Data: map[string]string{"id": "opaque"}}})
	if !ok {
		t.Fatal("forward rejected")
	}
	if f.n(`SELECT count(*) FROM qq_group_queue q JOIN events e ON e.id=q.event_id WHERE e.source_id=$1`, f.s.SourceID) != 1 {
		t.Fatal("forward was not queued")
	}
	f.turn(false, false)
	m, ok := accept(2, []qq.Segment{{Type: "reply", Data: map[string]string{"id": "99"}}, {Type: "text", Data: map[string]string{"text": "嗯"}}})
	if !m.Observed || !ok {
		t.Fatal(m, ok)
	}
	turn := f.turn(false, true)
	if turn.Proactive {
		t.Fatal("bot quote entered proactive evaluation")
	}
	if f.n(`SELECT count(*) FROM qq_group_queue WHERE event_id=$1`, turn.Event) != 0 {
		t.Fatal("direct quote was also queued")
	}
	if f.n(`SELECT count(*) FROM events WHERE id=$1 AND NOT qq_observed`, turn.Event) != 1 {
		t.Fatal("quote stayed observed")
	}
	refs, err := f.s.ChatForwards(f.ctx, &store.Turn{Thread: turn.Thread, Event: turn.Event, Watermark: turn.Watermark, Message: turn.Message})
	if err != nil || len(refs) != 0 {
		t.Fatal(refs, err)
	}
	f.finish(turn, "短话")
	f.confirm()
	f.receive(3, actor, group, "继续接你", false, qq.GroupRoster{}, true, fmt.Sprint(700000+f.receipt))
	quoted := f.turn(false, true)
	if quoted.Proactive {
		t.Fatal("known delivered quote not direct")
	}
	f.finish(quoted, "接住")
}

func TestIngressGetMsgFallbackSnapshotAndVerifiedPromotion(t *testing.T) {
	f := phaseOneDB(t, "38111")
	const actor, group = "38112", "38113"
	f.set("group", group, 85)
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
				data = map[string]any{"user_id": f.p.Account}
			case "get_status":
				data = map[string]any{"online": true}
			case "get_friend_list", "get_group_member_list":
				data = []any{}
			case "get_msg":
				sender := "39999"
				if string(req.Params["message_id"]) == "99" {
					sender = f.p.Account
				}
				data = map[string]any{"sender": map[string]string{"user_id": sender, "nickname": "原昵称"}, "message": []qq.Segment{{Type: "text", Data: map[string]string{"text": "远端引用原话"}}}}
			default:
				t.Error(req.Action)
			}
			if wsjson.Write(r.Context(), conn, map[string]any{"status": "ok", "retcode": 0, "echo": req.Echo, "data": data}) != nil {
				return
			}
		}
	}))
	defer server.Close()
	client := napcat.New("ws"+strings.TrimPrefix(server.URL, "http"), "token", f.p.Account, time.Second, server.Client())
	ctx, cancel := context.WithCancel(f.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		client.Run(ctx, func(context.Context, json.RawMessage) error { return nil }, func(context.Context, bool) error { return nil })
	}()
	defer func() { cancel(); <-done }()
	for deadline := time.Now().Add(3 * time.Second); !client.Ready() && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	ingress, err := router.NewIngress(f.ctx, f.s, client, f.p, true, false)
	if err != nil {
		t.Fatal(err)
	}
	for i, reply := range []string{"99", "100"} {
		raw, _ := json.Marshal(map[string]any{"post_type": "message", "message_type": "group", "self_id": f.p.Account, "user_id": actor, "group_id": group, "message_id": i + 1, "time": time.Now().Unix(), "message": []qq.Segment{{Type: "reply", Data: map[string]string{"id": reply}}, {Type: "text", Data: map[string]string{"text": "嗯"}}}})
		ok, err := ingress.Invoke(f.ctx, raw)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		var observed bool
		var segments []qq.Segment
		if err = f.pool.QueryRow(f.ctx, `SELECT e.qq_observed,q.segments FROM events e JOIN qq_messages q ON q.event_id=e.id WHERE e.source_id=$1 AND q.platform_message_id=$2`, f.s.SourceID, fmt.Sprint(i+1)).Scan(&observed, &segments); err != nil {
			t.Fatal(err)
		}
		if observed != (i == 1) || segments[0].Data["quoted_text"] != "远端引用原话" || segments[0].Data["quoted_sender_name"] != "原昵称" {
			t.Fatal(observed, segments)
		}
		if (segments[0].Data["quoted_bot"] == "1") != (i == 0) {
			t.Fatal(segments)
		}
	}
	turn := f.turn(false, true)
	if turn.Proactive {
		t.Fatal("verified quote entered patrol")
	}
	if f.n(`SELECT count(*) FROM qq_group_queue WHERE event_id=$1`, turn.Event) != 0 {
		t.Fatal("direct quote also queued")
	}
}
