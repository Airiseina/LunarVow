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
	for i, call := range []func() error{
		func() error { return c.SetQQAvatar(ctx, AvatarParams{File: "https://example.org/a.gif"}, "avatar") },
		func() error { return c.SetSelfLongNick(ctx, LongNickParams{LongNick: "签名"}, "longnick") },
		func() error {
			return c.SetQQProfile(ctx, QQProfileParams{Nickname: "星奈", Sex: &sex}, "profile")
		},
		func() error {
			return c.SetDIYOnlineStatus(ctx, OnlineStatusParams{FaceID: "123", FaceType: "1", Wording: "听歌"}, "online")
		},
		func() error { return c.SetQzoneProfile(ctx, QzoneProfileParams{Name: &name}, "qzone") },
		func() error {
			return c.SendQzoneMsg(ctx, QzonePostParams{Content: "音乐", UGCRight: 4, TargetUins: []string{}}, "post")
		},
		func() error {
			v, e := c.GetQzoneFeeds(ctx, QzoneFeedsParams{PageNum: 2, Count: 10, Cursor: "cursor"}, "feeds")
			if e == nil && (len(v.Feeds) != 1 || v.Feeds[0].Uin != "20001" || v.NextCursor != "next") {
				t.Fatal(v)
			}
			return e
		},
		func() error {
			return c.LikeQzone(ctx, QzoneLikeParams{TID: "post", TargetUin: "20001", Abstime: 12}, "like")
		},
		func() error {
			return c.CommentQzone(ctx, QzoneCommentParams{TID: "post", TargetUin: "20001", Content: "好听", Images: []string{"https://example.org/img.gif"}, CommentID: "c", CommentUin: "20002"}, "comment")
		},
	} {
		if e := call(); e != nil {
			t.Fatal(i, e)
		}
		params := <-captured
		if _, exists := params["feed_ref"]; exists {
			t.Fatal(params)
		}
		for _, key := range [][]string{{"file"}, {"longNick"}, {"nickname", "sex"}, {"face_id", "face_type", "wording"}, {"name"}, {"content", "ugc_right", "target_uins"}, {"page_num", "count", "cursor"}, {"tid", "target_uin", "abstime"}, {"tid", "target_uin", "content", "images", "comment_id", "comment_uin"}}[i] {
			if _, ok := params[key]; !ok {
				t.Fatal(i, key, params)
			}
		}
		if i == 2 {
			if _, exists := params["personal_note"]; exists {
				t.Fatal("set_qq_profile must not send personal_note", params)
			}
		}
		if i == 8 {
			if _, exists := params["abstime"]; exists {
				t.Fatal("comment_qzone must not send abstime", params)
			}
		}
		if i == 4 {
			if _, exists := params["description"]; exists {
				t.Fatal("omitted field changed", params)
			}
		}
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
