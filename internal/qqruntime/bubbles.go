package qqruntime

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

type bubblePart struct {
	message any
	media   bool
}
type sendCommand func(context.Context, string, map[string]any, string) (napcat.Response, bool, error)

func parseActionEcho(echo string) (id string, part, ok bool) {
	if !strings.HasPrefix(echo, "action:") {
		return "", false, false
	}
	echo = strings.TrimSuffix(echo, ":link")
	id, suffix, part := strings.Cut(strings.TrimPrefix(echo, "action:"), ":part-")
	if !validUUID(id) {
		return "", false, false
	}
	if part {
		n, err := strconv.Atoi(suffix)
		if err != nil || n < 1 || strconv.Itoa(n) != suffix {
			return "", false, false
		}
	}
	return id, part, true
}

func deliveryParts(d *store.QQDelivery, params map[string]any, media any, replyIDs ...string) (parts []bubblePart) {
	defer func() {
		if len(replyIDs) == 0 || replyIDs[0] == "" || len(parts) == 0 {
			return
		}
		var segments []any
		switch v := parts[0].message.(type) {
		case []any:
			segments = v
		case []qq.Segment:
			for _, seg := range v {
				segments = append(segments, seg)
			}
		default:
			return
		}
		if len(segments) > 0 {
			switch first := segments[0].(type) {
			case qq.Segment:
				if first.Type == "reply" {
					return
				}
			case map[string]any:
				if first["type"] == "reply" {
					return
				}
			}
		}
		parts[0].message = append([]any{qq.Segment{Type: "reply", Data: map[string]string{"id": replyIDs[0]}}}, segments...)
	}()
	hasAt := false
	if segments, ok := params["message"].([]any); ok {
		for _, segment := range segments {
			if v, ok := segment.(map[string]any); ok && v["type"] == "at" {
				hasAt = true
			}
		}
	}
	if d.TaskKind != "" || hasAt || d.ScheduleKind == "reminder" {
		message := params["message"]
		if segments, ok := message.([]any); ok && media != nil {
			message = append(append([]any(nil), segments...), media)
		}
		return []bubblePart{{message: message, media: media != nil}}
	}
	for _, text := range qq.SplitBubbles(d.Text) {
		parts = append(parts, bubblePart{message: []any{qq.Segment{Type: "text", Data: map[string]string{"text": text}}}})
	}
	if media != nil {
		parts = append(parts, bubblePart{message: []any{media}, media: true})
	}
	return parts
}

// The burst has one ledger outcome. A confirmed earlier bubble is sufficient to
// finish it, even when a later bubble fails, so recovery never replays that text.
func sendDeliveryBubbles(ctx context.Context, d *store.QQDelivery, params map[string]any, media any, send sendCommand, wait func(context.Context, time.Duration) bool, markMedia func(bool) error, log *slog.Logger, replyIDs ...string) (state, code, receipt string, receipts []string) {
	if video, ok := params["qq_video"].(map[string]any); ok {
		return sendVideoShare(ctx, d, params, video, send, log)
	}
	parts := deliveryParts(d, params, media, replyIDs...)
	state, code = "not_sent", "empty_reply"
	confirmed := ""
	partial := func() (string, string, string, []string) {
		log.WarnContext(ctx, "部分气泡已送达，结束本轮发送", "action_id", d.ActionID, "code", code)
		return "confirmed", "partial_delivery", confirmed, receipts
	}
	for i, part := range parts {
		if i > 0 {
			delay := time.Duration(500+rand.IntN(901)) * time.Millisecond
			if part.media {
				delay = time.Duration(400+rand.IntN(401)) * time.Millisecond
			}
			if !wait(ctx, delay) {
				state, code = "not_sent", "not_submitted"
				if confirmed != "" {
					return partial()
				}
				return state, code, "", receipts
			}
		}
		if part.media && markMedia != nil {
			if err := markMedia(true); err != nil {
				state, code = "not_sent", "media_state_unavailable"
				if confirmed != "" {
					return partial()
				}
				return state, code, "", receipts
			}
		}
		echo := "action:" + d.ActionID
		if i < len(parts)-1 {
			echo += ":part-" + strconv.Itoa(i+1)
		}
		payload := maps.Clone(params)
		payload["message"] = part.message
		response, attempted, err := send(ctx, d.Operation, payload, echo)
		switch {
		case err == nil:
			state, code, receipt = response.Outcome()
		case attempted:
			state, code, receipt = "unknown", "receipt_not_observed", ""
		default:
			state, code, receipt = "not_sent", "not_submitted", ""
		}
		if state == "confirmed" {
			confirmed = receipt
			receipts = append(receipts, receipt)
			continue
		}
		// An uncertain pure-image send can still receive a late confirmation.
		// Keep its media flag for that receipt; a partial text burst instead
		// finishes against the already confirmed text and excludes the image.
		if part.media && markMedia != nil && (state == "not_sent" || confirmed != "") {
			if err := markMedia(false); err != nil {
				log.WarnContext(ctx, "未确认表情的发送状态保存失败", "action_id", d.ActionID)
			}
		}
		if confirmed != "" {
			return partial()
		}
		return state, code, receipt, receipts
	}
	return state, code, receipt, receipts
}

// The Ark is generated at delivery time. Never replay a user-supplied JSON segment.
func sendVideoShare(ctx context.Context, d *store.QQDelivery, params, video map[string]any, send sendCommand, log *slog.Logger) (string, string, string, []string) {
	payload := maps.Clone(params)
	delete(payload, "qq_video")
	echo := "action:" + d.ActionID
	if pic, _ := video["picUrl"].(string); pic == "" || pic == qq.DefaultBilibiliIcon {
		video = maps.Clone(video)
		video["picUrl"] = videoCovers.resolve(ctx, video)
	}
	started := time.Now()
	warn := func(stage, code string, resp napcat.Response) {
		fields := []any{"action_id", d.ActionID, "stage", stage, "duration_ms", time.Since(started).Milliseconds(), "status", resp.Status, "code", code, "fallback", "link"}
		if resp.Retcode != nil {
			fields = append(fields, "retcode", *resp.Retcode)
		}
		log.WarnContext(ctx, "视频卡片发送失败，改发链接", fields...)
	}
	build, cancel := context.WithTimeout(ctx, 8*time.Second)
	response, _, err := send(build, "get_mini_app_ark", video, "")
	cancel()
	ark := videoArk(response)
	card := err == nil && ark != ""
	if !card {
		code := "invalid_ark"
		if err != nil {
			code = "ark_request_failed"
		} else if !response.OK() {
			_, code, _ = response.Outcome()
		}
		warn("build_ark", code, response)
	}
	for {
		attemptEcho := echo
		if card {
			// A rejected card is intermediate. Only the fallback may settle as not_sent.
			attemptEcho += ":part-1"
			payload["message"] = []qq.Segment{{Type: "json", Data: map[string]string{"data": ark}}}
		} else {
			payload["message"] = params["message"]
		}
		started = time.Now()
		result, attempted, err := send(ctx, d.Operation, payload, attemptEcho)
		if err != nil {
			if attempted {
				return "unknown", "receipt_not_observed", "", nil
			}
			return "not_sent", "not_submitted", "", nil
		}
		state, code, id := result.Outcome()
		if card && code == "platform_rejected" {
			warn("send_card", code, result)
			card = false
			continue
		}
		if state == "confirmed" {
			return state, code, id, []string{id}
		}
		return state, code, id, nil
	}
}

func videoArk(response napcat.Response) string {
	if !response.OK() {
		return ""
	}
	// NapCat 4.18.42 returns RawToSend under data. Some versions wrap
	// the serialized card in data.ark instead.
	var body struct{ Data json.RawMessage }
	if json.Unmarshal(response.Data, &body) != nil {
		return ""
	}
	var card struct {
		App string
		Ark json.RawMessage
	}
	if json.Unmarshal(body.Data, &card) != nil {
		return ""
	}
	if card.App != "" {
		return string(body.Data)
	}
	var wrapped string
	if json.Unmarshal(card.Ark, &wrapped) == nil {
		card.Ark = json.RawMessage(wrapped)
	}
	var nested struct{ App string }
	if json.Unmarshal(card.Ark, &nested) != nil || nested.App == "" {
		return ""
	}
	return string(card.Ark)
}
