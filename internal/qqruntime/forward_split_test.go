package qqruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
	"lunarvow/internal/storage"
)

func TestForwardBinaryRetryPreservesImagesAndOrder(t *testing.T) {
	nodes := []qq.ForwardNode{{Text: "one", Images: []string{"http://images/1.gif"}}, {Text: "two"}, {Text: "three", Images: []string{"http://images/3.png"}}, {Text: "four"}}
	op, p, err := qq.ForwardParams("10001", qq.ForwardRequest{Kind: "dm", TargetID: "20001", Nodes: nodes})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	var sent []string
	send := func(_ context.Context, op string, p map[string]any, _ string) (napcat.Response, bool, error) {
		calls++
		if op != "send_private_forward_msg" {
			t.Fatal("premature text fallback", op)
		}
		raw, _ := json.Marshal(p["messages"])
		var batch []json.RawMessage
		_ = json.Unmarshal(raw, &batch)
		if len(batch) > 1 {
			code := 1200
			return napcat.Response{Status: "failed", Retcode: &code}, true, nil
		}
		sent = append(sent, string(batch[0]))
		return napcat.Response{Status: "ok", Retcode: new(int), Data: json.RawMessage(`{"message_id":1}`)}, true, nil
	}
	r := deliverForward(t.Context(), send, nil, "id", qq.PushRecipient{Kind: "dm", TargetID: "20001"}, op, p, "all news", false, nil)
	if calls != 7 || r.State != "confirmed" || r.FallbackUsed || len(sent) != 4 {
		t.Fatal(r, calls)
	}
	for i, want := range []string{"one", "two", "three", "four"} {
		if !strings.Contains(sent[i], want) {
			t.Fatal("order lost", sent)
		}
	}
	if !strings.Contains(sent[0], "1.gif") || !strings.Contains(sent[2], "3.png") {
		t.Fatal("images lost", sent)
	}
}
func TestForwardSplitsBeforeSendingAndReportsPartial(t *testing.T) {
	nodes := []qq.ForwardNode{{Text: strings.Repeat("一", 2000)}, {Text: strings.Repeat("二", 2000)}}
	op, p, _ := qq.ForwardParams("10001", qq.ForwardRequest{Kind: "group", TargetID: "20001", Nodes: nodes})
	calls := 0
	send := func(_ context.Context, op string, p map[string]any, _ string) (napcat.Response, bool, error) {
		calls++
		raw, _ := json.Marshal(p["messages"])
		var batch []json.RawMessage
		_ = json.Unmarshal(raw, &batch)
		if len(batch) != 1 {
			t.Fatal("oversize card", len(batch))
		}
		if calls == 2 {
			return napcat.Response{}, true, context.DeadlineExceeded
		}
		return napcat.Response{Status: "ok", Retcode: new(int), Data: json.RawMessage(`{"res_id":"ok"}`)}, true, nil
	}
	r := deliverForward(t.Context(), send, nil, "id", qq.PushRecipient{Kind: "group", TargetID: "20001"}, op, p, "summary", false, nil)
	if calls != 2 || r.State != "partial" || r.FallbackUsed {
		t.Fatal(r, calls)
	}
}

func TestNestedPartialForwardCannotBecomeRetryableNotSent(t *testing.T) {
	r := combineForwards([]qq.ForwardResult{{State: "partial", Code: "partial_delivery", Receipt: "first"}, {State: "not_sent", Code: "not_submitted"}})
	if r.State != "partial" || r.Receipt != "first" {
		t.Fatal("lost already sent nodes", r)
	}
}
func TestForwardSingletonFallbackOnlyUsesItsOwnText(t *testing.T) {
	op, p, _ := qq.ForwardParams("10001", qq.ForwardRequest{Kind: "dm", TargetID: "20001", Nodes: []qq.ForwardNode{{Text: "first"}, {Text: "second"}}})
	prepared := 0
	var texts []string
	send := func(_ context.Context, op string, p map[string]any, _ string) (napcat.Response, bool, error) {
		if strings.Contains(op, "forward") {
			code := 1200
			return napcat.Response{Status: "failed", Retcode: &code}, true, nil
		}
		raw, _ := json.Marshal(p)
		texts = append(texts, string(raw))
		return napcat.Response{Status: "ok", Retcode: new(int), Data: json.RawMessage(`{"message_id":1}`)}, true, nil
	}
	r := deliverForward(t.Context(), send, nil, "id", qq.PushRecipient{Kind: "dm", TargetID: "20001"}, op, p, "whole edition", false, func(context.Context) error { prepared++; return nil })
	if r.State != "confirmed" || !r.FallbackUsed || prepared != 1 || len(texts) != 2 || !strings.Contains(texts[0], "first") || strings.Contains(texts[0], "second") || !strings.Contains(texts[1], "second") {
		t.Fatal(r, prepared, texts)
	}
}
func TestPluginImagesUseSeparateStorageWithoutChangingInput(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Method != "PUT" {
			t.Error(r.Method)
		}
		w.WriteHeader(201)
	}))
	defer server.Close()
	original := []qq.ForwardNode{{Text: "gif", Images: []string{"base64://R0lGODlh", "http://images/a.gif"}}}
	p := ForwardPush{Blobs: storage.SeaweedFSBlobStore{FilerURL: server.URL, Prefix: "/stickers", NapCatBase: "http://seaweedfs:8888"}}
	nodes, err := p.Prepare(t.Context(), original)
	if err != nil || len(paths) != 1 || !strings.HasPrefix(paths[0], "/buckets/lunarvow/plugins/") || !strings.HasPrefix(nodes[0].Images[0], "http://seaweedfs:8888/") || !strings.HasPrefix(original[0].Images[0], "base64://") {
		t.Fatal(err, paths, nodes)
	}
	nodes, err = (ForwardPush{}).Prepare(t.Context(), original)
	if err != nil || nodes[0].Images[0] != original[0].Images[0] {
		t.Fatal("base64 fallback changed", err)
	}
}
