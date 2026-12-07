package napcat

import (
	"encoding/json"
	"testing"
	"time"
)

func TestQzoneMsglistToleratesBadRowsAndRelativeDates(t *testing.T) {
	for _, wrapper := range []string{"feeds", "items", "list", "msglist"} {
		raw := `{"data":{"` + wrapper + `":[{"opuin":"60","cellid":"real","create_time":"今天 18:45","pics":[{"url1":"https://e/1"},{"url2":"https://e/2"},{"smallurl":"https://e/3"},{"pic_url":"https://e/4"}]},false,{"uin":{}},null]}}`
		var out QzoneFeeds
		if e := json.Unmarshal([]byte(raw), &out); e != nil || len(out.Feeds) != 1 || out.Skipped != 3 {
			t.Fatal(wrapper, out, e)
		}
		f := out.Feeds[0]
		if f.Uin != "60" || f.TID != "real" || f.Abstime != 0 || len(f.Images) != 4 {
			t.Fatal(f)
		}
	}
	for _, owner := range []string{`"hostuin":"60"`, `"user":{"uin":60}`, `"user":{"user_id":"60"}`} {
		var f QzoneFeed
		if e := json.Unmarshal([]byte(`{`+owner+`,"feed_id":"post","create_time":"今天 18:45","createtime":"2026/12/07 18:45","pic":{}}`), &f); e != nil || f.Uin != "60" || f.TID != "post" || f.Abstime != time.Date(2026, 12, 7, 18, 45, 0, 0, time.FixedZone("Beijing", 8*3600)).Unix() {
			t.Fatal(f, e)
		}
	}
	// Real Qzone msglist returns null when a friend has no visible posts, and
	// combines human-readable create_time with numeric created_time.
	var empty QzoneFeeds
	if e := json.Unmarshal([]byte(`{"data":{"msglist":null,"total":0}}`), &empty); e != nil || len(empty.Feeds) != 0 || empty.Skipped != 0 {
		t.Fatal(empty, e)
	}
	var numericTime QzoneFeed
	if e := json.Unmarshal([]byte(`{"user":{"uin":""},"tid":"t1","create_time":"今天 18:45","created_time":1800000000}`), &numericTime); e != nil || numericTime.Uin != "" || numericTime.TID != "t1" || numericTime.Abstime != 1800000000 {
		t.Fatal(numericTime, e)
	}
}
