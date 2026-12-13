package qqruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
)

// Inspect emits sanitized JSON lines for a dedicated test account for two minutes.
// It neither downloads files nor sends messages.
func Inspect(ctx context.Context, c *napcat.Client, p qq.Policy, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var mu sync.Mutex
	encoder := json.NewEncoder(out)
	var outputErr error
	emit := func(v any) {
		mu.Lock()
		defer mu.Unlock()
		if outputErr == nil {
			outputErr = encoder.Encode(v)
			if outputErr != nil {
				cancel()
			}
		}
	}
	infoDone := make(chan struct{})
	verified := false
	go func() {
		defer close(infoDone)
		for !c.Ready() {
			if !pause(ctx, 100*time.Millisecond) {
				return
			}
		}
		verified = true
		version, err := c.ReadInfo(ctx, "get_version_info")
		if ctx.Err() != nil {
			return
		}
		v := map[string]string{}
		if err == nil && version.OK() {
			var data map[string]json.RawMessage
			if json.Unmarshal(version.Data, &data) == nil {
				for _, key := range []string{"app_name", "app_version", "protocol_version"} {
					var s string
					if json.Unmarshal(data[key], &s) == nil && len(s) <= 80 && strings.IndexFunc(s, func(r rune) bool {
						return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._- ", r))
					}) < 0 {
						v[key] = s
					}
				}
			}
		}
		image, err := c.ReadInfo(ctx, "can_send_image")
		if ctx.Err() != nil {
			return
		}
		var capability struct {
			Yes bool `json:"yes"`
		}
		advertised := err == nil && image.OK() && json.Unmarshal(image.Data, &capability) == nil && capability.Yes
		emit(map[string]any{"kind": "capability_advertisement", "version": v, "image_advertised": advertised, "send_verified": false})
	}()
	c.Run(ctx, func(_ context.Context, raw json.RawMessage) error {
		m, reason := p.Normalize(raw)
		if reason != "" || m.Observed {
			return nil
		}
		parts := make([]qq.Segment, 0, len(m.Segments))
		for _, s := range m.Segments {
			clean := qq.Segment{Type: s.Type, Data: map[string]string{}}
			switch s.Type {
			case "text", "at", "reply", "image", "face", "mface":
			default:
				clean.Type = "unsupported"
			}
			for k := range s.Data {
				clean.Data[k] = "<redacted>"
			}
			if s.Type == "face" {
				var id qq.ID
				if id.UnmarshalJSON([]byte(strconv.Quote(s.Data["id"]))) == nil && id.Positive() {
					clean.Data["id"] = string(id)
				}
			}
			parts = append(parts, clean)
		}
		emit(map[string]any{"kind": "message_shape", "thread_kind": m.Kind, "segments": parts, "send_verified": false})
		return nil
	}, func(context.Context, bool) error { return nil })
	<-infoDone
	emit(map[string]any{"kind": "inspection_end", "account_verified": verified, "send_verified": false})
	mu.Lock()
	defer mu.Unlock()
	if outputErr == nil && !verified {
		return errors.New("QQ inspection never verified the account")
	}
	return outputErr
}
