package profile

import (
	"context"
	"encoding/json"
	"lunarvow/internal/napcat"
	"testing"
)

func TestProfileRecordsOnlySelectedCandidateAfterSuccessfulPost(t *testing.T) {
	for _, tc := range []struct {
		selected int64
		action   string
		want     int64
	}{{7, "send_qzone_msg", 7}, {99, "send_qzone_msg", 0}, {0, "send_qzone_msg", 0}, {7, "skip", 0}} {
		r := newRepo()
		r.material.Feeds = []FeedMaterial{{ID: 7, Summary: "公开见闻"}}
		w := Worker{Repo: r, Decide: func(context.Context, string, json.RawMessage, Material) (Decision, error) {
			return Decision{Action: tc.action, FeedID: tc.selected, Params: json.RawMessage(`{"content":"细节挺有趣","ugc_right":4}`)}, nil
		}, Client: fixtureClient{send: func(context.Context, string, map[string]any) (napcat.Response, error) { return okResponse(`{}`), nil }}}
		if e := w.execute(t.Context(), Action{ID: 1, Module: "qzone", Action: "send_qzone_msg", Params: json.RawMessage(`{}`)}); e != nil {
			t.Fatal(e)
		}
		if got := r.finished[1]; got.FeedID != tc.want {
			t.Fatal(tc, got)
		}
	}
}
