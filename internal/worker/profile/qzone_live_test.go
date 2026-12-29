package profile

import (
	"context"
	"encoding/json"
	"lunarvow/internal/napcat"
	"strings"
	"testing"
)

func TestQzoneGlobalMissFallsBackWithoutOpeningCircuit(t *testing.T) {
	r := newRepo()
	r.familiar = []string{"not-friend", "60", "61"}
	r.friends["60"] = true
	r.friends["61"] = true
	calls := 0
	w := Worker{Repo: r, Client: fixtureClient{friends: []string{"60", "61"}, send: func(_ context.Context, a string, p map[string]any) (napcat.Response, error) {
		if a == "get_qzone_feeds" {
			return okResponse(`{"feeds":[]}`), nil
		}
		if a != "get_qzone_msg_list" || p["pos"] != float64(0) || p["num"] != float64(5) {
			t.Fatal(a, p)
		}
		calls++
		if p["target_uin"] == "60" {
			code := 1200 // Ordinary per-friend failure, without a risk signal.
			return napcat.Response{Status: "failed", Retcode: &code}, nil
		}
		return okResponse(`{"data":{"msglist":[{"cellid":"real-tid","text":"通关了","abstime":"1800000000"}]}}`), nil
	}}}
	if e := w.execute(t.Context(), Action{ID: 1, Module: "qzone", Action: "get_qzone_feeds", Params: json.RawMessage(`{}`)}); e != nil || r.states[1] != "done" || calls != 2 || r.open["qzone"] || len(r.feeds) != 1 {
		t.Fatal(e, r.states, calls, r.open, r.feeds)
	}
	if r.feeds[0].TID != "real-tid" || r.feeds[0].Uin != "61" || !strings.Contains(r.finished[1].Summary, "补拉 2 位好友 1 条") {
		t.Fatal(r.feeds, r.finished)
	}
}

func TestQzoneFriendFetchRiskStopsAndTripsOnlyQzone(t *testing.T) {
	for _, tc := range []struct {
		code          int
		wording, want string
	}{
		{429, "", "napcat_risk_429"},
		{403, "", "napcat_risk_403"},
		{1200, "操作频繁", "napcat_risk_1200"},
	} {
		r := newRepo()
		r.familiar = []string{"60", "61"}
		calls, alerts := 0, 0
		w := Worker{Repo: r, Client: fixtureClient{friends: r.familiar, send: func(_ context.Context, action string, _ map[string]any) (napcat.Response, error) {
			if action == "get_qzone_feeds" {
				return okResponse(`{"feeds":[]}`), nil
			}
			if action != "get_qzone_msg_list" {
				t.Fatal(action)
			}
			calls++
			return napcat.Response{Status: "failed", Retcode: &tc.code, Wording: tc.wording}, nil
		}}, Notify: func(context.Context, string) error { alerts++; return nil }}
		err := w.execute(t.Context(), Action{ID: 1, Module: "qzone", Action: "get_qzone_feeds", Params: json.RawMessage(`{}`)})
		if err != nil || calls != 1 || alerts != 1 || r.states[1] != "failed" || r.codes[1] != tc.want || !r.open["qzone"] || r.open["profile"] {
			t.Fatal(err, calls, alerts, r.states, r.codes, r.open)
		}
	}
}

func TestPrivatePostDraftAndRecipientsStayOutOfDecision(t *testing.T) {
	r := newRepo()
	w := Worker{Repo: r, Decide: func(_ context.Context, action string, params json.RawMessage, _ Material) (Decision, error) {
		if strings.Contains(string(params), "DRAFT") || strings.Contains(string(params), "61234") {
			t.Fatal("restricted draft or recipients entered the model request")
		}
		return Decision{Action: action, Params: json.RawMessage(`{"content":"新文案","ugc_right":1}`)}, nil
	}, Client: fixtureClient{send: func(_ context.Context, _ string, p map[string]any) (napcat.Response, error) {
		if p["ugc_right"] != float64(16) || p["target_uins"].([]any)[0] != "61234" || p["content"] != "新文案" {
			t.Fatal("caller visibility or generated text lost")
		}
		return okResponse(`{}`), nil
	}}}
	a := Action{ID: 1, Module: "qzone", Mode: "ai", Action: "send_qzone_msg", Params: json.RawMessage(`{"content":"DRAFT","ugc_right":16,"target_uins":["61234"]}`)}
	if err := w.execute(t.Context(), a); err != nil || r.states[1] != "done" {
		t.Fatal(err, r.states)
	}
}

func TestAILikeWithoutParamsStillBindsActualPost(t *testing.T) {
	for _, action := range []string{"qzone_interact", "like_qzone"} {
		for _, params := range []json.RawMessage{nil, json.RawMessage(`null`)} {
			r := newRepo()
			r.friends["60"] = true
			r.feeds = []napcat.QzoneFeed{{Uin: "60", TID: "actual-tid", Abstime: 1800000000}}
			sent := false
			w := Worker{Repo: r, Client: fixtureClient{friends: []string{"60"}, send: func(_ context.Context, a string, p map[string]any) (napcat.Response, error) {
				sent = true
				if a != "like_qzone" || p["tid"] != "actual-tid" || p["target_uin"] != "60" || p["abstime"] != float64(1800000000) {
					t.Fatal(a, p)
				}
				return okResponse(`{}`), nil
			}}, Decide: func(context.Context, string, json.RawMessage, Material) (Decision, error) {
				return Decision{Action: "like_qzone", Params: params}, nil
			}}
			if e := w.execute(t.Context(), Action{ID: 1, Module: "qzone", Action: action, Origin: "admin", Mode: "ai", Params: json.RawMessage(`{}`)}); e != nil || !sent {
				t.Fatal(e, r.codes)
			}
		}
	}
}
func TestAITestMsglistFallbackOnlyRecordsSeen(t *testing.T) {
	r := newRepo()
	r.friends["60"] = true
	r.familiar = []string{"60"}
	w := Worker{Repo: r, Client: fixtureClient{friends: []string{"60"}, send: func(_ context.Context, a string, p map[string]any) (napcat.Response, error) {
		switch a {
		case "get_qzone_feeds":
			return okResponse(`[]`), nil
		case "get_qzone_msg_list":
			return okResponse(`{"msglist":[{"cellid":"bound","abstime":1800000000}]}`), nil
		case "like_qzone":
			if p["tid"] != "bound" {
				t.Fatal(p)
			}
			return okResponse(`{}`), nil
		}
		t.Fatal(a)
		return napcat.Response{}, nil
	}}, Decide: func(context.Context, string, json.RawMessage, Material) (Decision, error) {
		return Decision{Action: "like_qzone"}, nil
	}}
	if e := w.execute(t.Context(), Action{ID: 1, Module: "qzone", Action: "like_qzone", Mode: "ai", Origin: "admin", Params: json.RawMessage(`{}`)}); e != nil || r.states[1] != "done" || len(r.recorded) != 1 || len(r.immediate) != 0 {
		t.Fatal(e, r.states, r.recorded, r.immediate)
	}
}
