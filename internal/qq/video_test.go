package qq

import (
	"strings"
	"testing"
)

func TestVideoCardFieldsAndRoutes(t *testing.T) {
	for _, tc := range []struct{ card, wantURL, title, pic string }{
		{`{"meta":{"detail_1":{"title":"真实标题","desc":"简介","qqdocurl":"https://b23.tv/abc","jumpUrl":"pages/video/video.html?bvid=BV1xx411c7mD&p=3","preview":"//i0.hdslb.com/img"}}}`, "https://www.bilibili.com/video/BV1xx411c7mD?p=3", "真实标题", "https://i0.hdslb.com/img"},
		{`{"meta":{"detail_1":{"title":"哔哩哔哩","desc":"视频标题","url":"https://www.bilibili.com/video/av42","webUrl":"https://m.bilibili.com/video/av42?p=2","pic":"http://img.example/x"}}}`, "https://www.bilibili.com/video/av42?p=2", "视频标题", "https://img.example/x"},
		{`{"meta":{"news":{"path":"pages/video/video?aid=26","pic":"https://a:b@example.org/img"}}}`, "https://www.bilibili.com/video/av26", "", ""},
	} {
		seg := Segment{Type: "json", Data: map[string]string{"data": tc.card}}
		m, reason := NewPolicy("10001", nil).Normalize(fixture(t, map[string]any{"message": []Segment{seg, seg}}))
		if reason != "" || len(m.VideoCards) != 1 {
			t.Fatal(reason, m)
		}
		m.VideoCards = nil
		refs := ExtractBilibiliVideoRefs(m)
		if len(refs) != 1 || refs[0].URL != tc.wantURL || refs[0].Title != tc.title || refs[0].PicURL != tc.pic {
			t.Fatal(refs)
		}
	}
}

func TestArkParamsSingleLineAndCover(t *testing.T) {
	v := VideoShare{URL: "https://www.bilibili.com/video/av42?p=3", Title: "\n \t", Note: "\x00", PicURL: "https://user@cdn.example/1"}
	p := v.ArkParams()
	if p["title"] != "哔哩哔哩视频" || p["desc"] != "点击观看视频" || p["picUrl"] != DefaultBilibiliIcon || p["jumpUrl"] != "pages/video/video?aid=42&p=3" {
		t.Fatal(p)
	}
	v.Title = " 甲\x00 \t乙\r\n丙" + strings.Repeat("文", 100)
	v.Note = strings.Repeat("猫", 160)
	v.PicURL = "//cdn.example/1"
	p = v.ArkParams()
	if p["title"] != "甲 乙 丙"+strings.Repeat("文", 75) || p["desc"] != strings.Repeat("猫", 120) || p["picUrl"] != "https://cdn.example/1" {
		t.Fatal(p)
	}
	for _, raw := range []string{"", "ftp://example/x", "https://", "http://:8080/image", "http://a:b@x/image"} {
		if NormalizeVideoPic(raw) != "" {
			t.Fatal(raw)
		}
	}
}
func TestVideoRefsCanonicalPageDedup(t *testing.T) {
	m := Message{VideoCards: []VideoCard{{AID: "42"}}, Text: "bilibili.com/video/av42?p=1 bilibili.com/video/av42?p=2 b23.tv/xyz b23.tv/x"}
	refs := ExtractBilibiliVideoRefs(m)
	if len(refs) != 3 || refs[1].Page != 2 || refs[2].URL != "https://b23.tv/xyz" {
		t.Fatal(refs)
	}
}
