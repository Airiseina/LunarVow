package qqruntime

import (
	"context"
	"crypto/rand"
	"log/slog"
	"strings"
	"time"

	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
	"lunarvow/internal/worker/briefing"
)

type forwardClient interface {
	Send(context.Context, string, map[string]any, string) (napcat.Response, bool, error)
	FriendIDs(context.Context) ([]string, error)
}

type ForwardPush struct {
	Client           forwardClient
	Account, AdminID string
	CheckTarget      func(context.Context, string, string, []string) (bool, error)
	Log              *slog.Logger
}

// Forward is an authenticated control-plane send. It only reads target policy:
// no chat turn, outbox action, affinity, proactive state or RSI sample is created.
func (p ForwardPush) Forward(ctx context.Context, r qq.ForwardRequest) qq.ForwardResult {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := r.Validate(); err != nil {
		return qq.ForwardResult{State: "not_sent", Code: "invalid_payload"}
	}
	if p.Client == nil || p.CheckTarget == nil {
		return qq.ForwardResult{State: "not_sent", Code: "qq_unavailable"}
	}
	var friends []string
	var err error
	if r.Kind == "dm" && r.TargetID != p.AdminID {
		check, stop := context.WithTimeout(ctx, 3*time.Second)
		friends, err = p.Client.FriendIDs(check)
		stop()
	}
	if err != nil {
		return qq.ForwardResult{State: "not_sent", Code: "friendship_unverified"}
	}
	check, stop := context.WithTimeout(ctx, 2*time.Second)
	allowed, err := p.CheckTarget(check, r.Kind, r.TargetID, friends)
	stop()
	if err != nil {
		return qq.ForwardResult{State: "not_sent", Code: "target_check_failed"}
	}
	if !allowed {
		return qq.ForwardResult{State: "not_sent", Code: "target_unavailable"}
	}
	op, params, err := qq.ForwardParams(p.Account, r)
	if err != nil {
		return qq.ForwardResult{State: "not_sent", Code: "invalid_configuration"}
	}
	id := "push:" + rand.Text()
	return deliverForward(ctx, p.Client.Send, p.Log, id, briefing.Recipient{Kind: r.Kind, TargetID: r.TargetID}, op, params, r.FallbackText, false, nil)
}

// Only explicit protocol rejection triggers fallback. An uncertain submitted
// forward is returned as unknown, never followed by a duplicate text push.
func deliverForward(ctx context.Context, send sendCommand, log *slog.Logger, id string, target briefing.Recipient, operation string, params map[string]any, fallback string, used bool, prepareFallback func(context.Context) error) qq.ForwardResult {
	response, attempted, err := send(ctx, operation, params, id)
	result := forwardOutcome(response, attempted, err)
	result.FallbackUsed = used
	logForward(ctx, log, id, target, operation, response, result)
	if err == nil && response.Retcode != nil && !response.OK() && briefing.ProtocolRejected(*response.Retcode) && strings.Contains(operation, "forward_msg") && fallback != "" && !used {
		if prepareFallback != nil {
			if err := prepareFallback(ctx); err != nil {
				result = qq.ForwardResult{State: "not_sent", Code: "fallback_state_unavailable"}
				logForward(ctx, log, id, target, operation, napcat.Response{}, result)
				return result
			}
		}
		op, p := briefing.TextParams(target, fallback)
		response, attempted, err = send(ctx, op, p, id+":text")
		result = forwardOutcome(response, attempted, err)
		result.FallbackUsed = true
		logForward(ctx, log, id, target, op, response, result)
	}
	return result
}

func forwardOutcome(response napcat.Response, attempted bool, err error) qq.ForwardResult {
	if err == nil {
		state, code, receipt := response.Outcome()
		return qq.ForwardResult{State: state, Code: code, Receipt: receipt}
	}
	if attempted {
		return qq.ForwardResult{State: "unknown", Code: "receipt_not_observed"}
	}
	return qq.ForwardResult{State: "not_sent", Code: "not_submitted"}
}

func logForward(ctx context.Context, log *slog.Logger, id string, target briefing.Recipient, operation string, response napcat.Response, result qq.ForwardResult) {
	if log == nil {
		return
	}
	var retcode any
	if response.Retcode != nil {
		retcode = *response.Retcode
	}
	fields := []any{"delivery", id, "kind", target.Kind, "target", target.TargetID, "operation", operation, "retcode", retcode, "state", result.State, "code", result.Code, "fallback_used", result.FallbackUsed}
	if result.State == "confirmed" {
		log.InfoContext(ctx, "QQ 推送已送达", fields...)
		return
	}
	reason := "NapCat 未返回有效回执"
	switch result.Code {
	case "platform_rejected":
		reason = "NapCat 拒绝该请求"
	case "receipt_not_observed":
		reason = "已提交请求，回执等待超时或连接中断"
	case "not_submitted":
		reason = "QQ 连接不可用，请求未提交"
	case "fallback_state_unavailable":
		reason = "文本降级状态保存失败"
	case "target_check_failed":
		reason = "目标状态查询失败"
	case "target_unavailable":
		reason = "目标被禁用、负分或好友身份未确认"
	case "invalid_payload":
		reason = "推送载荷无法解析"
	case "retry_exhausted":
		reason = "投递次数已耗尽"
	}
	fields = append(fields, "reason", reason)
	log.WarnContext(ctx, "QQ 推送未送达或回执未确认", fields...)
}
