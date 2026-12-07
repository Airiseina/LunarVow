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
			code := 403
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
