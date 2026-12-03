package qqruntime

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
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
	result := qq.ForwardResult{State: "not_sent", Code: "target_unavailable", FallbackUsed: d.FallbackUsed}
	send, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var friends []string
	if d.Recipient.Kind == "dm" && d.Recipient.TargetID != s.AdminID {
		check, stop := context.WithTimeout(send, 3*time.Second)
		friends, err = r.Client.FriendIDs(check)
		stop()
	}
	allowed := false
	if err == nil {
		check, stop := context.WithTimeout(send, 2*time.Second)
		allowed, err = s.BriefingTargetAllowed(check, d.Recipient, r.Policy, friends)
		stop()
	}
	id := "briefing:" + strconv.FormatInt(d.ID, 10) + ":" + strconv.Itoa(d.Attempts)
	sent := false
	if err != nil {
		result.Code = "target_check_failed"
	} else if allowed && d.Attempts <= 2 {
		var params map[string]any
		decoder := json.NewDecoder(strings.NewReader(string(d.Payload)))
		decoder.UseNumber()
		if decoder.Decode(&params) == nil {
			sent = true
			result = deliverForward(send, r.Client.Send, r.Log, id, d.Recipient, d.Operation, params, d.FallbackText, d.FallbackUsed, func(c context.Context) error {
				db, done := context.WithTimeout(c, 2*time.Second)
				defer done()
				return s.UseBriefingFallback(db, d)
			})
		} else {
			result.Code = "invalid_payload"
		}
	} else if d.Attempts > 2 {
		result.Code = "retry_exhausted"
	}
	if !sent {
		logForward(ctx, r.Log, id, d.Recipient, d.Operation, napcat.Response{}, result)
	}
	db, stop = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer stop()
	if err = s.FinishBriefingDelivery(db, d, result.State, result.Code, result.Receipt); err != nil {
		r.Log.WarnContext(ctx, "简报投递回执保存失败", "delivery", d.ID, "kind", d.Recipient.Kind, "target", d.Recipient.TargetID, "operation", d.Operation, "retcode", nil, "state", result.State, "code", result.Code, "fallback_used", result.FallbackUsed, "reason", "数据库回执未保存")
	}
}
