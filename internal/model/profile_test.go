package model

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/worker/profile"
)

func TestPublicProfilePromptsAndIndependentModelSlots(t *testing.T) {
	bindings := Uniform(Target{Provider: "fixture", Model: "summary"})
	bindings["vision"] = Target{Provider: "fixture", Model: "vision"}
	g := New(&independentCriticLedger{}, rsiAdapter(func(ctx context.Context, target Target, m []Message, _ int) (Result, error) {
		if target.Model == "vision" {
			return Result{Text: `{"score":8,"description":"月亮头像"}`}, nil
		}
		if !strings.Contains(m[1].Text, "爵士见闻") || strings.Contains(m[1].Text, "PRIVATE_SENTINEL") || strings.Contains(m[1].Text, "BASE64_BODY_SENTINEL") {
			t.Fatal(m)
		}
		return Result{Text: `{"action":"send_qzone_msg","params":{"content":"听点爵士","images":["image:0","https://invented.invalid/image"]}}`}, nil
	}), bindings, map[string]bool{"fixture": true})
	// Saturating chat slots must not stop an isolated public profile decision.
	g.slots <- struct{}{}
	g.slots <- struct{}{}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	d, e := g.ProfileDecision(ctx, "send_qzone_msg", json.RawMessage(`{}`), profile.Material{Self: []string{"爵士见闻"}, Images: []string{"base64://BASE64_BODY_SENTINEL"}})
	if e != nil || d.Action != "send_qzone_msg" {
		t.Fatal(d, e)
	}
	var params struct {
		Images []string `json:"images"`
	}
	_ = json.Unmarshal(d.Params, &params)
	if len(params.Images) != 1 || params.Images[0] != "base64://BASE64_BODY_SENTINEL" {
		t.Fatal(string(d.Params))
	}
	v, e := g.ReviewProfileAvatar(ctx, "https://example.com/animated.gif")
	if e != nil || v.Score != 8 {
		t.Fatal(v, e)
	}
}

func TestQzoneDecisionPromptIncludesEnabledActions(t *testing.T) {
	bindings := Uniform(Target{Provider: "fixture", Model: "summary"})
	g := New(&independentCriticLedger{}, rsiAdapter(func(_ context.Context, _ Target, m []Message, _ int) (Result, error) {
		if !strings.Contains(m[0].Text, "public_material.allowed_actions") {
			t.Fatal(m[0].Text)
		}
		input, _, _ := strings.Cut(m[1].Text, "\n公开图片描述：")
		var payload struct {
			Material profile.Material `json:"public_material"`
		}
		if err := json.Unmarshal([]byte(input), &payload); err != nil {
			t.Fatal(err)
		}
		if len(payload.Material.AllowedActions) != 1 || payload.Material.AllowedActions[0] != "like_qzone" {
			t.Fatal(payload.Material)
		}
		return Result{Text: `{"action":"like_qzone","params":{}}`}, nil
	}), bindings, map[string]bool{"fixture": true})
	d, err := g.ProfileDecision(t.Context(), "qzone_interact", json.RawMessage(`{"content":"晴天"}`), profile.Material{AllowedActions: []string{"like_qzone"}})
	if err != nil || d.Action != "like_qzone" {
		t.Fatal(d, err)
	}
}
