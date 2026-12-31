package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"lunarvow/internal/jsonobject"
	"lunarvow/internal/napcat"
)

func TestAvatarReviewInvalidJSONHasItsOwnReason(t *testing.T) {
	for _, params := range []string{`{}`, `{"file":"https://example.com/avatar.gif"}`} {
		r := newRepo()
		r.material.AvatarCandidates = []string{"https://example.com/avatar.gif"}
		w := Worker{Repo: r, ReviewAvatar: func(context.Context, string) (Review, error) {
			return Review{}, jsonobject.ParseError("vision_invalid_json")
		}, Client: fixtureClient{send: func(context.Context, string, map[string]any) (napcat.Response, error) {
			t.Fatal("invalid review sent avatar")
			return napcat.Response{}, nil
		}}}
		if err := w.execute(t.Context(), Action{ID: 1, Module: "profile", Action: "set_qq_avatar", Params: json.RawMessage(params)}); err != nil || r.states[1] != "skipped" || r.codes[1] != "vision_invalid_json" {
			t.Fatal(err, r.states, r.codes)
		}
	}
	if avatarSummary("") != "我换了新的QQ头像。" {
		t.Fatal(avatarSummary(""))
	}
}

type fixtureRepo struct {
	mu                 sync.Mutex
	open               map[string]bool
	fail               map[string]int
	states             map[int64]string
	friends            map[string]bool
	familiar           []string
	feeds              []napcat.QzoneFeed
	immediate          []bool
	recorded           []napcat.QzoneFeed
	configCalls        int
	finished           map[int64]Action
	deny               bool
	current            bool
	config             Config
	material           Material
	codes              map[int64]string
	friendErr, planErr error
	resolve            func(context.Context, json.RawMessage) (json.RawMessage, error)
}

func newRepo() *fixtureRepo {
	return &fixtureRepo{open: map[string]bool{}, fail: map[string]int{}, states: map[int64]string{}, friends: map[string]bool{}, current: true,
		config: Config{LikeEnabled: true, CommentEnabled: true, AvatarMinScore: 8}, codes: map[int64]string{}, finished: map[int64]Action{},
		material: Material{Self: []string{"公开音乐见闻"}, Friend: []string{"喜欢爵士"}, Versions: []FactVersion{{ID: 1, Revision: 1}}}}
}
func (r *fixtureRepo) ProfileConfig(context.Context) (Config, error) {
	r.configCalls++
	return r.config, nil
}
func (*fixtureRepo) PlanProfile(context.Context, string, time.Time) error { return nil }
func (*fixtureRepo) ClaimProfile(context.Context, string, time.Time) (Action, bool, error) {
	return Action{}, false, nil
}
func (r *fixtureRepo) ProfileMaterial(context.Context, string) (Material, error) {
	return r.material, nil
}
func (r *fixtureRepo) ProfileMaterialCurrent(context.Context, []FactVersion) (bool, error) {
	return r.current, nil
}
func (r *fixtureRepo) ProfileFriend(_ context.Context, id string) (bool, error) {
	return r.friends[id], r.friendErr
}
func (r *fixtureRepo) ProfileFamiliarFriends(context.Context, int) ([]string, error) {
	return r.familiar, nil
}
func (r *fixtureRepo) PlanQzoneFeed(_ context.Context, f napcat.QzoneFeed, _ time.Time, immediate bool) (bool, error) {
	if r.planErr != nil {
		return false, r.planErr
	}
	r.feeds = append(r.feeds, f)
	r.immediate = append(r.immediate, immediate)
	return true, nil
}
func (r *fixtureRepo) RecordQzoneFeed(_ context.Context, f napcat.QzoneFeed, _ time.Time) (bool, error) {
	r.recorded = append(r.recorded, f)
	r.feeds = append(r.feeds, f)
	return true, nil
}
func (r *fixtureRepo) RecentQzoneFeed(context.Context, string, string) (napcat.QzoneFeed, bool, error) {
	if len(r.feeds) > 0 {
		return r.feeds[0], true, nil
	}
	return napcat.QzoneFeed{}, false, nil
}
func (r *fixtureRepo) ReserveProfile(_ context.Context, a Action, _ time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.open[a.Module] || r.deny {
		r.states[a.ID] = "skipped"
		return false, nil
	}
	return true, nil
}
func (r *fixtureRepo) ResolveProfileImages(ctx context.Context, p json.RawMessage) (json.RawMessage, error) {
	if r.resolve != nil {
		return r.resolve(ctx, p)
	}
	return p, nil
}
func (r *fixtureRepo) FinishProfile(_ context.Context, a Action, state, code string, risk bool, _ time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.states[a.ID] = state
	r.codes[a.ID] = code
	r.finished[a.ID] = a
	if state == "done" {
		r.fail[a.Module] = 0
	}
	if state != "failed" {
		return false, nil
	}
	r.fail[a.Module]++
	if !r.open[a.Module] && (risk || r.fail[a.Module] >= 2) {
		r.open[a.Module] = true
		return true, nil
	}
	return false, nil
}

type fixtureClient struct {
	send    func(context.Context, string, map[string]any) (napcat.Response, error)
	friends []string
}

func (f fixtureClient) FriendIDs(context.Context) ([]string, error) { return f.friends, nil }
func (f fixtureClient) Send(c context.Context, a string, p map[string]any, _ string) (napcat.Response, bool, error) {
	r, e := f.send(c, a, p)
	return r, true, e
}
func okResponse(data string) napcat.Response {
	zero := 0
	return napcat.Response{Status: "ok", Retcode: &zero, Data: json.RawMessage(data)}
}

func TestGeneratedPostPreservesCallerVisibilityAndImages(t *testing.T) {
	for _, tc := range []struct {
		params string
		right  float64
		image  string
	}{
		{`{"ugc_right":64,"images":["profile-asset:7"],"target_uins":[]}`, 64, "profile-asset:7"},
		{`{"content":"  ","ugc_right":4,"images":["https://example.com/caller.gif"]}`, 4, "https://example.com/caller.gif"},
		{`{"ugc_right":1,"images":[]}`, 1, "https://example.com/model.gif"},
	} {
		r := newRepo()
		decisions, sends := 0, 0
		w := Worker{Repo: r, Decide: func(_ context.Context, action string, params json.RawMessage, _ Material) (Decision, error) {
			decisions++
			if action != "send_qzone_msg" || string(params) != tc.params {
				t.Fatal(action, string(params))
			}
			return Decision{Action: action, Params: json.RawMessage(`{"content":"生成的文案","ugc_right":1,"target_uins":["12345"],"images":["https://example.com/model.gif"]}`)}, nil
		}, Client: fixtureClient{send: func(_ context.Context, action string, p map[string]any) (napcat.Response, error) {
			sends++
			images, _ := p["images"].([]any)
			if action != "send_qzone_msg" || p["content"] != "生成的文案" || p["ugc_right"] != tc.right || len(images) != 1 || images[0] != tc.image {
				t.Fatal(p)
			}
			if tc.right == 64 && len(p["target_uins"].([]any)) != 0 {
				t.Fatal("caller-selected recipients overwritten")
			}
			return okResponse(`{}`), nil
		}}}
		if err := w.execute(t.Context(), Action{ID: 1, Module: "qzone", Action: "send_qzone_msg", Params: json.RawMessage(tc.params)}); err != nil || decisions != 1 || sends != 1 || r.states[1] != "done" {
			t.Fatal(err, decisions, sends, r.states, r.codes)
		}
	}
}
func TestRiskOpensOnlyOneModuleAndAlertsOnce(t *testing.T) {
	r := newRepo()
	alerts, sends := 0, 0
	c := fixtureClient{send: func(ctx context.Context, a string, _ map[string]any) (napcat.Response, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("missing timeout")
		}
		sends++
		if a == "send_qzone_msg" {
			code := 1200
			return napcat.Response{Status: "failed", Retcode: &code, Wording: "Cookie expired secret-cookie"}, nil
		}
		return okResponse(`{"message_id":42}`), nil
	}}
	w := Worker{Repo: r, Client: c, Notify: func(_ context.Context, text string) error {
		alerts++
		if strings.Contains(text, "secret-cookie") {
			t.Fatal(text)
		}
		return nil
	}}
	a := Action{ID: 1, Module: "qzone", Action: "send_qzone_msg", Params: json.RawMessage(`{"content":"听了爵士","ugc_right":4}`)}
	if err := w.execute(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	a.ID = 2
	if err := w.execute(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if err := w.execute(t.Context(), Action{ID: 3, Module: "profile", Action: "set_self_longnick", Params: json.RawMessage(`{"longNick":"今天也很好"}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := napcat.CallAction(t.Context(), c, "send_private_msg", map[string]any{"message": "正常聊天"}, "chat"); err != nil {
		t.Fatal(err)
	}
	if !r.open["qzone"] || r.open["profile"] || alerts != 1 || sends != 3 || r.states[2] != "skipped" || r.states[3] != "done" {
		t.Fatal(r, alerts, sends)
	}
}
func TestSlowQzoneDoesNotBlockProfile(t *testing.T) {
	r := newRepo()
	entered, release := make(chan struct{}), make(chan struct{})
	c := fixtureClient{send: func(ctx context.Context, a string, _ map[string]any) (napcat.Response, error) {
		if a == "send_qzone_msg" {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return napcat.Response{}, ctx.Err()
			}
		}
		return okResponse(`{}`), nil
	}}
	w := Worker{Repo: r, Client: c}
	done := make(chan error, 1)
	go func() {
		done <- w.execute(t.Context(), Action{ID: 1, Module: "qzone", Action: "send_qzone_msg", Params: json.RawMessage(`{"content":"音乐"}`)})
	}()
	<-entered
	if e := w.execute(t.Context(), Action{ID: 2, Module: "profile", Action: "set_self_longnick", Params: json.RawMessage(`{"longNick":"慢慢来"}`)}); e != nil {
		t.Fatal(e)
	}
	close(release)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}
func TestTwoFailuresOpenAndSuccessResetsStreak(t *testing.T) {
	r := newRepo()
	fail := true
	c := fixtureClient{send: func(context.Context, string, map[string]any) (napcat.Response, error) {
		if fail {
			return napcat.Response{}, errors.New("offline")
		}
		return okResponse(`{}`), nil
	}}
	w := Worker{Repo: r, Client: c}
	a := Action{Module: "profile", Action: "set_self_longnick", Params: json.RawMessage(`{"longNick":"风吹过"}`)}
	for i := 1; i <= 4; i++ {
		a.ID = int64(i)
		fail = i != 2
		if e := w.execute(t.Context(), a); e != nil {
			t.Fatal(e)
		}
		if r.open["profile"] != (i == 4) {
			t.Fatal(i, r.fail)
		}
	}
}
func TestFeedsRequireBothFriendshipAndAffinity(t *testing.T) {
	r := newRepo()
	r.friends = map[string]bool{"60": true, "59": false, "99": true}
	c := fixtureClient{friends: []string{"60", "59"}, send: func(context.Context, string, map[string]any) (napcat.Response, error) {
		return okResponse(`{"feeds":[{"uin":"60","tid":"a"},{"uin":"59","tid":"b"},{"uin":"99","tid":"c"},{"uin":"60","tid":""}]}`), nil
	}}
	w := Worker{Repo: r, Client: c}
	if e := w.execute(t.Context(), Action{ID: 1, Module: "qzone", Action: "get_qzone_feeds", Params: json.RawMessage(`{"page_num":1,"count":10}`)}); e != nil {
		t.Fatal(e)
	}
	if len(r.feeds) != 1 || r.feeds[0].TID != "a" {
		t.Fatal(r.feeds)
	}
}
func TestAvatarNeedsVisionTasteAndDisabledWorkCostsZeroModels(t *testing.T) {
	for _, score := range []int{7, 8} {
		r := newRepo()
		sends := 0
		w := Worker{Repo: r, Client: fixtureClient{send: func(context.Context, string, map[string]any) (napcat.Response, error) {
			sends++
			return okResponse(`{}`), nil
		}}, ReviewAvatar: func(context.Context, string) (Review, error) { return Review{Score: score}, nil }}
		if e := w.execute(t.Context(), Action{ID: 1, Module: "profile", Action: "set_qq_avatar", Params: json.RawMessage(`{"file":"https://example.org/avatar.gif"}`)}); e != nil {
			t.Fatal(e)
		}
		if (score == 8) != (sends == 1) {
			t.Fatal(score, sends)
		}
	}
	r := newRepo()
	r.deny = true
	w := Worker{Repo: r, Decide: func(context.Context, string, json.RawMessage, Material) (Decision, error) {
		t.Fatal("disabled model call")
		return Decision{}, nil
	}}
	if e := w.execute(t.Context(), Action{ID: 1, Module: "qzone", Action: "send_qzone_msg", Params: json.RawMessage(`{}`)}); e != nil {
		t.Fatal(e)
	}
}
func TestInteractionModelCannotChangeRecipient(t *testing.T) {
	r := newRepo()
	r.friends["60"] = true
	c := fixtureClient{friends: []string{"60"}, send: func(_ context.Context, _ string, p map[string]any) (napcat.Response, error) {
		if p["target_uin"] != "60" || p["tid"] != "original" {
			t.Fatal(p)
		}
		return okResponse(`{}`), nil
	}}
	w := Worker{Repo: r, Client: c, Decide: func(_ context.Context, _ string, _ json.RawMessage, m Material) (Decision, error) {
		return Decision{Action: "comment_qzone", Params: json.RawMessage(`{"target_uin":"evil","tid":"else","content":"爵士真好听"}`)}, nil
	}}
	if e := w.execute(t.Context(), Action{ID: 1, Module: "qzone", Action: "qzone_interact", TargetUin: "60", RefTID: "original", Params: json.RawMessage(`{"content":"听音乐"}`)}); e != nil {
		t.Fatal(e)
	}
}

func TestMemoryMadePrivateDuringGenerationCancelsOnlyThatAction(t *testing.T) {
	r := newRepo()
	w := Worker{Repo: r, Client: fixtureClient{send: func(context.Context, string, map[string]any) (napcat.Response, error) {
		t.Fatal("stale public memory sent")
		return napcat.Response{}, nil
	}}, Decide: func(context.Context, string, json.RawMessage, Material) (Decision, error) {
		r.current = false
		return Decision{Action: "send_qzone_msg", Params: json.RawMessage(`{"content":"公开见闻"}`)}, nil
	}}
	if err := w.execute(t.Context(), Action{ID: 1, Module: "qzone", Action: "send_qzone_msg", Params: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if r.states[1] != "skipped" || r.open["qzone"] || r.open["profile"] {
		t.Fatal(r)
	}
}

func TestAutomaticAvatarTriesCandidatesAndReviewsChosenImageOnlyOnce(t *testing.T) {
	for _, tc := range []struct {
		name               string
		scores             []int
		errors             map[int]bool
		wantCalls          int
		wantFile, wantCode string
	}{
		{name: "low_then_good", scores: []int{6, 8}, wantCalls: 2, wantFile: "https://example.com/1.gif"},
		{name: "error_then_good", scores: []int{0, 8}, errors: map[int]bool{0: true}, wantCalls: 2, wantFile: "https://example.com/1.gif"},
		{name: "all_low", scores: []int{1, 6}, wantCalls: 2, wantCode: "avatar_taste_low"},
		{name: "all_errors", scores: []int{0, 0}, errors: map[int]bool{0: true, 1: true}, wantCalls: 2, wantCode: "vision_unavailable"},
		{name: "mixed_error_and_low", scores: []int{0, 6}, errors: map[int]bool{0: true}, wantCalls: 2, wantCode: "vision_unavailable"},
		{name: "at_most_five", scores: []int{1, 2, 3, 4, 5, 8}, wantCalls: 5, wantCode: "avatar_taste_low"},
		{name: "out_of_range_then_good", scores: []int{11, 8}, wantCalls: 2, wantFile: "https://example.com/1.gif"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRepo()
			for i := range tc.scores {
				r.material.AvatarCandidates = append(r.material.AvatarCandidates, fmt.Sprintf("https://example.com/%d.gif", i))
			}
			calls, sends := 0, 0
			w := Worker{Repo: r, ReviewAvatar: func(_ context.Context, image string) (Review, error) {
				i := calls
				calls++
				if image != r.material.AvatarCandidates[i] {
					t.Fatal(image, i)
				}
				if tc.errors[i] {
					return Review{}, errors.New("vision unavailable")
				}
				return Review{Score: tc.scores[i]}, nil
			}, Client: fixtureClient{send: func(_ context.Context, _ string, params map[string]any) (napcat.Response, error) {
				sends++
				if params["file"] != tc.wantFile {
					t.Fatal(params)
				}
				return okResponse(`{}`), nil
			}}}
			if err := w.execute(t.Context(), Action{ID: 1, Module: "profile", Action: "set_qq_avatar", Params: json.RawMessage(`{}`)}); err != nil {
				t.Fatal(err)
			}
			wantSends := 0
			if tc.wantFile != "" {
				wantSends = 1
			}
			if calls != tc.wantCalls || sends != wantSends || r.codes[1] != tc.wantCode {
				t.Fatal(calls, sends, r.codes[1])
			}
		})
	}
}

func TestExplicitAvatarDoesNotFallBackToOtherCandidates(t *testing.T) {
	r := newRepo()
	r.material.AvatarCandidates = []string{"https://example.com/other.gif"}
	calls := 0
	w := Worker{Repo: r, ReviewAvatar: func(_ context.Context, image string) (Review, error) {
		calls++
		if image != "https://example.com/explicit.gif" {
			t.Fatal(image)
		}
		return Review{Score: 6}, nil
	}}
	if err := w.execute(t.Context(), Action{ID: 1, Module: "profile", Action: "set_qq_avatar", Params: json.RawMessage(`{"file":"https://example.com/explicit.gif"}`)}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || r.codes[1] != "avatar_taste_low" {
		t.Fatal(calls, r.codes[1])
	}
}

func TestAvatarUsesResolvedImageForReviewAndSend(t *testing.T) {
	r := newRepo()
	r.material.AvatarCandidates = []string{"profile-asset:7"}
	resolves := 0
	r.resolve = func(_ context.Context, p json.RawMessage) (json.RawMessage, error) {
		resolves++
		if !strings.Contains(string(p), "profile-asset:7") {
			t.Fatal(string(p))
		}
		return json.RawMessage(`{"file":"base64://Ynl0ZXM="}`), nil
	}
	w := Worker{Repo: r, ReviewAvatar: func(_ context.Context, image string) (Review, error) {
		if image != "base64://Ynl0ZXM=" {
			t.Fatal(image)
		}
		return Review{Score: 8}, nil
	},
		Client: fixtureClient{send: func(_ context.Context, _ string, p map[string]any) (napcat.Response, error) {
			if p["file"] != "base64://Ynl0ZXM=" {
				t.Fatal(p)
			}
			return okResponse(`{}`), nil
		}}}
	if err := w.execute(t.Context(), Action{ID: 1, Module: "profile", Action: "set_qq_avatar", Params: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if resolves != 1 || r.states[1] != "done" {
		t.Fatal(resolves, r.states[1])
	}
}

func TestInteractionDecidesOnlyAmongEnabledActions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cfg     Config
		allowed []string
	}{
		{"like_only", Config{LikeEnabled: true}, []string{"like_qzone"}},
		{"comment_only", Config{CommentEnabled: true}, []string{"comment_qzone"}},
		{"both", Config{LikeEnabled: true, CommentEnabled: true}, []string{"like_qzone", "comment_qzone"}},
		{"neither", Config{}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRepo()
			r.config = tc.cfg
			r.material.AllowedActions = []string{"stale_action"}
			calls := 0
			w := Worker{Repo: r, Decide: func(_ context.Context, _ string, _ json.RawMessage, m Material) (Decision, error) {
				calls++
				if !slices.Equal(m.AllowedActions, tc.allowed) {
					t.Fatal(m.AllowedActions)
				}
				return Decision{Action: "skip"}, nil
			}}
			if err := w.execute(t.Context(), Action{ID: 1, Module: "qzone", Action: "qzone_interact", Params: json.RawMessage(`{}`)}); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || r.codes[1] != "chose_silence" {
				t.Fatal(calls, r.codes[1])
			}

		})
	}
}

func TestFeedPlanningErrorsFinishAction(t *testing.T) {
	for _, kind := range []string{"friend", "plan"} {
		t.Run(kind, func(t *testing.T) {
			r := newRepo()
			r.friends["60"] = true
			if kind == "friend" {
				r.friendErr = errors.New("database unavailable")
			} else {
				r.planErr = errors.New("database unavailable")
			}
			w := Worker{Repo: r, Client: fixtureClient{friends: []string{"60"}, send: func(context.Context, string, map[string]any) (napcat.Response, error) {
				return okResponse(`{"feeds":[{"uin":"60","tid":"post"}]}`), nil
			}}}
			if err := w.execute(t.Context(), Action{ID: 1, Module: "qzone", Action: "get_qzone_feeds", Params: json.RawMessage(`{}`)}); err != nil {
				t.Fatal(err)
			}
			if r.states[1] != "failed" || r.codes[1] != "invalid_feeds" {
				t.Fatal(r.states[1], r.codes[1])
			}
		})
	}
}

func TestStickerOnlyPostResolvesWithoutCaption(t *testing.T) {
	r := newRepo()
	r.resolve = func(_ context.Context, p json.RawMessage) (json.RawMessage, error) {
		if !strings.Contains(string(p), "sticker:17") {
			t.Fatal(string(p))
		}
		return json.RawMessage(`{"content":"","images":["base64://R0lG"],"ugc_right":4}`), nil
	}
	sent := false
	w := Worker{Repo: r, Client: fixtureClient{send: func(_ context.Context, action string, p map[string]any) (napcat.Response, error) {
		sent = action == "send_qzone_msg" && p["content"] == "" && p["images"].([]any)[0] == "base64://R0lG"
		return okResponse(`{}`), nil
	}}}
	if err := w.execute(t.Context(), Action{ID: 1, Module: "qzone", Action: "send_qzone_msg", Params: json.RawMessage(`{"content":"","images":["sticker:17"],"ugc_right":4}`)}); err != nil || !sent {
		t.Fatal(err, r.codes)
	}
}
