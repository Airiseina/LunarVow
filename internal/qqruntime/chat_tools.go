package qqruntime

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"time"

	"lunarvow/internal/diagnostics"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/qq"
	"lunarvow/internal/redline"
	"lunarvow/internal/store"
	"lunarvow/internal/worker/sticker"
)

type chatToolLedger interface {
	FindQuotedMessageSegments(context.Context, string, string) ([]qq.Segment, bool, error)
	ReplyAllowed(context.Context, string, string, string, string, redline.Level) (bool, error)
	GroupMuted(context.Context, string) (bool, error)
	CompleteChatToolJob(context.Context, int64, string, string, string, string) error
}

func (r Runtime) chatToolLoop(ctx context.Context, ledger *store.QQStore) {
	worker := "chat-tool-" + rand.Text()
	client := diagnostics.NewClient()
	defer client.CloseIdleConnections()
	for ctx.Err() == nil {
		db, stop := context.WithTimeout(ctx, 3*time.Second)
		job, err := ledger.ClaimChatToolJob(db, worker, 210*time.Second)
		stop()
		if err != nil && ctx.Err() == nil {
			r.Log.WarnContext(ctx, "聊天指令任务领取失败", "code", "database_unavailable")
		}
		if job != nil {
			work, cancel := context.WithTimeout(ctx, 205*time.Second)
			r.executeChatTool(work, ledger, *job, client)
			cancel()
			continue
		}
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-r.Signals.ChatTools:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// chatToolImage preserves the image preference without trusting arbitrary URLs.
func chatToolImage(segments []qq.Segment) (qq.Segment, bool) {
	for _, kind := range []string{"image", "mface"} {
		for _, seg := range segments {
			if seg.Type == kind {
				if ref, ok := sticker.Preview(seg); ok {
					return ref, true
				}
			}
		}
	}
	return qq.Segment{}, false
}

func onlyForward(segments []qq.Segment) bool {
	found := false
	for _, seg := range segments {
		if seg.Type == "forward" {
			found = true
			continue
		}
		if seg.Type == "text" && strings.TrimSpace(seg.Data["text"]) == "" {
			continue
		}
		return false
	}
	return found
}

func (r Runtime) executeChatTool(ctx context.Context, ledger chatToolLedger, job store.ChatToolJob, imgClient *http.Client) {
	state, code, receipt := "completed", "", ""
	replyText := ""
	quoteOrigin := true
	req := pluginhost.ChatToolRequest{CommandID: strconv.FormatInt(job.ID, 10), TriggerID: job.TriggerID, Scope: job.ChatKind, UserKey: job.ActorID, Text: job.Text}
	if job.RequireImage {
		ref, ok := chatToolImage(job.Segments)
		quoted := job.Segments
		if !ok && job.ReplyToMessageID != "" {
			read, stop := context.WithTimeout(ctx, 3*time.Second)
			local, _, _ := ledger.FindQuotedMessageSegments(read, job.ThreadID, job.ReplyToMessageID)
			stop()
			quoted = local
			ref, ok = chatToolImage(local)
			if !ok {
				read, stop = context.WithTimeout(ctx, 10*time.Second)
				remote, err := r.Client.GetMessageSegments(read, job.ReplyToMessageID)
				stop()
				if err == nil {
					quoted = remote
					ref, ok = chatToolImage(remote)
				}
			}
		}
		if !ok {
			code = "missing_image"
			replyText = "请引用或附带一张图片再发送指令"
			if onlyForward(quoted) {
				code = "forward_unsupported"
				replyText = "暂不支持直接识别合并转发消息，请单独转发或引用单张图片"
			}
		} else {
			download, stop := context.WithTimeout(ctx, 15*time.Second)
			raw, err := sticker.DownloadWithLimit(download, imgClient, ref, r.Client.ImageURL, 5<<20)
			stop()
			if err != nil {
				code = "image_unavailable"
				replyText = "图片读取失败或超过 5 MiB，请换一张原图再试"
			} else {
				req.ImageBase64 = base64.StdEncoding.EncodeToString(raw)
				req.ImageMIME = http.DetectContentType(raw)
				req.ImageURL = ref.Data["url"] // Preview retained only an official QQ CDN URL.
			}
		}
	}
	if replyText == "" {
		call, stop := context.WithTimeout(ctx, 180*time.Second)
		resp, err := r.ExternalPlugins.CallChatTool(call, job.PluginID, job.TriggerID, req)
		stop()
		if err != nil || strings.TrimSpace(resp.ReplyText) == "" {
			code = "tool_unavailable"
			replyText = "工具暂时不可用，请稍后再试"
		} else {
			replyText = resp.ReplyText
			quoteOrigin = resp.QuoteOrigin
		}
	}
	replyRunes := []rune(strings.TrimSpace(replyText))
	replyText = string(replyRunes[:min(len(replyRunes), 1500)])
	if code != "" {
		state = "failed"
	}
	check, stop := context.WithTimeout(ctx, 3*time.Second)
	allowed, err := ledger.ReplyAllowed(check, job.ChatKind, job.ActorID, job.GroupID, r.AdminID, r.Policy.CheckText(replyText))
	if err == nil && allowed && job.ChatKind == "group" {
		var muted bool
		muted, err = ledger.GroupMuted(check, job.ThreadID)
		allowed = !muted
	}
	stop()
	if err != nil || !allowed || !r.Policy.CanSend(job.ChatKind, job.GroupID) {
		state, code = "failed", "reply_disallowed"
	} else {
		segments := make([]qq.Segment, 0, 2)
		if quoteOrigin && qq.ID(job.PlatformMessageID).ValidMessage() {
			segments = append(segments, qq.Segment{Type: "reply", Data: map[string]string{"id": job.PlatformMessageID}})
		}
		segments = append(segments, qq.Segment{Type: "text", Data: map[string]string{"text": replyText}})
		action, params := qq.TextReply(qq.Message{Kind: job.ChatKind, Group: job.GroupID, Actor: job.ActorID}, replyText)
		params["message"] = segments
		send, cancel := context.WithTimeout(ctx, 10*time.Second)
		resp, _, sendErr := r.Client.Send(send, action, params, "")
		cancel()
		outcome, _, id := resp.Outcome()
		if sendErr != nil || outcome != "confirmed" {
			state, code = "failed", "send_unconfirmed"
		} else {
			receipt = id
		}
	}
	// Persist even during shutdown, without replaying an uncertain send.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err = ledger.CompleteChatToolJob(save, job.ID, state, replyText, receipt, code); err != nil {
		r.Log.WarnContext(save, "聊天指令结果保存失败", "job_id", job.ID, "code", "database_unavailable")
	}
}
