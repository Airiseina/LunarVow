package qq

import (
	"encoding/base64"
	"reflect"
	"strings"
	"testing"
)

func TestSplitForwardNodeBudgetsAndOversizedNode(t *testing.T) {
	for _, tc := range []struct {
		name  string
		nodes []ForwardNode
		sizes []int
	}{
		{"runes", []ForwardNode{{Text: strings.Repeat("a", 1600)}, {Text: strings.Repeat("b", 1600)}, {Text: "c"}}, []int{2, 1}},
		{"utf8 bytes", []ForwardNode{{Text: strings.Repeat("中", 1500)}, {Text: strings.Repeat("文", 1500)}, {Text: "字"}}, []int{2, 1}},
		{"images", []ForwardNode{{Text: "a", Images: []string{"1", "2", "3", "4"}}, {Text: "b", Images: []string{"5", "6"}}, {Text: "c", Images: []string{"7"}}}, []int{2, 1}},
		{"oversized node", []ForwardNode{{Text: "a"}, {Text: strings.Repeat("大", 9000), Images: []string{"image"}}, {Text: "c"}}, []int{1, 1, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			batches := SplitForwardNodes(tc.nodes)
			var sizes []int
			var flat []ForwardNode
			for _, b := range batches {
				sizes = append(sizes, len(b))
				flat = append(flat, b...)
			}
			if !reflect.DeepEqual(sizes, tc.sizes) || !reflect.DeepEqual(flat, tc.nodes) {
				t.Fatal("split lost content/order", sizes)
			}
		})
	}
	nodes := make([]ForwardNode, 29)
	for i := range nodes {
		nodes[i].Text = "x"
	}
	batches := SplitForwardNodes(nodes)
	if len(batches) != 3 || len(batches[0]) != 14 || len(batches[1]) != 14 || len(batches[2]) != 1 {
		t.Fatal("node limit", batches)
	}
	if len(SplitForwardNodes(nil)) != 0 {
		t.Fatal("empty input")
	}
}
func TestForwardInlineImageLimits(t *testing.T) {
	r := ForwardRequest{Kind: "dm", TargetID: "1", Nodes: []ForwardNode{{Images: []string{"base64://" + base64.StdEncoding.EncodeToString(make([]byte, (2<<20)+1))}}}}
	if r.Validate() == nil {
		t.Fatal("oversize inline image accepted")
	}
	r.Nodes[0].Images = make([]string, 16)
	for i := range r.Nodes[0].Images {
		r.Nodes[0].Images[i] = "https://image/a.gif"
	}
	if r.Validate() == nil {
		t.Fatal("sixteenth image accepted")
	}
}
