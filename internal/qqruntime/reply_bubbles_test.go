package qqruntime

import (
	"encoding/json"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"testing"
)

func TestReplyOnlyOnFirstBubble(t *testing.T) {
	for _, task := range []string{"", "result"} {
		for _, at := range []bool{false, true} {
			d := &store.QQDelivery{Text: "第一句\n第二句", TaskKind: task}
			segments := []any{map[string]any{"type": "text", "data": map[string]string{"text": d.Text}}}
			if at {
				segments = append([]any{map[string]any{"type": "at", "data": map[string]string{"qq": "20001"}}}, segments...)
			}
			params := map[string]any{"message": segments}
			original, _ := json.Marshal(params)
			for _, id := range []string{"", "42"} {
				parts := deliveryParts(d, params, qq.Segment{Type: "face"}, id)
				for i, part := range parts {
					raw, _ := json.Marshal(part.message)
					var segs []qq.Segment
					_ = json.Unmarshal(raw, &segs)
					quotes := 0
					for _, s := range segs {
						if s.Type == "reply" {
							quotes++
							if s.Data["id"] != id {
								t.Fatal(s)
							}
						}
					}
					want := 0
					if id != "" && i == 0 {
						want = 1
					}
					if quotes != want {
						t.Fatal(i, string(raw))
					}
				}
			}
			after, _ := json.Marshal(params)
			if string(original) != string(after) {
				t.Fatal("mutated persisted payload")
			}
		}
	}
	d := &store.QQDelivery{TaskKind: "result"}
	for _, segments := range []any{[]any{map[string]any{"type": "reply", "data": map[string]string{"id": "old"}}}, []qq.Segment{{Type: "reply", Data: map[string]string{"id": "old"}}}} {
		parts := deliveryParts(d, map[string]any{"message": segments}, nil, "new")
		raw, _ := json.Marshal(parts[0].message)
		var segs []qq.Segment
		_ = json.Unmarshal(raw, &segs)
		if len(segs) != 1 || segs[0].Data["id"] != "old" {
			t.Fatal(string(raw))
		}
	}
}
