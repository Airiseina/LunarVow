package redline

import "testing"

func TestConfigurableTerms(t *testing.T) {
	terms := Terms{Mild: []string{"", "轻度示例"}, Severe: []string{"重度示例"}}
	for input, want := range map[string]Level{"普通聊天": Clear, "一个轻度示例": Mild, "轻度示例和重度示例": Severe} {
		if got := terms.Check(input); got != want || (Terms{}).Check(input) != Clear {
			t.Errorf("%q gave %d, want %d", input, got, want)
		}
	}
}
