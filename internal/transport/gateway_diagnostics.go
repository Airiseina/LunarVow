package transport

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"lunarvow/internal/gateway"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

var gatewayDigits = regexp.MustCompile("^[0-9]+$")
var gatewayBV = regexp.MustCompile("(?i)^BV[a-z0-9]{10}$")
var gatewayAV = regexp.MustCompile("(?i)^av[0-9]{1,20}$")

type gatewayReplyInput struct {
	Seq        string `json:"seq"`
	MsgKey     string `json:"msg_key"`
	OccurredAt string `json:"occurred_at"`
}

func (r gatewayReplyInput) target(peer string, requiredTime bool) (gateway.ReplyTarget, bool) {
	t := gateway.ReplyTarget{PeerID: peer, Seq: strings.TrimSpace(r.Seq), MsgKey: strings.TrimSpace(r.MsgKey)}
	if stamp := strings.TrimSpace(r.OccurredAt); stamp != "" {
		var err error
		t.OccurredAt, err = time.Parse(time.RFC3339, stamp)
		if err != nil {
			return t, false
		}
	}
	return t, t.PeerID != "" && t.Seq != "" && t.MsgKey != "" && (!requiredTime || !t.OccurredAt.IsZero())
}

type gatewayTestInput struct {
	Channel, Note string
	QQActorID     string `json:"qq_actor_id"`
	Video         gateway.VideoRef
	gatewayReplyInput
	ReplyTo                                  *gatewayReplyInput `json:"reply_to"`
	ActionID                                 string             `json:"action_id"`
	Key                                      string             `json:"idempotency_key"`
	PeerID                                   string             `json:"peer_id"`
	Input, BVID, AID, URL, CID, Cursor, Text string
	Page                                     int64
	Summarize                                bool
}

func (in gatewayTestInput) videoRef(platform string) (gateway.VideoRef, bool) {
	ref := gateway.VideoRef{Platform: platform, Page: in.Page, BVID: strings.TrimSpace(in.BVID), AID: strings.TrimSpace(in.AID), URL: strings.TrimSpace(in.URL)}
	input := strings.TrimSpace(in.Input)
	count := 0
	for _, s := range []string{input, ref.BVID, ref.AID, ref.URL} {
		if s != "" {
			count++
		}
	}
	if count != 1 || in.Page < 0 {
		return ref, false
	}
	if input != "" {
		ref.URL = input
		if platform == "bilibili" {
			if gatewayBV.MatchString(input) || gatewayAV.MatchString(input) {
				input = "https://www.bilibili.com/video/" + input
			}
			refs := qq.ExtractBilibiliVideoRefs(qq.Message{Text: input})
			if len(refs) > 1 {
				return ref, false
			}
			if len(refs) == 1 {
				v := refs[0]
				if ref.Page == 0 {
					ref.Page = v.Page
				}
				ref.BVID, ref.AID = v.BVID, v.AID
				ref.URL = ""
				if v.BVID == "" && v.AID == "" {
					ref.URL = v.URL
				}
			}
		}
	}
	switch {
	case ref.BVID != "":
		return ref, gatewayBV.MatchString(ref.BVID)
	case ref.AID != "":
		return ref, gatewayDigits.MatchString(ref.AID)
	default:
		u, err := url.Parse(ref.URL)
		return ref, err == nil && u.Hostname() != "" && (u.Scheme == "http" || u.Scheme == "https")
	}
}

type gatewayValidationError string

func (e gatewayValidationError) Error() string { return string(e) }

func gatewayTestError(c *gin.Context, err error) {
	var invalid gatewayValidationError
	switch {
	case errors.Is(err, gateway.ErrVideoBinding):
		c.JSON(400, gin.H{"error": err.Error()})
	case errors.As(err, &invalid):
		c.JSON(400, gin.H{"error": invalid.Error()})
	case errors.Is(err, gateway.ErrOffline):
		c.JSON(409, gin.H{"error": "客户端离线"})
	case errors.Is(err, gateway.ErrUnsupported):
		c.JSON(409, gin.H{"error": "客户端未声明或未获授该能力"})
	case errors.Is(err, context.DeadlineExceeded):
		c.JSON(504, gin.H{"error": "客户端响应超时"})
	default:
		c.JSON(502, gin.H{"error": "客户端请求失败"})
	}
}

func (a *GatewayAdmin) testGateway(c *gin.Context, ctx context.Context, p store.GatewayPlatform, op string) (gin.H, error) {
	id := p.SourceID
	if op == "health" {
		row := a.row(p)
		if !row.Online {
			return nil, gateway.ErrOffline
		}
		result := gin.H{"online": true, "platform": p.Platform, "protocol": p.Protocol, "effective_capabilities": row.Effective}
		health, err := a.Hub.GetHealth(ctx, id)
		if err == nil {
			result["health"] = health
		} else if !errors.Is(err, gateway.ErrUnsupported) {
			return nil, err
		}
		self, err := a.Hub.GetSelfInfo(ctx, id)
		if err == nil {
			result["self_info"] = self
		} else if !errors.Is(err, gateway.ErrUnsupported) {
			return nil, err
		}
		return result, nil
	}
	var in gatewayTestInput
	if !apiInput(c, &in) {
		return nil, nil
	}
	peer := strings.TrimSpace(in.PeerID)
	aid, cid := strings.TrimSpace(in.AID), strings.TrimSpace(in.CID)
	var result any
	var err error
	switch op {
	case "inspect-video":
		ref, ok := in.videoRef(p.Platform)
		if !ok {
			return nil, gatewayValidationError("请提供唯一的 BV 号、av 号或视频链接，分 P 不能为负数")
		}
		ev, err := a.Hub.InspectVideoBySource(ctx, id, ref)
		if err != nil {
			return nil, err
		}
		summary, fallback, reason := "", false, ""
		if in.Summarize {
			summary, fallback, err = gateway.SummarizeInspectEvidence(ctx, a.VideoSummarizer, ref, ev)
			if err != nil {
				reason = "模型摘要失败，已使用备用摘要"
			}
		}
		return gin.H{"ref": ref, "evidence": ev, "summary": summary, "summary_fallback": fallback, "summary_error": reason}, nil
	case "video-comments":
		if !gatewayDigits.MatchString(aid) {
			return nil, gatewayValidationError("aid 须为数字")
		}
		result, err = a.Hub.GetVideoComments(ctx, id, aid, strings.TrimSpace(in.Cursor))
	case "video-danmaku":
		if !gatewayDigits.MatchString(aid) || !gatewayDigits.MatchString(cid) {
			return nil, gatewayValidationError("aid 和 cid 须为数字")
		}
		result, err = a.Hub.GetVideoDanmaku(ctx, id, aid, cid)
	case "relation":
		if peer == "" {
			return nil, gatewayValidationError("请填写 peer_id")
		}
		result, err = a.Hub.GetRelation(ctx, id, peer)
	case "verify-dm":
		target, ok := in.target(peer, false)
		if !ok {
			return nil, gatewayValidationError("请填写 peer_id、seq、msg_key，时间须为 RFC3339")
		}
		result, err = a.Hub.VerifyDMReplied(ctx, id, target)
	case "delivery":
		action, key := strings.TrimSpace(in.ActionID), strings.TrimSpace(in.Key)
		if action == "" || key == "" {
			return nil, gatewayValidationError("请填写 action_id 和 idempotency_key")
		}
		result, err = a.Hub.GetDelivery(ctx, id, action, key)
	case "send-dm", "send-video":
		var media *gateway.VideoRef
		if op == "send-video" {
			ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
			defer cancel()
			ref, ok := (gatewayTestInput{Input: in.Video.URL, BVID: in.Video.BVID, AID: in.Video.AID}).videoRef(p.Platform)
			if !ok || p.Protocol != "bilicat.v1" || (in.Channel != "client" && in.Channel != "qq") {
				return nil, gatewayValidationError("请选择转发通道并提供有效的 B 站视频")
			}
			if ref.URL != "" {
				if len(qq.ExtractBilibiliVideoRefs(qq.Message{Text: ref.URL})) != 1 {
					return nil, gatewayValidationError("请填写 B 站视频链接")
				}
				ev, e := a.Hub.InspectVideoBySource(ctx, id, ref)
				if e != nil {
					return nil, e
				}
				ref = gateway.VideoRef{BVID: ev.Video.BVID}
				if ref.BVID == "" {
					ref.AID = ev.Video.AID
				}
				if gateway.VideoURL(ref) == "" {
					return nil, gatewayValidationError("无法解析视频链接")
				}
			}
			if in.Channel == "qq" {
				if in.QQActorID == "" {
					return nil, gateway.ErrVideoBinding
				}
				if a.SendQQVideo == nil {
					return nil, gateway.ErrOffline
				}
				action := uuid.NewString()
				if err := a.SendQQVideo(ctx, id, in.QQActorID, ref, in.Note, action); err != nil {
					return nil, err
				}
				return gin.H{"request_id": action, "channel": "qq", "qq_actor_id": in.QQActorID, "result": gin.H{"outcome": "queued", "format": "mini_app_ark", "fallback": "text", "binding": "approved", "score_at_least": 60}}, nil
			}
			media = &ref
			in.Text = in.Note
		}
		if peer == "" || media == nil && strings.TrimSpace(in.Text) == "" || len([]rune(in.Text)) > p.Settings.DMReplyMaxChars {
			return nil, gatewayValidationError("请填写 peer_id 和未超过字数上限的私信正文")
		}
		var target gateway.ReplyTarget
		if in.ReplyTo != nil || p.Protocol == "bilicat.v1" {
			if in.ReplyTo == nil {
				return nil, gatewayValidationError("B 站只能回复私信，请填写 reply_to 的 msg_key、seq、occurred_at")
			}
			var ok bool
			target, ok = in.ReplyTo.target(peer, p.Protocol == "bilicat.v1")
			if !ok {
				return nil, gatewayValidationError("请检查 reply_to 的 msg_key、seq 和 RFC3339 格式的 occurred_at")
			}
		}
		action := uuid.NewString()
		req := gateway.OutboundRequest{AllowReplied: true, MediaRef: media, ActionID: action, IdempotencyKey: "admin_test:" + action, PeerID: peer, Text: in.Text, ReplyTo: target, ExpiresAt: time.Now().UTC().Add(10 * time.Minute)}
		send, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		out, err := a.Hub.SendDM(send, id, req)
		if out.Outcome == "not_sent" && out.Code != "" && !errors.Is(err, gateway.ErrOffline) && !errors.Is(err, gateway.ErrUnsupported) {
			err = nil
		}
		response := gin.H{"action_id": action, "idempotency_key": req.IdempotencyKey, "result": out}
		if media != nil {
			response["channel"] = "client"
			if receipt := out.DeliveryReceipt(); receipt != nil {
				format := receipt.Format
				if format == "" {
					switch receipt.MsgType {
					case 7:
						format = "video_card"
					case 1:
						format = "text"
					}
				}
				response["msg_key"], response["msg_type"], response["format"] = receipt.MsgKey, receipt.MsgType, format
			}
		}
		return response, err
	}
	return gin.H{"result": result}, err
}
