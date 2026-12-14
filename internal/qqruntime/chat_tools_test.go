package qqruntime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"lunarvow/internal/napcat"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/qq"
	"lunarvow/internal/redline"
	"lunarvow/internal/store"
)

type toolLedger struct {
	local                      []qq.Segment
	allowed, muted             bool
	state, text, receipt, code string
}

func (l *toolLedger) FindQuotedMessageSegments(context.Context, string, string) ([]qq.Segment, bool, error) {
	return l.local, len(l.local) > 0, nil
}
func (l *toolLedger) ReplyAllowed(context.Context, string, string, string, string, redline.Level) (bool, error) {
	return l.allowed, nil
}
func (l *toolLedger) GroupMuted(context.Context, string) (bool, error) { return l.muted, nil }
func (l *toolLedger) CompleteChatToolJob(_ context.Context, _ int64, state, text, receipt, code string) error {
	l.state, l.text, l.receipt, l.code = state, text, receipt, code
	return nil
}

type toolRepo struct {
	pluginhost.PlatformRepository
	p store.ExternalPlugin
}

func (r toolRepo) Plugin(context.Context, string) (store.ExternalPlugin, error) { return r.p, nil }

type toolImageTransport func(*http.Request) (*http.Response, error)

func (f toolImageTransport) RoundTrip(q *http.Request) (*http.Response, error) { return f(q) }

func toolOneBot(t *testing.T, quoted []qq.Segment) (*napcat.Client, *atomic.Int32, *[]qq.Segment, *sync.Mutex) {
	t.Helper()
	gets := &atomic.Int32{}
	var sent []qq.Segment
	mu := &sync.Mutex{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			var q struct {
				Action, Echo string
				Params       map[string]json.RawMessage
			}
			if wsjson.Read(r.Context(), c, &q) != nil {
				return
			}
			var data any
			switch q.Action {
			case "get_login_info":
				data = map[string]any{"user_id": 10001}
			case "get_status":
				data = map[string]any{"online": true}
			case "get_msg":
				gets.Add(1)
				data = map[string]any{"message": quoted}
			case "send_group_msg", "send_private_msg":
				mu.Lock()
				_ = json.Unmarshal(q.Params["message"], &sent)
				mu.Unlock()
				data = map[string]any{"message_id": 1234}
			}
			if wsjson.Write(r.Context(), c, map[string]any{"status": "ok", "retcode": 0, "echo": q.Echo, "data": data}) != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	c := napcat.New("ws"+strings.TrimPrefix(srv.URL, "http"), "", "10001", time.Second, nil)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx, func(context.Context, json.RawMessage) error { return nil }, func(context.Context, bool) error { return nil })
	}()
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(3 * time.Second)
	for !c.Ready() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !c.Ready() {
		t.Fatal("OneBot not ready")
	}
	return c, gets, &sent, mu
}

func TestChatToolImageExecutionAndIsolation(t *testing.T) {
	img := qq.Segment{Type: "image", Data: map[string]string{"url": "https://gchat.qpic.cn/image"}}
	forward := qq.Segment{Type: "forward", Data: map[string]string{}}
	for _, tc := range []struct {
		name                    string
		segments, local, remote []qq.Segment
		quote                   string
		size                    int
		wantCode                string
		wantCalls, wantGets     int
		muted, denied           bool
	}{
		{name: "missing", wantCode: "missing_image"},
		{name: "forward", quote: "88", remote: []qq.Segment{forward}, wantCode: "forward_unsupported", wantGets: 1},
		{name: "quoted-get-msg", quote: "88", remote: []qq.Segment{img}, size: 5 << 20, wantCalls: 1, wantGets: 1},
		{name: "quoted-local", quote: "88", local: []qq.Segment{img}, size: 20, wantCalls: 1},
		{name: "attached-first", segments: []qq.Segment{img}, quote: "88", size: 20, wantCalls: 1},
		{name: "oversize", segments: []qq.Segment{img}, size: (5 << 20) + 1, wantCode: "image_unavailable"},
		{name: "muted-at-send", segments: []qq.Segment{img}, size: 20, wantCalls: 1, muted: true, wantCode: "reply_disallowed"},
		{name: "banned-at-send", denied: true, wantCode: "reply_disallowed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, gets, sent, mu := toolOneBot(t, tc.remote)
			calls := atomic.Int32{}
			plugin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				calls.Add(1)
				var in pluginhost.ChatToolRequest
				if err := json.NewDecoder(q.Body).Decode(&in); err != nil {
					t.Error(err)
				}
				raw, err := base64.StdEncoding.DecodeString(in.ImageBase64)
				if err != nil || len(raw) != tc.size || len(raw) > 5<<20 || in.ImageMIME == "" || in.CommandID != "42" || in.Text != "args" {
					t.Error("bad tool request", len(raw), err)
				}
				_, _ = w.Write([]byte(`{"reply_text":"识别完成","quote_origin":true}`))
			}))
			defer plugin.Close()
			repo := toolRepo{p: store.ExternalPlugin{Enabled: true, GrantedCapabilities: []string{"chat_tool"}, ExternalManifest: store.ExternalManifest{PluginID: "demo", Mode: "http", EndpointURL: plugin.URL, ChatTriggers: []store.PluginChatTrigger{{ID: "identify"}}}}}
			r := Runtime{Client: client, Policy: qq.NewPolicy("10001", nil), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), ExternalPlugins: &pluginhost.ExternalService{Open: func(context.Context) (pluginhost.ExternalRepository, error) { return repo, nil }}}
			ledger := &toolLedger{local: tc.local, allowed: !tc.denied, muted: tc.muted}
			images := &http.Client{Transport: toolImageTransport(func(q *http.Request) (*http.Response, error) {
				if q.URL.Host != "gchat.qpic.cn" {
					t.Error("unsafe image host")
				}
				return &http.Response{StatusCode: 200, ContentLength: int64(tc.size), Header: http.Header{"Content-Type": []string{"image/jpeg"}}, Body: io.NopCloser(bytes.NewReader(bytes.Repeat([]byte{0xff}, tc.size)))}, nil
			})}
			// Chat is nil: this path must work with no model configured or called.
			r.executeChatTool(t.Context(), ledger, store.ChatToolJob{ID: 42, PluginID: "demo", TriggerID: "identify", ChatKind: "group", GroupID: "30001", ActorID: "20001", PlatformMessageID: "99", ReplyToMessageID: tc.quote, Text: "args", RequireImage: true, Segments: tc.segments}, images)
			if calls.Load() != int32(tc.wantCalls) || gets.Load() != int32(tc.wantGets) || ledger.code != tc.wantCode {
				t.Fatal("calls/gets/code", calls.Load(), gets.Load(), ledger.code)
			}
			mu.Lock()
			defer mu.Unlock()
			if tc.denied || tc.muted {
				if len(*sent) > 0 {
					t.Fatal("disallowed send")
				}
				return
			}
			if len(*sent) != 2 || (*sent)[0].Type != "reply" || (*sent)[0].Data["id"] != "99" || ledger.receipt != "1234" {
				t.Fatal(*sent, ledger)
			}
			if tc.wantCode == "missing_image" && ledger.text != "请引用或附带一张图片再发送指令" {
				t.Fatal(ledger.text)
			}
			if tc.wantCode == "forward_unsupported" && ledger.text != "暂不支持直接识别合并转发消息，请单独转发或引用单张图片" {
				t.Fatal(ledger.text)
			}
		})
	}
}

func TestChatToolImagePreferenceAndWake(t *testing.T) {
	ref, ok := chatToolImage([]qq.Segment{{Type: "mface", Data: map[string]string{"url": "https://gchat.qpic.cn/sticker"}}, {Type: "image", Data: map[string]string{"url": "https://gchat.qpic.cn/photo"}}})
	if !ok || ref.Data["url"] != "https://gchat.qpic.cn/photo" {
		t.Fatal(ref)
	}
	if _, ok = chatToolImage([]qq.Segment{{Type: "image", Data: map[string]string{"url": "http://localhost/private"}}}); ok {
		t.Fatal("unsafe image")
	}
	s := NewBackgroundSignals()
	for range 10 {
		s.WakeChatTools()
	}
	if len(s.ChatTools) != 1 {
		t.Fatal("wake must coalesce")
	}
}

func TestChatToolTextResponseAndFailure(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		wantCode   string
	}{
		{"text", `{"reply_text":" 第一行\n` + strings.Repeat("鸡", 1600) + ` ","quote_origin":false}`, 200, ""},
		{"error", `{"error":"token=private-stack-trace"}`, 200, "tool_unavailable"},
		{"http-error", `{"error":"private-stack-trace"}`, 500, "tool_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _, sent, mu := toolOneBot(t, nil)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			repo := toolRepo{p: store.ExternalPlugin{Enabled: true, GrantedCapabilities: []string{"chat_tool"}, ExternalManifest: store.ExternalManifest{PluginID: "demo", Mode: "http", EndpointURL: server.URL, ChatTriggers: []store.PluginChatTrigger{{ID: "test"}}}}}
			r := Runtime{Client: client, Policy: qq.NewPolicy("10001", nil), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), ExternalPlugins: &pluginhost.ExternalService{Open: func(context.Context) (pluginhost.ExternalRepository, error) { return repo, nil }}}
			ledger := &toolLedger{allowed: true}
			r.executeChatTool(t.Context(), ledger, store.ChatToolJob{ID: 1, PluginID: "demo", TriggerID: "test", ChatKind: "dm", ActorID: "20001", PlatformMessageID: "99"}, nil)
			if ledger.code != tc.wantCode || strings.Contains(ledger.text, "private-stack-trace") {
				t.Fatal(ledger)
			}
			mu.Lock()
			defer mu.Unlock()
			if tc.wantCode == "" {
				if len([]rune(ledger.text)) != 1500 || !strings.Contains(ledger.text, "\n") || len(*sent) != 1 {
					t.Fatal("text formatting/cap/quote", ledger.text, len(*sent))
				}
			} else if len(*sent) != 2 || (*sent)[0].Type != "reply" {
				t.Fatal("local error must quote", *sent)
			}
		})
	}
}
