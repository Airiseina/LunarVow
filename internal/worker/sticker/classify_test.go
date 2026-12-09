package sticker

import (
	"lunarvow/internal/qq"
	"testing"
)

func TestClassifyMedia(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		seg        qq.Segment
		raw        []byte
		known      bool
	}{
		{"ordinary photo", "photo", qq.Segment{Type: "image", Data: map[string]string{"sub_type": "0"}}, nil, false},
		{"subtype", "sticker", qq.Segment{Type: "image", Data: map[string]string{"sub_type": "1"}}, nil, false},
		{"summary", "sticker", qq.Segment{Type: "image", Data: map[string]string{"summary": "[动画表情]"}}, nil, false},
		{"emoji id", "sticker", qq.Segment{Type: "image", Data: map[string]string{"emoji_id": "abcd"}}, nil, false},
		{"emoji package", "sticker", qq.Segment{Type: "image", Data: map[string]string{"emoji_package_id": "1"}}, nil, false},
		{"mall sticker", "sticker", qq.Segment{Type: "mface"}, nil, false},
		{"QQ face", "sticker", qq.Segment{Type: "face"}, nil, false},
		{"GIF89", "sticker", qq.Segment{Type: "image"}, []byte("GIF89a"), false},
		{"GIF87", "sticker", qq.Segment{Type: "image"}, []byte("GIF87a"), false},
		{"library match", "sticker", qq.Segment{Type: "image"}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyMedia(tc.seg, tc.raw, tc.known); got != tc.kind {
				t.Fatalf("got %s want %s", got, tc.kind)
			}
			if len(tc.raw) == 0 && !tc.known && ClassifySegment(tc.seg) != tc.kind {
				t.Fatal("segment classification differs")
			}
		})
	}
}

func TestIntentWhitespaceAndPreview(t *testing.T) {
	text, query := ExtractIntent("笑死 [[ Sticker : 哈哈  ]]")
	if text != "笑死" || query != "哈哈" {
		t.Fatal(text, query)
	}
	for _, url := range []string{"https://gchat.qpic.cn/preview", "http://127.0.0.1/preview", "file:///tmp/a"} {
		_, ok := Preview(qq.Segment{Type: "mface", Data: map[string]string{"url": url}})
		if ok != (url == "https://gchat.qpic.cn/preview") {
			t.Fatal(url, ok)
		}
	}
	if MediaLabel("sticker", "[动画表情]") != "[表情包]" || MediaLabel("sticker", "[无语]") != "[表情包: 无语]" {
		t.Fatal("summary rendering")
	}
}
