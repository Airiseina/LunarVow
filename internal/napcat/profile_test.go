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
	"lunarvow/internal/diagnostics"
)

func TestNineNativeProfileActions(t *testing.T) {
	captured := make(chan map[string]json.RawMessage, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, e := websocket.Accept(w, r, nil)
		if e != nil {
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
			var data any = map[string]any{}
			switch req.Action {
			case "get_login_info":
				data = map[string]any{"user_id": 10001}
			case "get_status":
				data = map[string]any{"online": true}
			default:
				captured <- req.Params
				if req.Action == "get_qzone_feeds" {
					data = map[string]any{"feeds": []any{map[string]any{"uin": 20001, "tid": "post"}}, "has_more": true, "next_cursor": "next"}
				}
			}
			if wsjson.Write(r.Context(), conn, map[string]any{"echo": req.Echo, "status": "ok", "retcode": 0, "data": data}) != nil {
				return
			}
		}
	}))
	defer srv.Close()
	h := diagnostics.NewClient()
	defer h.CloseIdleConnections()
	c := New("ws"+strings.TrimPrefix(srv.URL, "http"), "token", "10001", time.Second, h)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx, func(context.Context, json.RawMessage) error { return nil }, func(context.Context, bool) error { return nil })
	}()
	defer func() { stop(); <-done }()
	until := time.Now().Add(3 * time.Second)
	for !c.Ready() && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if !c.Ready() {
		t.Fatal("not ready")
	}
	name := "空间名"
	sex := 2
	for _, tc := range []struct {
		action string
		params any
		keys   []string
	}{
		{"set_qq_avatar", AvatarParams{File: "https://example.org/a.gif"}, []string{"file"}},
		{"set_self_longnick", LongNickParams{LongNick: "签名"}, []string{"longNick"}},
		{"set_qq_profile", QQProfileParams{Nickname: "星奈", Sex: &sex}, []string{"nickname", "sex"}},
		{"set_diy_online_status", OnlineStatusParams{FaceID: "123", FaceType: "1", Wording: "听歌"}, []string{"face_id", "face_type", "wording"}},
		{"set_qzone_profile", QzoneProfileParams{Name: &name}, []string{"name"}},
		{"send_qzone_msg", QzonePostParams{Content: "音乐", UGCRight: 4, TargetUins: []string{}}, []string{"content", "ugc_right", "target_uins"}},
		{"get_qzone_feeds", QzoneFeedsParams{PageNum: 2, Count: 10, Cursor: "cursor"}, []string{"page_num", "count", "cursor"}},
		{"like_qzone", QzoneLikeParams{TID: "post", TargetUin: "20001", Abstime: 12}, []string{"tid", "target_uin", "abstime"}},
		{"comment_qzone", QzoneCommentParams{TID: "post", TargetUin: "20001", Content: "好听", Images: []string{"https://example.org/img.gif"}, CommentID: "c", CommentUin: "20002"}, []string{"tid", "target_uin", "content", "images", "comment_id", "comment_uin"}},
	} {
		t.Run(tc.action, func(t *testing.T) {
			raw, err := CallAction(ctx, c, tc.action, tc.params, tc.action)
			if err != nil {
				t.Fatal(err)
			}
			params := <-captured
			if len(params) != len(tc.keys) {
				t.Fatalf("unexpected wire fields: %v", params)
			}
			for _, key := range tc.keys {
				if _, ok := params[key]; !ok {
					t.Fatal(key, params)
				}
			}
			if tc.action == "get_qzone_feeds" {
				var v QzoneFeeds
				if err := json.Unmarshal(raw, &v); err != nil || len(v.Feeds) != 1 || v.Feeds[0].Uin != "20001" || v.NextCursor != "next" {
					t.Fatal(v, err)
				}
			}
		})
	}
}
func TestActionErrorsClassifyWithoutLeakingResponse(t *testing.T) {
	for _, r := range []Response{{Status: "failed", Retcode: intRef(1200), Wording: "操作频繁 cookie=secret"}, {Status: "failed", Retcode: intRef(403), Message: "forbidden"}} {
		e := &ActionError{Action: "send_qzone_msg", Retcode: *r.Retcode, Wording: r.Wording, Message: r.Message}
		if !IsRiskControlError(e) || strings.Contains(e.Error(), "secret") {
			t.Fatal(e)
		}
		if _, code, _ := r.Outcome(); code != "platform_rejected" {
			t.Fatal(code)
		}
	}
	if IsRiskControlError(&ActionError{Retcode: 1200, Message: "invalid argument"}) {
		t.Fatal("generic code classified as risk")
	}
}
func intRef(v int) *int { return &v }

func TestFeedOwnerAndTimestampCompatibility(t *testing.T) {
	for _, raw := range []string{`{"uin":20001,"tid":"a","time":123}`, `{"target_uin":"20001","tid":"a","abstime":123}`} {
		var f QzoneFeed
		if e := json.Unmarshal([]byte(raw), &f); e != nil || f.Uin != "20001" || f.Abstime != 123 {
			t.Fatal(f, e)
		}
	}
}

func TestSlowProfileActionsHaveAtLeastThirtySecondTimeout(t *testing.T) {
	for _, timeout := range []time.Duration{5 * time.Second, 30 * time.Second, 45 * time.Second} {
		c := &Client{Timeout: timeout}
		for _, action := range []string{"set_qq_avatar", "send_qzone_msg", "comment_qzone", "get_qzone_feeds"} {
			if got, want := c.requestTimeout(action), max(timeout, 30*time.Second); got != want {
				t.Fatal(action, got, want)
			}
		}
		if got := c.requestTimeout("send_private_msg"); got != timeout {
			t.Fatal(got, timeout)
		}
	}
}
