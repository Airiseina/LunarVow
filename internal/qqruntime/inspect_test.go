package qqruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"lunarvow/internal/diagnostics"
	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
)

type inspectionOutput struct {
	mu   sync.Mutex
	data strings.Builder
}

func (b *inspectionOutput) Write(raw []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.Write(raw)
}
func (b *inspectionOutput) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.data.String() }
func TestInspectRedactsValuesAndDoesNotGrantCapabilities(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			var req struct{ Action, Echo string }
			if wsjson.Read(r.Context(), c, &req) != nil {
				return
			}
			var data any
			switch req.Action {
			case "get_login_info":
				data = map[string]any{"user_id": 10001}
			case "get_status":
				data = map[string]any{"online": true}
			case "get_version_info":
				data = map[string]any{"app_name": "NapCat", "app_version": "test", "protocol_version": "v11"}
			case "can_send_image":
				data = map[string]any{"yes": true}
			default:
				t.Error("inspector called non-read API", req.Action)
				return
			}
			if wsjson.Write(r.Context(), c, map[string]any{"echo": req.Echo, "status": "ok", "retcode": 0, "data": data}) != nil {
				return
			}
			if req.Action == "can_send_image" {
				sample := map[string]any{"post_type": "message", "self_id": 10001, "user_id": 20001, "message_id": -1, "message_type": "private", "sub_type": "friend", "time": 1794144000, "message": []qq.Segment{{Type: "text", Data: map[string]string{"text": "PRIVATE_BODY"}}, {Type: "reply", Data: map[string]string{"id": "-9999"}}, {Type: "image", Data: map[string]string{"file": "FILE_SECRET", "url": "https://example.invalid/?token=URL_SECRET"}}, {Type: "mface", Data: map[string]string{"key": "MALL_SECRET"}}}}
				if wsjson.Write(r.Context(), c, sample) != nil {
					return
				}
			}
		}
	}))
	defer server.Close()
	client := diagnostics.NewClient()
	defer client.CloseIdleConnections()
	c := napcat.New("ws"+strings.TrimPrefix(server.URL, "http"), "test-token", "10001", time.Second, client)
	out := &inspectionOutput{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Inspect(ctx, c, qq.NewPolicy("10001", nil), out) }()
	end := time.Now().Add(5 * time.Second)
	for time.Now().Before(end) {
		report := out.String()
		if strings.Contains(report, "message_shape") && strings.Contains(report, "capability_advertisement") {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	report := out.String()
	for _, secret := range []string{"PRIVATE_BODY", "FILE_SECRET", "URL_SECRET", "MALL_SECRET", "-9999", "20001", "10001"} {
		if strings.Contains(report, secret) {
			t.Fatal("inspection leaked", secret)
		}
	}
	if !strings.Contains(report, `"image_advertised":true`) || !strings.Contains(report, `"send_verified":false`) || !strings.Contains(report, "message_shape") {
		t.Fatal("missing inspection evidence", report)
	}
	for _, line := range strings.Split(strings.TrimSpace(report), "\n") {
		if !json.Valid([]byte(line)) {
			t.Fatal("invalid JSONL")
		}
	}
}
