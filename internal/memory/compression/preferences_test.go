package compression

import (
	"context"
	"strings"
	"testing"
)

func TestNavigationOmitsDroppedHobbies(t *testing.T) {
	n, err := Navigation(t.Context(), []Node{{Body: "原神：已经退坑"}, {Body: "喜欢看球"}}, func(_ context.Context, kind, body string) (string, error) {
		if strings.Contains(body, "原神") || !strings.Contains(body, "看球") {
			t.Fatal(body)
		}
		return "核心画像：喜欢看球\n检索线索：原神（已停止，仅作排除线索）", nil
	})
	if err != nil || strings.Contains(n.Body, "原神") || !strings.Contains(n.Body, "看球") {
		t.Fatal(n, err)
	}
}
