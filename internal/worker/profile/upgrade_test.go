package profile

import (
	"context"
	"encoding/json"
	"fmt"
	"lunarvow/internal/napcat"
	"strings"
	"testing"
	"time"
)

func TestAllNineActionsSupportAITest(t *testing.T) {
	for action, params := range map[string]string{
		"set_qq_avatar": `{"file":"profile-asset:1"}`, "set_self_longnick": `{"longNick":"月色如水"}`, "set_qq_profile": `{"nickname":"星奈","sex":2}`,
		"set_qzone_profile": `{"name":"小小角落"}`, "set_diy_online_status": `{"face_id":"14","face_type":"1","wording":"听歌"}`,
		"send_qzone_msg": `{"content":"有点困~"}`, "get_qzone_feeds": `{}`, "like_qzone": `{}`, "comment_qzone": `{"content":"好可爱"}`,
	} {
		t.Run(action, func(t *testing.T) {
			r := newRepo()
			r.material.Self = nil
			r.material.AvatarCandidates = []string{"profile-asset:1"}
			r.friends["60"] = true
			r.feeds = []napcat.QzoneFeed{{Uin: "60", TID: "post", Content: "终于通关了", Abstime: time.Now().Add(-time.Hour).Unix()}}
			decisions, sends := 0, 0
			w := Worker{Repo: r, ReviewAvatar: func(context.Context, string) (Review, error) { return Review{Score: 8}, nil }, Decide: func(_ context.Context, a string, _ json.RawMessage, _ Material) (Decision, error) {
				decisions++
				return Decision{Action: a, Params: json.RawMessage(params)}, nil
			}, Client: fixtureClient{friends: []string{"60"}, send: func(_ context.Context, a string, p map[string]any) (napcat.Response, error) {
				sends++
				if a != action {
					t.Fatal(a, action)
				}
				if a == "like_qzone" {
					if p["target_uin"] != "60" || p["tid"] != "post" || p["abstime"] != float64(r.feeds[0].Abstime) {
						t.Fatal(p)
					}
				}
				if a == "comment_qzone" {
					if _, hasAbstime := p["abstime"]; hasAbstime || p["target_uin"] != "60" || p["tid"] != "post" {
						t.Fatal(p)
					}
				}
				if a == "get_qzone_feeds" {
					return okResponse(`{"items":[]}`), nil
				}
				return okResponse(`{}`), nil
			}}}
			if e := w.execute(t.Context(), Action{ID: 1, Action: action, Module: Module(action), Origin: "admin", Mode: "ai", Params: json.RawMessage(`{}`)}); e != nil || sends != 1 || r.states[1] != "done" {
				t.Fatal(e, sends, r.states, r.codes)
			}
			if action != "get_qzone_feeds" && action != "set_qq_avatar" && decisions != 1 {
				t.Fatal(decisions)
			}
		})
	}
}
func TestAlreadyReviewedSurfAvatarSkipsVision(t *testing.T) {
	r := newRepo()
	r.material.AvatarCandidates = []string{"profile-asset:1"}
	r.material.AvatarReviews = map[string]Review{"profile-asset:1": {Score: 9, Description: "居中猫咪"}}
	r.config.AvatarMinScore = 8
	w := Worker{Repo: r, ReviewAvatar: func(context.Context, string) (Review, error) { t.Fatal("repeated vision"); return Review{}, nil }, Client: fixtureClient{send: func(context.Context, string, map[string]any) (napcat.Response, error) { return okResponse(`{}`), nil }}}
	if e := w.execute(t.Context(), Action{ID: 1, Module: "profile", Action: "set_qq_avatar", Params: json.RawMessage(`{}`)}); e != nil || r.states[1] != "done" {
		t.Fatal(e, r.states)
	}
}
func TestFeedsDiagnosticsAndImmediateAITestPlans(t *testing.T) {
	r := newRepo()
	r.friends["60"] = true
	parts := []string{}
	for i := 0; i < 5; i++ {
		parts = append(parts, fmt.Sprintf(`{"uin":"60","tid":"%d"}`, i))
	}
	wakes := 0
	w := Worker{Repo: r, Client: fixtureClient{friends: []string{"60"}}, Wake: func(string) { wakes++ }}
	summary, e := w.planFeeds(t.Context(), Action{Action: "get_qzone_feeds", Mode: "ai"}, json.RawMessage(`{"list":[`+strings.Join(parts, ",")+`]}`))
	if e != nil || !strings.Contains(summary, "拉取 5 条动态") || !strings.Contains(summary, "新安排互动 5 条") {
		t.Fatal(summary, e)
	}
	if wakes != 3 || len(r.immediate) != 5 || !r.immediate[0] || !r.immediate[2] || r.immediate[3] || r.immediate[4] {
		t.Fatal(wakes, r.immediate)
	}
	if _, e = w.planFeeds(t.Context(), Action{}, json.RawMessage(`{"unexpected":[]}`)); e == nil {
		t.Fatal("unrecognized feed succeeded")
	}
}

func TestAITestFallbackFeedFetchRetainsRiskCircuitBoundary(t *testing.T) {
	r := newRepo()
	w := Worker{Repo: r, Client: fixtureClient{send: func(context.Context, string, map[string]any) (napcat.Response, error) {
		code := 403
		return napcat.Response{Status: "failed", Retcode: &code}, nil
	}}}
	if e := w.execute(t.Context(), Action{ID: 1, Module: "qzone", Origin: "admin", Mode: "ai", Action: "like_qzone", Params: json.RawMessage(`{}`)}); e != nil || r.codes[1] != "napcat_risk_403" || !r.open["qzone"] || r.open["profile"] {
		t.Fatal(e, r.codes, r.open)
	}
}
