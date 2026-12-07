package model

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPluginMaterialSummaryUsesPanelSummaryBinding(t *testing.T) {
	bindings := Uniform(Target{Provider: "fixture", Model: "chat"})
	bindings["summary"] = Target{Provider: "fixture", Model: "light-summary"}
	input := `{"target_count":12,"focus_topics":["动漫","游戏"],"items":[{"id":1,"title":"新作品PV","source":"知乎热榜","section":"娱乐","text":"公开素材"}]}`
	g := New(&independentCriticLedger{}, rsiAdapter(func(ctx context.Context, target Target, msg []Message, max int) (Result, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) < 120*time.Second {
			t.Fatal("summary timeout too short", time.Until(deadline))
		}
		if target.Model != "light-summary" || !strings.Contains(msg[0].Text, "sources") || !strings.Contains(msg[0].Text, "语义相关") || !strings.Contains(msg[0].Text, "section必填") || msg[1].Text != input || max != 8192 {
			t.Fatal(target, msg, max)
		}
		return Result{Text: `{"cards":[{"title":"长响应验证","body":"` + strings.Repeat("字", 1500) + `"}]}`}, nil
	}), bindings, map[string]bool{"fixture": true})
	out, err := g.SummarizePluginMaterials(t.Context(), input)
	if err != nil || len([]rune(out)) <= 1200 {
		t.Fatal(len([]rune(out)), err)
	}
}
