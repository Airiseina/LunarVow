package model

import (
	"context"
	"encoding/json"
	"lunarvow/internal/task"
	"lunarvow/internal/worker/profile"
	"strings"
	"testing"
	"time"
)

func TestStickerVisionBudgetDefaultsAndOverrides(t *testing.T) {
	b := (Budgets{}).defaults()
	if b.StickerVisionMaxTokens != 2048 || b.StickerVisionAttempts != 1 || b.StickerVisionTimeout != 90*time.Second {
		t.Fatal(b)
	}
	custom := Budgets{StickerVisionMaxTokens: 1234, StickerVisionAttempts: 2, StickerVisionTimeout: 25 * time.Second}.defaults()
	if custom.StickerVisionMaxTokens != 1234 || custom.StickerVisionAttempts != 2 || custom.StickerVisionTimeout != 25*time.Second {
		t.Fatal(custom)
	}
	calls := 0
	bindings := Uniform(Target{Provider: "fixture", Model: "vision"})
	bindings["vision"] = Target{Provider: "fixture", Model: "vision"}
	g := New(&independentCriticLedger{}, rsiAdapter(func(ctx context.Context, _ Target, _ []Message, tokens int) (Result, error) {
		calls++
		d, ok := ctx.Deadline()
		if tokens != 2048 || !ok || time.Until(d) > 90*time.Second || time.Until(d) < 88*time.Second {
			t.Fatal(tokens, time.Until(d))
		}
		return Result{Text: "可爱"}, nil
	}), bindings, map[string]bool{"fixture": true})
	// Saturating chat slots must not block sticker vision on its dedicated lane.
	for range g.RoleConcurrency() {
		g.roleSlots["chat"] <- struct{}{}
	}
	if _, e := g.StickerTag(t.Context(), "base64://fixture", func(context.Context) bool { return true }); e != nil || calls != 1 {
		t.Fatal(e, calls)
	}
}
func TestProfileActionPromptsAndIsolatedLongnickMaterial(t *testing.T) {
	prompts := map[string]bool{}
	for _, action := range []string{"set_self_longnick", "set_qq_profile", "set_qzone_profile", "set_diy_online_status", "send_qzone_msg", "like_qzone", "comment_qzone", "qzone_interact", "get_qzone_feeds"} {
		g := New(&independentCriticLedger{}, rsiAdapter(func(_ context.Context, _ Target, m []Message, _ int) (Result, error) {
			if prompts[m[0].Text] {
				t.Fatal("shared action prompt", action)
			}
			prompts[m[0].Text] = true
			input, _, _ := strings.Cut(m[1].Text, "\n公开图片描述：")
			var v map[string]any
			if e := json.Unmarshal([]byte(input), &v); e != nil {
				t.Fatal(e)
			}
			if !strings.Contains(v["current_time"].(string), "星期") {
				t.Fatal(v)
			}
			if action == "set_self_longnick" {
				if strings.Contains(input, "PUBLIC_SENTINEL") || v["requested_action"] != "set_self_longnick" {
					t.Fatal(input)
				}
			}
			if action == "qzone_interact" && v["allow_dm_followup"] != true {
				t.Fatal(v)
			}
			return Result{Text: `{"action":"skip","params":{}}`}, nil
		}), Uniform(Target{Provider: "fixture", Model: "summary"}), map[string]bool{"fixture": true})
		feed, _ := json.Marshal(map[string]any{"abstime": time.Now().Add(-time.Hour).Unix()})
		if _, e := g.ProfileDecision(t.Context(), action, feed, profile.Material{Self: []string{"PUBLIC_SENTINEL"}}); e != nil {
			t.Fatal(action, e)
		}
	}
}
func TestSurfPromptUsesInterestsAsSeedsAndHistoryAsExclusions(t *testing.T) {
	g := New(&independentCriticLedger{}, rsiAdapter(func(_ context.Context, _ Target, m []Message, _ int) (Result, error) {
		var v map[string]any
		if e := json.Unmarshal([]byte(m[1].Text), &v); e != nil {
			t.Fatal(e)
		}
		if v["current_year"] != float64(time.Now().In(time.FixedZone("Asia/Shanghai", 8*3600)).Year()) || v["interest_mode"] != "custom_only" || !strings.Contains(m[0].Text, "绝不是正向种子") {
			t.Fatal(v, m[0].Text)
		}
		return Result{Text: `{"queries":["游戏原声"]}`}, nil
	}), Uniform(Target{Provider: "fixture", Model: "summary"}), map[string]bool{"fixture": true})
	if _, e := g.SurfQueries(t.Context(), task.SurfContext{Interests: []string{"游戏原声"}, Mode: "custom_only", Exclude: []string{"新番"}, RecentTags: []string{"动画"}}); e != nil {
		t.Fatal(e)
	}
}

func TestLifeFeedPromptComparesPublicationWithCurrentDate(t *testing.T) {
	g := New(&independentCriticLedger{}, rsiAdapter(func(_ context.Context, _ Target, m []Message, _ int) (Result, error) {
		var v map[string]any
		if e := json.Unmarshal([]byte(m[1].Text), &v); e != nil {
			t.Fatal(e)
		}
		if v["published_at"] != "2020-10-01" || v["current_date"] == nil || !strings.Contains(m[0].Text, "interest_score降为1~3") || !strings.Contains(m[1].Text, "旧番推荐") {
			t.Fatal(v, m[0].Text)
		}
		return Result{Text: `{"interest_score":2,"summary":"2020年的旧番推荐"}`}, nil
	}), Uniform(Target{Provider: "fixture", Model: "summary"}), map[string]bool{"fixture": true})
	if _, e := g.SummarizeLifeFeed(t.Context(), `{"title":"旧番推荐","published_at":"2020-10-01"}`, nil); e != nil {
		t.Fatal(e)
	}
}

func TestUnknownPublicationStaysUnknown(t *testing.T) {
	g := New(&independentCriticLedger{}, rsiAdapter(func(_ context.Context, _ Target, m []Message, _ int) (Result, error) {
		var v map[string]any
		if e := json.Unmarshal([]byte(m[1].Text), &v); e != nil {
			t.Fatal(e)
		}
		if v["published_at"] != nil || !strings.Contains(m[0].Text, "抓取或入库时间不等于发布时间") {
			t.Fatal(v, m[0].Text)
		}
		return Result{Text: `{"interest_score":2}`}, nil
	}), Uniform(Target{Provider: "fixture", Model: "summary"}), map[string]bool{"fixture": true})
	input, _ := json.Marshal(map[string]any{"published_at": nil, "created_at": time.Now(), "text": "2020年秋季推荐"})
	if _, e := g.SummarizeLifeFeed(t.Context(), string(input), nil); e != nil {
		t.Fatal(e)
	}
}

func TestPostIllustrationsRemainVisibleWithFullAvatarPool(t *testing.T) {
	material := profile.Material{Images: []string{"https://example.com/life.jpg"}, ImageHints: map[string]string{"https://example.com/life.jpg": "见闻里的小猫"}}
	for range 10 {
		material.AvatarCandidates = append(material.AvatarCandidates, "profile-asset:1")
	}
	g := New(&independentCriticLedger{}, rsiAdapter(func(_ context.Context, _ Target, m []Message, _ int) (Result, error) {
		if strings.Contains(m[1].Text, "profile-asset:") || !strings.Contains(m[1].Text, "见闻里的小猫") {
			t.Fatal(m[1].Text)
		}
		return Result{Text: `{"action":"send_qzone_msg","params":{"content":"小猫~","images":["image:0"]}}`}, nil
	}), Uniform(Target{Provider: "fixture", Model: "summary"}), map[string]bool{"fixture": true})
	d, e := g.ProfileDecision(t.Context(), "send_qzone_msg", json.RawMessage(`{}`), material)
	if e != nil || !strings.Contains(string(d.Params), "https://example.com/life.jpg") {
		t.Fatal(d, e)
	}
}

func TestQzonePostUsesChatBindingAndLongnickRetriesEmptyResponse(t *testing.T) {
	bindings := Uniform(Target{Provider: "fixture", Model: "summary-model"})
	bindings["chat"] = Target{Provider: "fixture", Model: "chat-model"}
	var gotModel string
	g := New(&independentCriticLedger{}, rsiAdapter(func(_ context.Context, target Target, _ []Message, _ int) (Result, error) {
		gotModel = target.Model
		return Result{Text: `{"action":"send_qzone_msg","params":{"content":"刚通关太爽了"}}`}, nil
	}), bindings, map[string]bool{"fixture": true})
	d, err := g.ProfileDecision(t.Context(), "send_qzone_msg", json.RawMessage(`{}`), profile.Material{})
	if err != nil || gotModel != "chat-model" || d.Action != "send_qzone_msg" {
		t.Fatal(gotModel, d, err)
	}
	attempts := 0
	g2 := New(&independentCriticLedger{}, rsiAdapter(func(_ context.Context, _ Target, m []Message, _ int) (Result, error) {
		attempts++
		if !strings.Contains(m[1].Text, `"requested_action":"set_self_longnick"`) {
			t.Fatal(m[1].Text)
		}
		if attempts == 1 {
			return Result{Text: ""}, nil
		}
		return Result{Text: `{"action":"set_self_longnick","params":{"longNick":"心能愈疾三千。"}}`}, nil
	}), bindings, map[string]bool{"fixture": true})
	d, err = g2.ProfileDecision(t.Context(), "set_self_longnick", json.RawMessage(`{}`), profile.Material{})
	if err != nil || attempts != 2 || d.Action != "set_self_longnick" {
		t.Fatal(attempts, d, err)
	}
}
