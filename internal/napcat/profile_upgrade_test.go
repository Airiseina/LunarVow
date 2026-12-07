package napcat

import (
	"encoding/json"
	"testing"
	"time"
)

func TestQzoneFeedWireVariants(t *testing.T) {
	for _, tc := range []struct{ list, feed string }{
		{"feeds", `{"uin":123,"tid":"x","content":"晴天","abstime":1800000000,"images":["https://e/a.jpg"]}`},
		{"items", `{"target_uin":"123","cell_id":"x","text":"晴天","time":"1800000000","pics":[{"url":"https://e/a.jpg"}]}`},
		{"list", `{"user_id":123,"key":"x","summary":"晴天","created_time":"1800000000000","pic":[{"url":"https://e/a.jpg"}]}`},
		{"", `{"uin":"123","tid":"x","content":"晴天","abstime":"1800000000","images":["https://e/a.jpg"]}`},
	} {
		raw := "[" + tc.feed + "]"
		if tc.list != "" {
			raw = `{"` + tc.list + `":` + raw + `}`
		}
		var f QzoneFeeds
		if e := json.Unmarshal([]byte(raw), &f); e != nil {
			t.Fatal(e)
		}
		if len(f.Feeds) != 1 {
			t.Fatal(f)
		}
		v := f.Feeds[0]
		if v.Uin != "123" || v.TID != "x" || v.Content != "晴天" || v.Abstime != 1800000000 || len(v.Images) != 1 {
			t.Fatal(v)
		}
	}
	for _, raw := range []string{`{}`, `null`, `{"feeds":{}}`} {
		var f QzoneFeeds
		if json.Unmarshal([]byte(raw), &f) == nil {
			t.Fatal("unrecognized list succeeded", raw)
		}
	}
	for _, raw := range []string{`{"feeds":[]}`, `[]`, `{"feeds":null,"items":[]}`} {
		var f QzoneFeeds
		if e := json.Unmarshal([]byte(raw), &f); e != nil {
			t.Fatal(raw, e)
		}
	}
}
func TestEveryProfileActionReceivesLongTimeout(t *testing.T) {
	c := &Client{Timeout: time.Second}
	for _, a := range []string{"set_qq_avatar", "set_self_longnick", "set_qq_profile", "set_qzone_profile", "set_diy_online_status", "send_qzone_msg", "get_qzone_feeds", "get_qzone_msg_list", "like_qzone", "comment_qzone"} {
		if c.requestTimeout(a) < 30*time.Second {
			t.Fatal(a)
		}
	}
}
