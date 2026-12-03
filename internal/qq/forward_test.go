package qq

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestForwardNodesPreserveTextAndImages(t *testing.T) {
	for _, kind := range []string{"dm", "group"} {
		r := ForwardRequest{Kind: kind, TargetID: "20001", Nodes: []ForwardNode{{Name: "插件\n通知", Text: "说明 & 链接", Images: []string{"http://images:8080/a.gif?size=2", "base64://aGVsbG8="}}, {Images: []string{"https://example.com/b.png"}}}}
		op, p, err := ForwardParams("10001", r)
		if err != nil {
			t.Fatal(err)
		}
		if kind == "dm" && op != "send_private_forward_msg" || kind == "group" && op != "send_group_forward_msg" {
			t.Fatal(op)
		}
		raw, _ := json.Marshal(p)
		var parsed struct {
			Messages []struct {
				Type string
				Data struct {
					UIN     json.Number
					Name    string
					Content []Segment
				}
			}
		}
		if json.Unmarshal(raw, &parsed) != nil || len(parsed.Messages) != 2 {
			t.Fatal(string(raw))
		}
		n := parsed.Messages[0]
		if n.Type != "node" || n.Data.UIN != "10001" || n.Data.Name != "插件通知" || len(n.Data.Content) != 3 || n.Data.Content[0].Data["text"] != "说明 & 链接" || n.Data.Content[1].Data["file"] != r.Nodes[0].Images[0] || n.Data.Content[2].Type != "image" {
			t.Fatal(string(raw))
		}
		if parsed.Messages[1].Data.Name == "" {
			t.Fatal("default node author absent")
		}
	}
}
func TestForwardValidationAndTextOnly(t *testing.T) {
	base := ForwardRequest{Kind: "dm", TargetID: "20001", Nodes: []ForwardNode{{Text: "正常内容"}}}
	for _, edit := range []func(*ForwardRequest){
		func(r *ForwardRequest) { r.IdempotencyKey = strings.Repeat("x", 129) }, func(r *ForwardRequest) { r.IdempotencyKey = "key\n" }, func(r *ForwardRequest) { r.IdempotencyKey = strings.Repeat("中", 43) },
		func(r *ForwardRequest) { r.Kind = "other" }, func(r *ForwardRequest) { r.TargetID = "0" }, func(r *ForwardRequest) { r.TargetID = "+20001" }, func(r *ForwardRequest) { r.TargetID = "020001" }, func(r *ForwardRequest) { r.Nodes = nil }, func(r *ForwardRequest) { r.Nodes = []ForwardNode{{Name: "空"}} },
		func(r *ForwardRequest) { r.Nodes = []ForwardNode{{Images: []string{"file:///private"}}} }, func(r *ForwardRequest) { r.Nodes = []ForwardNode{{Images: []string{"base64://??"}}} }, func(r *ForwardRequest) {
			r.Nodes = []ForwardNode{{Images: []string{"https://key:secret@example.com/a"}}}
		},
	} {
		r := base
		edit(&r)
		if r.Validate() == nil {
			t.Fatal("invalid payload accepted", r)
		}
	}
	r := ForwardRequest{Kind: "group", TargetID: "20001", FallbackText: "独立文本通知"}
	op, p, err := ForwardParams("", r)
	if err != nil || op != "send_group_msg" || p["messages"] != nil || !strings.Contains(op, "msg") {
		t.Fatal(op, p, err)
	}
}
