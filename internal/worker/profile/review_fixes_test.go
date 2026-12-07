package profile

import (
	"context"
	"encoding/json"
	"lunarvow/internal/napcat"
	"strings"
	"testing"
	"time"
)

func TestAvatarCandidatesAreSeparateAndHonorConfiguredScore(t *testing.T) {
	for _, params := range []string{`{}`, `{"file":"profile-asset:1"}`} {
		r := newRepo()
		r.config.AvatarMinScore = 9
		r.material.AvatarCandidates = []string{"profile-asset:1"}
		r.material.Images = []string{"https://example.com/rejected-surf.jpg"}
		w := Worker{Repo: r, ReviewAvatar: func(_ context.Context, image string) (Review, error) {
			if image != "profile-asset:1" {
				t.Fatal("used post illustration as avatar", image)
			}
			return Review{Score: 8}, nil
		}}
		if e := w.execute(t.Context(), Action{ID: 1, Action: "set_qq_avatar", Module: "profile", Params: json.RawMessage(params)}); e != nil || r.codes[1] != "avatar_taste_low" {
			t.Fatal(e, r.codes)
		}
		if r.configCalls != 1 {
			t.Fatal("config queried repeatedly", r.configCalls)
		}
	}
	r := newRepo()
	r.material.Images = []string{"https://example.com/rejected-surf.jpg"}
	w := Worker{Repo: r, ReviewAvatar: func(context.Context, string) (Review, error) {
		t.Fatal("reviewed post illustration")
		return Review{}, nil
	}}
	if e := w.execute(t.Context(), Action{ID: 1, Action: "set_qq_avatar", Module: "profile", Params: json.RawMessage(`{}`)}); e != nil || r.codes[1] != "no_avatar_candidate" {
		t.Fatal(e, r.codes)
	}
}
func TestEmptyEngagementActionsPreserveDMFollowup(t *testing.T) {
	r := newRepo()
	r.config.LikeEnabled = false
	r.config.CommentEnabled = false
	r.friends["60"] = true
	followup := &DMFollowup{Trigger: true, Topic: "游戏", Summary: "通关了"}
	w := Worker{Repo: r, Client: fixtureClient{friends: []string{"60"}}, Decide: func(_ context.Context, _ string, _ json.RawMessage, m Material) (Decision, error) {
		if m.AllowedActions == nil || len(m.AllowedActions) != 0 {
			t.Fatal(m.AllowedActions)
		}
		return Decision{Action: "like_qzone", Params: json.RawMessage(`{}`), DMFollowup: followup}, nil
	}}
	payload, _ := json.Marshal(napcat.QzoneFeed{Uin: "60", TID: "post", Abstime: time.Now().Unix()})
	if e := w.execute(t.Context(), Action{ID: 1, Module: "qzone", Action: "qzone_interact", TargetUin: "60", RefTID: "post", Params: payload}); e != nil || r.codes[1] != "chose_silence" || r.finished[1].DMFollowup != followup {
		t.Fatal(e, r.codes, r.finished)
	}
}
func TestAITestFallbackOnlyRecordsFeeds(t *testing.T) {
	r := newRepo()
	r.friends["60"] = true
	sends := []string{}
	w := Worker{Repo: r, Client: fixtureClient{friends: []string{"60"}, send: func(_ context.Context, action string, _ map[string]any) (napcat.Response, error) {
		sends = append(sends, action)
		if action == "get_qzone_feeds" {
			return okResponse(`{"feeds":[{"uin":"60","tid":"post","content":"<3 <<书名>>","abstime":1800000000}]}`), nil
		}
		return okResponse(`{}`), nil
	}}, Decide: func(_ context.Context, action string, _ json.RawMessage, _ Material) (Decision, error) {
		return Decision{Action: action, Params: json.RawMessage(`{}`)}, nil
	}}
	if e := w.execute(t.Context(), Action{ID: 1, Module: "qzone", Action: "like_qzone", Origin: "admin", Mode: "ai", Params: json.RawMessage(`{}`)}); e != nil {
		t.Fatal(e)
	}
	if len(r.recorded) != 1 || len(r.immediate) != 0 || len(sends) != 2 || r.recorded[0].Content != "<3 <<书名>>" {
		t.Fatal(r.recorded, r.immediate, sends)
	}
}
func TestQzoneExcerptPreservesPlainAngles(t *testing.T) {
	for _, text := range []string{"<3", "<<书名>>", "a < b\n晚安 <3"} {
		if got := qzoneContentExcerpt(text); got != text {
			t.Fatal(text, got)
		}
	}
	if got := qzoneContentExcerpt(`<p>晚安<br>朋友</p>`); strings.Contains(got, "<") || !strings.Contains(got, "朋友") {
		t.Fatal(got)
	}
	if got := qzoneContentExcerpt(strings.Repeat("字", 1600)); len([]rune(got)) != 1500 {
		t.Fatal(len([]rune(got)))
	}
}
