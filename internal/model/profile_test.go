package model

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/jsonobject"
	"lunarvow/internal/worker/profile"
)

func TestAvatarReviewToleratesScoresAndClassifiesInvalidJSON(t *testing.T) {
	bindings := Uniform(Target{Provider: "fixture", Model: "vision"})
	bindings["vision"] = Target{Provider: "fixture", Model: "vision"}
	for _, tc := range []struct {
		raw  string
		want int
	}{
		{`{"score":8,"description":"月亮"}`, 8},
		{`{"score":"8","description":"月亮"}`, 8},
		{`{"score":8.0}`, 8},
		{`{"score":6.9}`, 6},
		{"不是JSON", 0},
		{`{score:8}`, 0},
		{`{"description":"月亮"}`, 0},
		{`{"score":11}`, 0},
		{`{"score":"bad"}`, 0},
	} {
		g := New(&independentCriticLedger{}, rsiAdapter(func(_ context.Context, _ Target, _ []Message, tokens int) (Result, error) {
			if tokens != 800 {
				t.Fatal(tokens)
			}
			return Result{Text: tc.raw}, nil
		}), bindings, map[string]bool{"fixture": true})
		review, err := g.ReviewProfileAvatar(t.Context(), "https://example.com/avatar.gif")
		if tc.want > 0 {
			if err != nil || review.Score != tc.want {
				t.Fatal(review, err)
			}
		} else if jsonobject.Reason(err) != "vision_invalid_json" {
			t.Fatal(tc.raw, err)
		}
	}
	g := New(&independentCriticLedger{}, rsiAdapter(func(context.Context, Target, []Message, int) (Result, error) {
		return Result{}, Failure{Code: "provider_unavailable"}
	}), bindings, map[string]bool{"fixture": true})
	if _, err := g.ReviewProfileAvatar(t.Context(), "https://example.com/avatar.gif"); Code(err) != "provider_unavailable" {
		t.Fatal(err)
	}
}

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
	for range g.RoleConcurrency() {
		g.roleSlots["chat"] <- struct{}{}
	}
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
