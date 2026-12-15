package model

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPluginDigestBindingPromptAndLimits(t *testing.T) {
	for _, tc := range []struct {
		system       string
		tokens, want int
	}{{"plugin instructions", 0, 4096}, {"", 1, 128}, {"", 99999, 8192}} {
		b := Uniform(Target{Provider: "fixture", Model: "chat"})
		b["summary"] = Target{Provider: "fixture", Model: "summary"}
		g := New(&independentCriticLedger{}, rsiAdapter(func(ctx context.Context, target Target, msg []Message, max int) (Result, error) {
			d, ok := ctx.Deadline()
			if !ok || time.Until(d) < 120*time.Second {
				t.Error("missing generation deadline")
			}
			if target.Model != "summary" || max != tc.want || msg[len(msg)-1].Text != "public" {
				t.Error(target, msg, max)
			}
			if tc.system != "" {
				if len(msg) != 2 || msg[0].Role != "system" || msg[0].Text != tc.system {
					t.Error(msg)
				}
			} else if len(msg) != 1 {
				t.Error(msg)
			}
			return Result{Text: `{"result":"ok"}`}, nil
		}), b, map[string]bool{"fixture": true})
		out, e := g.DigestPlugin(t.Context(), PluginDigestRequest{System: tc.system, User: "public", MaxTokens: tc.tokens, JSONObject: true, Operation: "custom.tag"})
		if e != nil || out.Text != `{"result":"ok"}` {
			t.Fatal(out, e)
		}
	}
}
func TestPluginDigestRejectsInvalidInputAndJSON(t *testing.T) {
	calls := 0
	g := New(&independentCriticLedger{}, rsiAdapter(func(context.Context, Target, []Message, int) (Result, error) {
		calls++
		return Result{Text: "plain text"}, nil
	}), Uniform(Target{Provider: "fixture", Model: "summary"}), map[string]bool{"fixture": true})
	for _, r := range []PluginDigestRequest{{User: "  "}, {System: strings.Repeat("s", (16<<10)+1), User: "ok"}, {User: strings.Repeat("u", (128<<10)+1)}} {
		if _, e := g.DigestPlugin(t.Context(), r); e == nil {
			t.Fatal("accepted invalid input")
		}
	}
	if calls != 0 {
		t.Fatal(calls)
	}
	if _, e := g.DigestPlugin(t.Context(), PluginDigestRequest{User: "public", JSONObject: true}); e == nil {
		t.Fatal("accepted non-object response")
	}
	if _, e := g.DigestPlugin(t.Context(), PluginDigestRequest{User: "public", Operation: "bad\nlabel"}); e != nil {
		t.Fatal(e)
	}
}
