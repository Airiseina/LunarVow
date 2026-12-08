package qqruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
)

func TestForwardFallbackAndSafeDiagnostics(t *testing.T) {
	for _, retcode := range []int{100, 200, 1200, 1400, 1404, 1405, 10002, 10003} {
		calls, prepared := 0, 0
		var logs bytes.Buffer
		send := func(_ context.Context, op string, p map[string]any, echo string) (napcat.Response, bool, error) {
			calls++
			if calls == 1 {
				return napcat.Response{Status: "failed", Retcode: &retcode}, true, nil
			}
			if op != "send_group_msg" || echo != "delivery-1:text" || p["group_id"] == nil {
				t.Fatal(op, echo, p)
			}
			zero := 0
			return napcat.Response{Status: "ok", Retcode: &zero, Data: json.RawMessage(`{"message_id":123}`)}, true, nil
		}
		r := deliverForward(t.Context(), send, slog.New(slog.NewJSONHandler(&logs, nil)), "delivery-1", qq.PushRecipient{Kind: "group", TargetID: "20001"}, "send_group_forward_msg", nil, "private-body", false, func(context.Context) error { prepared++; return nil })
		if r.State != "confirmed" || r.Receipt != "123" || !r.FallbackUsed || calls != 2 || prepared != 1 {
			t.Fatal(retcode, r, calls, prepared)
		}
		for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
			var entry map[string]any
			if json.Unmarshal([]byte(line), &entry) != nil {
				t.Fatal(line)
			}
			for _, key := range []string{"delivery", "kind", "target", "operation", "retcode", "state", "code", "fallback_used"} {
				if _, ok := entry[key]; !ok {
					t.Fatal("missing log field", key, line)
				}
			}
		}
		if strings.Contains(logs.String(), "private-body") {
			t.Fatal("payload leaked to diagnostics")
		}
	}
}

func TestUncertainForwardNeverImmediatelyFallsBack(t *testing.T) {
	for _, tc := range []struct {
		name      string
		response  napcat.Response
		attempted bool
		err       error
		state     string
	}{
		{"timeout", napcat.Response{}, true, errors.New("secret-api-key"), "unknown"},
		{"offline", napcat.Response{}, false, errors.New("secret-api-key"), "not_sent"},
		{"missing-receipt", napcat.Response{Status: "ok", Retcode: new(int), Data: json.RawMessage(`{}`)}, true, nil, "unknown"},
		{"forward-receipt", napcat.Response{Status: "ok", Retcode: new(int), Data: json.RawMessage(`{"res_id":"resource-id"}`)}, true, nil, "confirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			var logs bytes.Buffer
			send := func(context.Context, string, map[string]any, string) (napcat.Response, bool, error) {
				calls++
				return tc.response, tc.attempted, tc.err
			}
			r := deliverForward(t.Context(), send, slog.New(slog.NewJSONHandler(&logs, nil)), "id", qq.PushRecipient{Kind: "dm", TargetID: "10001"}, "send_private_forward_msg", nil, "secret-body", false, nil)
			if calls != 1 || r.State != tc.state || r.FallbackUsed {
				t.Fatal(r, calls)
			}
			if strings.Contains(logs.String(), "secret-") {
				t.Fatal("raw error or body leaked")
			}
		})
	}
	retcode := 100
	calls := 0
	send := func(context.Context, string, map[string]any, string) (napcat.Response, bool, error) {
		calls++
		return napcat.Response{Status: "failed", Retcode: &retcode}, true, nil
	}
	r := deliverForward(t.Context(), send, nil, "id", qq.PushRecipient{Kind: "dm", TargetID: "10001"}, "send_private_forward_msg", nil, "text", false, func(context.Context) error { return errors.New("save failed") })
	if calls != 1 || r.Code != "fallback_state_unavailable" {
		t.Fatal("sent fallback without its fence", r, calls)
	}
}

type pushTestClient struct {
	calls, friendCalls int
	friendErr          error
}

func (c *pushTestClient) Send(context.Context, string, map[string]any, string) (napcat.Response, bool, error) {
	c.calls++
	return napcat.Response{Status: "ok", Retcode: new(int), Data: json.RawMessage(`{"res_id":"push-id"}`)}, true, nil
}
func (c *pushTestClient) FriendIDs(context.Context) ([]string, error) {
	c.friendCalls++
	return []string{"20001"}, c.friendErr
}

func TestForwardPushChecksTargetsBeforeSending(t *testing.T) {
	for _, tc := range []struct {
		name, kind, target string
		allow              bool
		friendErr          error
		code               string
		friends            int
	}{
		{"admin", "dm", "10001", true, nil, "receipt", 0},
		{"friend", "dm", "20001", true, nil, "receipt", 1},
		{"group", "group", "30001", true, nil, "receipt", 0},
		{"blocked", "dm", "20001", false, nil, "target_unavailable", 1},
		{"friend-list-error", "dm", "20001", true, errors.New("offline"), "friendship_unverified", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &pushTestClient{friendErr: tc.friendErr}
			checks := 0
			p := ForwardPush{Client: client, Account: "90001", AdminID: "10001", CheckTarget: func(ctx context.Context, kind, target string, friends []string) (bool, error) {
				checks++
				if _, ok := ctx.Deadline(); !ok || kind != tc.kind || target != tc.target {
					t.Fatal("lost target or timeout")
				}
				if tc.friends == 1 && len(friends) != 1 {
					t.Fatal("friend list lost")
				}
				return tc.allow, nil
			}}
			r := p.Forward(t.Context(), qq.ForwardRequest{Kind: tc.kind, TargetID: tc.target, Nodes: []qq.ForwardNode{{Text: "插件通知"}}})
			if r.Code != tc.code || client.friendCalls != tc.friends {
				t.Fatal(r, client)
			}
			if tc.code == "receipt" {
				if client.calls != 1 || checks != 1 || r.Receipt != "push-id" {
					t.Fatal(r, client, checks)
				}
			} else if client.calls != 0 {
				t.Fatal("blocked target sent")
			}
		})
	}
}

func TestForwardImageDownloadRejectionRetriesTextOnlyForward(t *testing.T) {
	op, params, err := qq.ForwardParams("90001", qq.ForwardRequest{
		Kind:         "dm",
		TargetID:     "10001",
		FallbackText: "fallback-text",
		Nodes: []qq.ForwardNode{
			{Name: "LunarVow", Text: "概览"},
			{Name: "LunarVow", Text: "新闻卡片1", Images: []string{"https://cdn.example/a.jpg"}},
			{Name: "LunarVow", Text: "新闻卡片2", Images: []string{"https://cdn.example/b.jpg"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	send := func(_ context.Context, gotOp string, p map[string]any, echo string) (napcat.Response, bool, error) {
		calls++
		if gotOp != "send_private_forward_msg" {
			t.Fatalf("expected forward retry, got %s", gotOp)
		}
		if calls == 1 {
			code := 1200
			return napcat.Response{Status: "failed", Retcode: &code, Message: "发送伪造合并转发消息失败: Error: 下载文件失败: Too Many Requests"}, true, nil
		}
		if echo != "push-img:noimg" {
			t.Fatalf("unexpected retry echo: %s", echo)
		}
		raw, _ := json.Marshal(p["messages"])
		if strings.Contains(string(raw), "https://cdn.example/") || !strings.Contains(string(raw), "新闻卡片1") || !strings.Contains(string(raw), "新闻卡片2") {
			t.Fatalf("expected remote images stripped while keeping all text nodes: %s", string(raw))
		}
		zero := 0
		return napcat.Response{Status: "ok", Retcode: &zero, Data: json.RawMessage(`{"message_id":456}`)}, true, nil
	}
	r := deliverForward(t.Context(), send, nil, "push-img", qq.PushRecipient{Kind: "dm", TargetID: "10001"}, op, params, "fallback-text", false, nil)
	if calls != 2 || r.State != "confirmed" || r.FallbackUsed || r.Receipt != "456" {
		t.Fatal(calls, r)
	}
}
