package qq

import (
	"reflect"
	"strings"
	"testing"
)

func TestSplitBubbles(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{" \n ", nil}, {"好呀。", []string{"好呀"}}, {"  第一条。\r\n\r\n 第二条。\r第三条\n第四条", []string{"第一条", "第二条", "第三条\n第四条"}},
		{"等等……。\n等等...。\n等等。。", []string{"等等……。", "等等...。", "等等。。"}},
		{strings.Repeat("长", 25) + "。", []string{strings.Repeat("长", 25) + "。"}},
		{"代码\n```go\nfmt.Println(1)\n```", []string{"代码\n```go\nfmt.Println(1)\n```"}},
	} {
		if got := SplitBubbles(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q: %#v, want %#v", tc.in, got, tc.want)
		}
	}
}
