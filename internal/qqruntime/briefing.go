package qqruntime

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"lunarvow/internal/store"
	"lunarvow/internal/worker/briefing"
)

// This independent outbox is drained by sendLoop. It never calls chat Finish,
// recordInteraction, proactive receipt accounting or RSI sampling.
func (r Runtime) briefingSendLoop(ctx context.Context, s *store.QQStore) {
	for ctx.Err() == nil {
		if r.Client.Ready() {
			r.sendBriefing(ctx, s)
		}
		if !pause(ctx, 250*time.Millisecond) {
			return
		}
	}
}
func (r Runtime) sendBriefing(ctx context.Context, s *store.QQStore) {
	db, stop := context.WithTimeout(ctx, 2*time.Second)
	d, err := s.ClaimBriefingDelivery(db)
	stop()
	if err != nil {
		r.Log.Warn("简报投递领取失败")
		return
	}
	if d == nil {
		return
	}
	state, code, receipt := "not_sent", "target_unavailable", ""
	send, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var friends []string
	if d.Recipient.Kind == "dm" && d.Recipient.TargetID != s.AdminID {
		friends, err = r.Client.FriendIDs(send)
	}
	allowed := false
	if err == nil {
		allowed, err = s.BriefingTargetAllowed(send, d.Recipient, r.Policy, friends)
	}
	if err != nil {
		code = "target_check_failed"
	} else if allowed && d.Attempts <= 2 {
		var params map[string]any
		decoder := json.NewDecoder(strings.NewReader(string(d.Payload)))
		decoder.UseNumber()
		if decoder.Decode(&params) == nil {
			response, attempted, e := r.Client.Send(send, d.Operation, params, "briefing:"+strconv.FormatInt(d.ID, 10)+":"+strconv.Itoa(d.Attempts))
			// Only an explicit unsupported-action/parameter rejection falls back.
			// Network failures never cause an immediate second text broadcast.
			if e == nil && response.Retcode != nil && !response.OK() && briefing.ProtocolRejected(*response.Retcode) && !d.FallbackUsed {
				db, done := context.WithTimeout(send, 2*time.Second)
				saveErr := s.UseBriefingFallback(db, d)
				done()
				if saveErr == nil {
					r.Log.Info("合并转发不受支持，简报降级为文本", "delivery", d.ID)
					op, p := briefing.TextParams(d.Recipient, d.FallbackText)
					response, attempted, e = r.Client.Send(send, op, p, "briefing-text:"+strconv.FormatInt(d.ID, 10))
				} else {
					e = saveErr
					attempted = false
				}
			}
			if e == nil {
				state, code, receipt = response.Outcome()
			} else if attempted {
				state, code = "unknown", "receipt_not_observed"
			} else {
				code = "not_submitted"
			}
		} else {
			code = "invalid_payload"
		}
	} else if d.Attempts > 2 {
		code = "retry_exhausted"
	}
	db, stop = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer stop()
	if err = s.FinishBriefingDelivery(db, d, state, code, receipt); err != nil {
		r.Log.Warn("简报投递回执保存失败", "delivery", d.ID)
	}
}
