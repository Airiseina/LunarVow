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

func TestReverseAuthenticatesReconnectsAndRefreshesRoster(t *testing.T) {
	client := NewReverse("test-token", "10001", time.Second)
	server := httptest.NewServer(client)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	events := make(chan string, 2)
	links := make(chan bool, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		client.Run(ctx, func(_ context.Context, raw json.RawMessage) error {
			var event struct {
				ID string `json:"message_id"`
			}
			if err := json.Unmarshal(raw, &event); err != nil {
				return err
			}
			events <- event.ID
			return nil
		}, func(_ context.Context, up bool) error { links <- up; return nil })
	}()
	defer func() { cancel(); <-done }()
	endpoint := "ws" + strings.TrimPrefix(server.URL, "http")
	opts := func(token, account, role string) *websocket.DialOptions {
		return &websocket.DialOptions{HTTPHeader: http.Header{
			"Authorization": {"Bearer " + token}, "X-Self-Id": {account}, "X-Client-Role": {role},
		}}
	}
	for _, invalid := range []struct {
		token, account, role string
		status               int
	}{
		{"wrong", "10001", "Universal", 401}, {"test-token", "10002", "Universal", 403}, {"test-token", "10001", "Event", 403},
	} {
		conn, resp, err := websocket.Dial(ctx, endpoint, opts(invalid.token, invalid.account, invalid.role))
		if err == nil {
			conn.CloseNow()
			t.Fatal("invalid handshake accepted")
		}
		if resp == nil || resp.StatusCode != invalid.status {
			t.Fatalf("unexpected handshake status: %v", resp)
		}
	}
	link := func(want bool) {
		t.Helper()
		select {
		case got := <-links:
			if got != want {
				t.Fatalf("link %v, want %v", got, want)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	for _, member := range []string{"20001", "20002"} {
		conn, _, err := websocket.Dial(ctx, endpoint, opts("test-token", "10001", "Universal"))
		if err != nil {
			t.Fatal(err)
		}
		reply := func(action string, data any) {
			t.Helper()
			var req struct{ Action, Echo string }
			if err := wsjson.Read(ctx, conn, &req); err != nil || req.Action != action {
				t.Fatalf("want %s, got %s: %v", action, req.Action, err)
			}
			if err := wsjson.Write(ctx, conn, map[string]any{"echo": req.Echo, "status": "ok", "retcode": 0, "data": data}); err != nil {
				t.Fatal(err)
			}
		}
		reply("get_login_info", map[string]string{"user_id": "10001"})
		reply("get_status", map[string]bool{"online": true})
		link(true)
		if err := wsjson.Write(ctx, conn, map[string]string{"post_type": "message", "message_id": "42"}); err != nil {
			t.Fatal(err)
		}
		select {
		case id := <-events:
			if id != "42" {
				t.Fatal(id)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		rosterDone := make(chan bool, 1)
		go func() {
			got := client.GroupRoster(ctx, "30001", member, true)
			cached := client.GroupRoster(ctx, "30001", "99999", false)
			names := client.GroupNames(ctx, "30001")
			rosterDone <- got.SenderIsFriend && got.MemberCount == 2 && len(got.FriendMembers) == 1 && got.FriendMembers[0] == member && !cached.SenderIsFriend && names["10001"] == "群星奈" && names[member] == "青禾" && names["99999"] == "阿川"
		}()
		reply("get_friend_list", []map[string]string{{"user_id": member}})
		reply("get_group_member_list", []map[string]string{{"user_id": "10001", "card": "群星奈"}, {"user_id": member, "card": "青禾\n"}, {"user_id": member}, {"user_id": "99999", "nickname": "阿川"}})
		select {
		case ok := <-rosterDone:
			if !ok {
				t.Fatal("incorrect friendship or group population")
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		conn.CloseNow()
		link(false)
	}
}
