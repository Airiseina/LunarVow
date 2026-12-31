package qqruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

func TestBubbleDeliveryShapesAndEchoes(t *testing.T) {
	for _, tc := range []struct {
		name, text, task string
		media            bool
		count            int
	}{
		{"text", "第一条。\n第二条。", "", false, 2}, {"text-and-sticker", "第一条。\n第二条。", "", true, 3}, {"pure-sticker", "", "", true, 1}, {"command", "列表\n1. 第一项\n2. 第二项", "command", false, 1}, {"task", "查询\n结果", "result", false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &store.QQDelivery{ActionID: "01234567-0123-0123-0123-012345678901", Text: tc.text, TaskKind: tc.task, Operation: "send_group_msg"}
			params := map[string]any{"group_id": "123", "message": []any{map[string]any{"type": "text", "data": map[string]string{"text": tc.text}}}}
			var media any
			if tc.media {
				media = map[string]any{"type": "face", "data": map[string]string{"id": "1"}}
			}
			calls, pauses := 0, 0
			send := func(_ context.Context, operation string, p map[string]any, echo string) (napcat.Response, bool, error) {
				calls++
				if operation != d.Operation || p["group_id"] != "123" {
					t.Fatal("destination changed")
				}
				main := "action:" + d.ActionID
				if calls == tc.count {
					if echo != main {
						t.Fatal("last part lost main echo", echo)
					}
				}
				id, part, ok := parseActionEcho(echo)
				if !ok || id != d.ActionID || part != (calls < tc.count) {
					t.Fatal("echo lost its action or part identity", echo)
				}
				raw, _ := json.Marshal(p["message"])
				var segments []struct {
					Type string
					Data map[string]string
				}
				_ = json.Unmarshal(raw, &segments)
				if len(segments) != 1 {
					t.Fatal("mixed text and media", string(raw))
				}
				if tc.media && calls == tc.count {
					if segments[0].Type != "face" {
						t.Fatal("sticker not separate", string(raw))
					}
				} else if segments[0].Type != "text" {
					t.Fatal("missing text", string(raw))
				}
				if tc.task != "" && segments[0].Data["text"] != tc.text {
					t.Fatal("task was split")
				}
				if tc.task == "" && segments[0].Type == "text" && strings.HasSuffix(segments[0].Data["text"], "。") {
					t.Fatal("short written period remains")
				}
				zero := 0
				return napcat.Response{Status: "ok", Retcode: &zero, Data: json.RawMessage(`{"message_id":` + strconv.Itoa(12345+calls) + `}`)}, true, nil
			}
			wait := func(_ context.Context, delay time.Duration) bool {
				pauses++
				min, max := 500*time.Millisecond, 1400*time.Millisecond
				if tc.media && pauses == tc.count-1 {
					min, max = 400*time.Millisecond, 800*time.Millisecond
				}
				if delay < min || delay > max {
					t.Fatal("bad typing delay", delay)
				}
				return true
			}
			state, _, receipt, receipts := sendDeliveryBubbles(t.Context(), d, params, media, send, wait, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if state != "confirmed" || receipt != strconv.Itoa(12345+tc.count) || calls != tc.count || pauses != tc.count-1 || len(receipts) != tc.count {
				t.Fatal(state, receipt, calls, pauses)
			}
			for i, id := range receipts {
				if id != strconv.Itoa(12346+i) {
					t.Fatal("confirmed bubble overwritten", receipts)
				}
			}
		})
	}
}

func TestActionEchoParserRejectsMalformedParts(t *testing.T) {
	const id = "01234567-0123-0123-0123-012345678901"
	for _, echo := range []string{"action:" + id + ":part-0", "action:" + id + ":part--1", "action:" + id + ":part-01", "action:" + id + ":part-1:extra", "action:" + id + ":oops", "other:" + id} {
		if _, _, ok := parseActionEcho(echo); ok {
			t.Fatal("invalid echo accepted", echo)
		}
	}
}

func TestPartialBubbleDeliveryNeverRequestsReplay(t *testing.T) {
	for _, mode := range []string{"not-submitted", "unknown", "rejected", "pause-cancelled", "media-mark-failed"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			d := &store.QQDelivery{ActionID: "test", Text: "第一条\n第二条"}
			var media any
			if mode == "media-mark-failed" {
				d.Text = "第一条"
				media = map[string]string{"type": "face"}
			}
			send := func(context.Context, string, map[string]any, string) (napcat.Response, bool, error) {
				calls++
				if calls == 1 {
					zero := 0
					return napcat.Response{Status: "ok", Retcode: &zero, Data: json.RawMessage(`{"message_id":123}`)}, true, nil
				}
				if mode == "rejected" {
					n := 1
					return napcat.Response{Status: "failed", Retcode: &n}, true, nil
				}
				return napcat.Response{}, mode == "unknown", errors.New("offline")
			}
			wait := func(context.Context, time.Duration) bool { return mode != "pause-cancelled" }
			mark := func(bool) error {
				if mode == "media-mark-failed" {
					return errors.New("db timeout")
				}
				return nil
			}
			state, code, receipt, receipts := sendDeliveryBubbles(t.Context(), d, map[string]any{}, media, send, wait, mark, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if state != "confirmed" || code != "partial_delivery" || receipt != "123" || len(receipts) != 1 {
				t.Fatal("confirmed text could replay", state, code, receipt)
			}
		})
	}
}

func TestUncertainStickerRetainsLateReceiptAccounting(t *testing.T) {
	for _, pure := range []bool{true, false} {
		d := &store.QQDelivery{ActionID: "test"}
		if !pure {
			d.Text = "先说一句"
		}
		calls := 0
		send := func(context.Context, string, map[string]any, string) (napcat.Response, bool, error) {
			calls++
			if !pure && calls == 1 {
				zero := 0
				return napcat.Response{Status: "ok", Retcode: &zero, Data: json.RawMessage(`{"message_id":123}`)}, true, nil
			}
			return napcat.Response{}, true, errors.New("receipt timeout")
		}
		var attached []bool
		mark := func(v bool) error { attached = append(attached, v); return nil }
		wait := func(context.Context, time.Duration) bool { return true }
		state, _, _, _ := sendDeliveryBubbles(t.Context(), d, map[string]any{}, map[string]string{"type": "face"}, send, wait, mark, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if pure {
			if state != "unknown" || len(attached) != 1 || !attached[0] {
				t.Fatal("late pure-sticker receipt lost its media", state, attached)
			}
		} else if state != "confirmed" || len(attached) != 2 || attached[1] {
			t.Fatal("partial text confirmation counted an uncertain image", state, attached)
		}
	}
}

func TestReminderAtSurvivesBubbleSplitting(t *testing.T) {
	dm := deliveryParts(&store.QQDelivery{ScheduleKind: "reminder", Text: "起床啦\n七点了"}, map[string]any{"message": []any{map[string]any{"type": "text", "data": map[string]string{"text": "起床啦\n七点了"}}}}, nil)
	if len(dm) != 1 {
		t.Fatal("DM reminder split")
	}
	d := &store.QQDelivery{Text: "起床啦\n七点了"}
	params := map[string]any{"message": []any{map[string]any{"type": "at", "data": map[string]string{"qq": "12345"}}, map[string]any{"type": "text", "data": map[string]string{"text": d.Text}}}}
	parts := deliveryParts(d, params, nil)
	if len(parts) != 1 {
		t.Fatal("reminder must keep one structured message", parts)
	}
	raw, _ := json.Marshal(parts[0].message)
	if !strings.Contains(string(raw), "12345") || !strings.Contains(string(raw), `"type":"at"`) {
		t.Fatal(string(raw))
	}
}

func TestVideoShareDelivery(t *testing.T) {
	old := videoCovers
	videoCovers = nil // Any lookup would panic. The supplied thumbnail must pass through.
	defer func() { videoCovers = old }()

	v := qq.VideoShare{Title: "视频", PicURL: "https://img.example/cover.jpg", Note: "看看", URL: "https://www.bilibili.com/video/BV1234567890?p=2"}
	d := &store.QQDelivery{ActionID: "01234567-0123-0123-0123-012345678901", Operation: "send_private_msg", Text: v.Text()}
	_, params := qq.TextReply(qq.Message{Kind: "dm", Actor: "123"}, v.Text())
	params["qq_video"] = v.ArkParams()
	for _, tc := range []struct{ name, messages, state string }{
		{"native", "json", "confirmed"}, {"wrapped", "json", "confirmed"}, {"invalid", "text", "confirmed"}, {"rejected", "jsontext", "confirmed"}, {"timeout", "json", "unknown"}, {"async", "json", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var messages string
			zero, failed := 0, 1
			send := func(ctx context.Context, op string, p map[string]any, echo string) (napcat.Response, bool, error) {
				if op == "get_mini_app_ark" {
					if echo != "" || p["jumpUrl"] != "pages/video/video?bvid=BV1234567890&p=2" || p["webUrl"] != v.URL || p["type"] != "bili" || p["picUrl"] != v.PicURL {
						t.Fatal(p)
					}
					data := `{"data":{"app":"com.tencent.miniapp_01","meta":{}}}`
					if tc.name == "wrapped" {
						data = `{"data":{"ark":"{\"app\":\"com.tencent.miniapp_01\"}"}}`
					}
					if tc.name == "invalid" {
						data = `{"data":{}}`
					}
					return napcat.Response{Status: "ok", Retcode: &zero, Data: json.RawMessage(data)}, true, nil
				}
				if id, part, ok := parseActionEcho(echo); !ok || part != (p["message"].([]qq.Segment)[0].Type == "json") || id != d.ActionID || p["qq_video"] != nil || op != d.Operation {
					t.Fatal(echo, p)
				}
				segs := p["message"].([]qq.Segment)
				if len(segs) != 1 {
					t.Fatal(segs)
				}
				seg := segs[0]
				messages += seg.Type
				if seg.Type == "json" {
					if !strings.Contains(seg.Data["data"], "com.tencent.miniapp_01") {
						t.Fatal(seg)
					}
					switch tc.name {
					case "rejected":
						return napcat.Response{Status: "failed", Retcode: &failed}, true, nil
					case "timeout":
						return napcat.Response{}, true, context.DeadlineExceeded
					case "async":
						return napcat.Response{Status: "async"}, true, nil
					}
				} else if seg.Data["text"] != v.Text() {
					t.Fatal(seg)
				}
				return napcat.Response{Status: "ok", Retcode: &zero, Data: json.RawMessage(`{"message_id":123}`)}, true, nil
			}
			state, _, _, ids := sendDeliveryBubbles(t.Context(), d, params, nil, send, nil, nil, slog.Default(), "123")
			if state != tc.state || messages != tc.messages || (state == "confirmed") != (len(ids) == 1) {
				t.Fatal(state, messages, ids)
			}
		})
	}
}
