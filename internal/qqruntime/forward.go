package qqruntime

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
	"lunarvow/internal/storage"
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
	Blobs            storage.BlobStore
}

// Prepare hosts inline images once before broadcasting to several recipients.
// No database transaction is held during object storage requests.
func (p ForwardPush) Prepare(ctx context.Context, nodes []qq.ForwardNode) ([]qq.ForwardNode, error) {
	if err := (qq.ForwardRequest{Kind: "dm", TargetID: "1", Nodes: nodes}).Validate(); err != nil {
		return nil, err
	}
	copyNodes := append([]qq.ForwardNode(nil), nodes...)
	if p.Blobs == nil || p.Blobs.Backend() != "seaweedfs" {
		return copyNodes, nil
	}
	blobs := storage.PluginStore(p.Blobs)
	urls := map[string]string{}
	for i, n := range copyNodes {
		copyNodes[i].Images = append([]string(nil), n.Images...)
		for j, value := range n.Images {
			if !strings.HasPrefix(value, "base64://") {
				continue
			}
			if cached := urls[value]; cached != "" {
				copyNodes[i].Images[j] = cached
				continue
			}
			raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, "base64://"))
			mime := http.DetectContentType(raw)
			ext := map[string]string{"image/jpeg": "jpg", "image/png": "png", "image/gif": "gif", "image/webp": "webp"}[mime]
			if ext == "" {
				ext = "img"
			}
			key, err := blobs.Put(ctx, fmt.Sprintf("%x", sha256.Sum256(raw)), ext, raw, mime)
			if err != nil {
				return nil, err
			}
			copyNodes[i].Images[j] = blobs.NapCatURL(key)
			urls[value] = copyNodes[i].Images[j]
		}
	}
	return copyNodes, nil
}

// Forward is an authenticated control-plane send. It only reads target policy:
// no chat turn, outbox action, affinity, proactive state or RSI sample is created.
func (p ForwardPush) Forward(ctx context.Context, r qq.ForwardRequest) qq.ForwardResult {
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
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
	if len(r.Nodes) > 0 {
		r.Nodes, err = p.Prepare(ctx, r.Nodes)
		if err != nil {
			return qq.ForwardResult{State: "not_sent", Code: "image_storage_failed"}
		}
	}
	op, params, err := qq.ForwardParams(p.Account, r)
	if err != nil {
		return qq.ForwardResult{State: "not_sent", Code: "invalid_configuration"}
	}
	id := "push:" + rand.Text()
	return deliverForward(ctx, p.Client.Send, p.Log, id, qq.PushRecipient{Kind: r.Kind, TargetID: r.TargetID}, op, params, r.FallbackText, false, nil)
}

// Only explicit protocol rejection triggers fallback. An uncertain submitted
// forward is returned as unknown, never followed by a duplicate text push.
func deliverForward(ctx context.Context, send sendCommand, log *slog.Logger, id string, target qq.PushRecipient, operation string, params map[string]any, fallback string, used bool, prepareFallback func(context.Context) error) qq.ForwardResult {
	if prepareFallback != nil {
		prepare, called, savedErr := prepareFallback, false, error(nil)
		prepareFallback = func(c context.Context) error {
			if !called {
				savedErr, called = prepare(c), true
			}
			return savedErr
		}
	}
	// Decode only for budgeting; retain raw protocol nodes (including numeric QQ
	// IDs and animated image bytes) when slicing the outgoing payload.
	raw, _ := json.Marshal(params["messages"])
	var messages []json.RawMessage
	var decoded []struct {
		Data struct {
			Name    string
			Content []qq.Segment
		}
	}
	_ = json.Unmarshal(raw, &messages)
	_ = json.Unmarshal(raw, &decoded)
	nodes := make([]qq.ForwardNode, len(decoded))
	for i, n := range decoded {
		nodes[i].Name = n.Data.Name
		for _, s := range n.Data.Content {
			if s.Type == "text" {
				nodes[i].Text += s.Data["text"]
			}
			if s.Type == "image" {
				nodes[i].Images = append(nodes[i].Images, s.Data["file"])
			}
		}
	}
	batches := qq.SplitForwardNodes(nodes)
	if len(batches) <= 1 {
		return deliverForwardCard(ctx, send, log, id, target, operation, params, fallback, used, prepareFallback)
	}
	results := []qq.ForwardResult{}
	start := 0
	for i, batch := range batches {
		if i > 0 && !pause(ctx, 500*time.Millisecond) {
			results = append(results, qq.ForwardResult{State: "not_sent", Code: "not_submitted"})
			break
		}
		p := forwardSubset(params, messages[start:start+len(batch)])
		results = append(results, deliverForwardCard(ctx, send, log, fmt.Sprintf("%s:part%d", id, i), target, operation, p, forwardText(batch), used, prepareFallback))
		start += len(batch)
	}
	return combineForwards(results)
}

func forwardText(nodes []qq.ForwardNode) string {
	var text []string
	for _, n := range nodes {
		if n.Text != "" {
			text = append(text, n.Text)
		}
	}
	return strings.Join(text, "\n\n")
}
func forwardSubset(params map[string]any, nodes []json.RawMessage) map[string]any {
	p := make(map[string]any, len(params))
	for k, v := range params {
		p[k] = v
	}
	p["messages"] = nodes
	return p
}
func combineForwards(results []qq.ForwardResult) qq.ForwardResult {
	r := qq.ForwardResult{State: "confirmed", Code: "receipt"}
	confirmed := 0
	partial := false
	for _, v := range results {
		r.FallbackUsed = r.FallbackUsed || v.FallbackUsed
		partial = partial || v.State == "partial"
		if v.Receipt != "" {
			if r.Receipt != "" {
				r.Receipt += ","
			}
			r.Receipt += v.Receipt
		}
		if v.State == "confirmed" {
			confirmed++
		} else {
			r.State, r.Code = v.State, v.Code
		}
	}
	if partial || confirmed > 0 && confirmed < len(results) {
		r.State, r.Code = "partial", "partial_delivery"
	}
	return r
}

func deliverForwardCard(ctx context.Context, send sendCommand, log *slog.Logger, id string, target qq.PushRecipient, operation string, params map[string]any, fallback string, used bool, prepareFallback func(context.Context) error) qq.ForwardResult {
	response, attempted, err := send(ctx, operation, params, id)
	result := forwardOutcome(response, attempted, err)
	result.FallbackUsed = used
	logForward(ctx, log, id, target, operation, response, result)
	if err == nil && response.Retcode != nil && !response.OK() && qq.ProtocolRejected(*response.Retcode) && strings.Contains(operation, "forward_msg") && !used {
		raw, _ := json.Marshal(params["messages"])
		var nodes []json.RawMessage
		_ = json.Unmarshal(raw, &nodes)
		if len(nodes) > 1 && isForwardImageRejection(response) {
			if stripped, changed := stripForwardImages(nodes, true); changed {
				retryResp, retryAttempted, retryErr := send(ctx, operation, forwardSubset(params, stripped), id+":noimg")
				retryResult := forwardOutcome(retryResp, retryAttempted, retryErr)
				retryResult.FallbackUsed = false
				logForward(ctx, log, id+":noimg", target, operation, retryResp, retryResult)
				if retryResult.State == "confirmed" || retryResult.State == "unknown" {
					return retryResult
				}
			}
		}
		if len(nodes) > 1 {
			mid := len(nodes) / 2
			a := deliverForwardCard(ctx, send, log, id+":a", target, operation, forwardSubset(params, nodes[:mid]), subsetText(nodes[:mid], fallback), false, prepareFallback)
			if !pause(ctx, 500*time.Millisecond) {
				return combineForwards([]qq.ForwardResult{a, {State: "not_sent", Code: "not_submitted"}})
			}
			b := deliverForwardCard(ctx, send, log, id+":b", target, operation, forwardSubset(params, nodes[mid:]), subsetText(nodes[mid:], fallback), false, prepareFallback)
			return combineForwards([]qq.ForwardResult{a, b})
		}
		if len(nodes) == 1 {
			if stripped, changed := stripForwardImages(nodes, false); changed {
				retryResp, retryAttempted, retryErr := send(ctx, operation, forwardSubset(params, stripped), id+":noimg")
				retryResult := forwardOutcome(retryResp, retryAttempted, retryErr)
				retryResult.FallbackUsed = false
				logForward(ctx, log, id+":noimg", target, operation, retryResp, retryResult)
				if retryResult.State == "confirmed" || retryResult.State == "unknown" {
					return retryResult
				}
			}
		}
		if fallback == "" {
			return result
		}
		if prepareFallback != nil {
			if err := prepareFallback(ctx); err != nil {
				result = qq.ForwardResult{State: "not_sent", Code: "fallback_state_unavailable"}
				logForward(ctx, log, id, target, operation, napcat.Response{}, result)
				return result
			}
		}
		op, p := qq.ForwardTextParams(target, fallback)
		response, attempted, err = send(ctx, op, p, id+":text")
		result = forwardOutcome(response, attempted, err)
		result.FallbackUsed = true
		logForward(ctx, log, id, target, op, response, result)
	}
	return result
}

func subsetText(nodes []json.RawMessage, fallback string) string {
	var parts []string
	for _, raw := range nodes {
		var node struct {
			Data struct{ Content []qq.Segment }
		}
		_ = json.Unmarshal(raw, &node)
		for _, s := range node.Data.Content {
			if s.Type == "text" {
				parts = append(parts, s.Data["text"])
			}
		}
	}
	if text := strings.Join(parts, "\n\n"); text != "" {
		return text
	}
	return fallback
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

func logForward(ctx context.Context, log *slog.Logger, id string, target qq.PushRecipient, operation string, response napcat.Response, result qq.ForwardResult) {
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

func isForwardImageRejection(response napcat.Response) bool {
	s := strings.ToLower(response.Wording + " " + response.Message)
	for _, term := range []string{"下载文件失败", "too many requests", "download", "image", "图片", "429"} {
		if strings.Contains(s, term) {
			return true
		}
	}
	return false
}

// stripForwardImages removes image segments from OneBot forward node JSON while
// preserving all other node fields (such as user_id/nickname) and text segments.
func stripForwardImages(nodes []json.RawMessage, remoteOnly bool) ([]json.RawMessage, bool) {
	out := make([]json.RawMessage, 0, len(nodes))
	changed := false
	for _, raw := range nodes {
		var envelope map[string]json.RawMessage
		if json.Unmarshal(raw, &envelope) != nil || envelope == nil {
			out = append(out, raw)
			continue
		}
		var data map[string]json.RawMessage
		if json.Unmarshal(envelope["data"], &data) != nil || data == nil {
			out = append(out, raw)
			continue
		}
		var content []qq.Segment
		if json.Unmarshal(data["content"], &content) != nil || len(content) == 0 {
			out = append(out, raw)
			continue
		}
		kept := make([]qq.Segment, 0, len(content))
		nodeChanged := false
		for _, seg := range content {
			if seg.Type == "image" {
				file := strings.TrimSpace(seg.Data["file"])
				isRemote := strings.HasPrefix(file, "http://") || strings.HasPrefix(file, "https://")
				if !remoteOnly || isRemote {
					nodeChanged = true
					continue
				}
			}
			kept = append(kept, seg)
		}
		if !nodeChanged {
			out = append(out, raw)
			continue
		}
		if len(kept) == 0 {
			// Never produce an empty-content node; drop node only if it was image-only.
			changed = true
			continue
		}
		encodedContent, err := json.Marshal(kept)
		if err != nil {
			out = append(out, raw)
			continue
		}
		data["content"] = encodedContent
		encodedData, err := json.Marshal(data)
		if err != nil {
			out = append(out, raw)
			continue
		}
		envelope["data"] = encodedData
		encodedNode, err := json.Marshal(envelope)
		if err != nil {
			out = append(out, raw)
			continue
		}
		changed = true
		out = append(out, encodedNode)
	}
	if !changed || len(out) == 0 {
		return nil, false
	}
	return out, true
}
