package qq

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type ForwardNode struct {
	Name   string   `json:"name"`
	Text   string   `json:"text"`
	Images []string `json:"images,omitempty"`
}

type PushRecipient struct {
	ID       int64  `json:"id"`
	Kind     string `json:"kind"`
	TargetID string `json:"target_id"`
	Enabled  bool   `json:"enabled"`
}

// ProtocolRejected excludes transport, permission and account risk failures.
func ProtocolRejected(code int) bool {
	return code == 100 || code == 200 || code == 1200 || code == 1400 || code == 1404 || code == 1405 || code == 10002 || code == 10003
}

func ForwardTextParams(target PushRecipient, text string) (string, map[string]any) {
	return TextReply(Message{Kind: target.Kind, Actor: target.TargetID, Group: target.TargetID}, text)
}

type ForwardRequest struct {
	IdempotencyKey string        `json:"idempotency_key,omitempty"`
	Kind           string        `json:"kind"`
	TargetID       string        `json:"target_id"`
	Nodes          []ForwardNode `json:"nodes,omitempty"`
	FallbackText   string        `json:"fallback_text,omitempty"`
}
type ForwardResult struct {
	State        string `json:"state"`
	Code         string `json:"code"`
	Receipt      string `json:"receipt"`
	FallbackUsed bool   `json:"fallback_used"`
}

func (r ForwardRequest) Validate() error {
	if len(r.IdempotencyKey) > 128 || strings.ContainsFunc(r.IdempotencyKey, unicode.IsControl) {
		return errors.New("幂等键最多 128 字节且不能含控制字符")
	}
	id, err := strconv.ParseInt(r.TargetID, 10, 64)
	if (r.Kind != "dm" && r.Kind != "group") || err != nil || id <= 0 || strconv.FormatInt(id, 10) != r.TargetID {
		return errors.New("目标须为 dm/group 和有效 QQ/群号")
	}
	if len(r.Nodes) == 0 && strings.TrimSpace(r.FallbackText) == "" {
		return errors.New("请提供转发节点或 fallback_text 文本")
	}
	images := 0
	for _, n := range r.Nodes {
		images += len(n.Images)
		if images > 15 {
			return errors.New("每次推送最多 15 张图片")
		}
		if strings.TrimSpace(n.Text) == "" && len(n.Images) == 0 {
			return errors.New("转发节点不能只有名称而没有内容")
		}
		for _, image := range n.Images {
			if strings.HasPrefix(image, "base64://") {
				data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(image, "base64://"))
				if err != nil || len(data) == 0 || len(data) > 2<<20 {
					return errors.New("图片 base64 数据无效或超过 2 MiB")
				}
				continue
			}
			u, err := url.Parse(image)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
				return errors.New("图片须为无内嵌凭据的 HTTP(S) 或 base64:// 数据")
			}
		}
	}
	return nil
}

// SplitForwardNodes preserves order and content, including an oversized single
// node. Image bodies and URLs do not count towards the visible text budget.
func SplitForwardNodes(nodes []ForwardNode) [][]ForwardNode {
	var batches [][]ForwardNode
	start, runes, bytes, images := 0, 0, 0, 0
	for i, n := range nodes {
		r, b, im := utf8.RuneCountInString(n.Text)+utf8.RuneCountInString(n.Name), len(n.Text)+len(n.Name), len(n.Images)
		if i > start && (runes+r > 3200 || bytes+b > 9000 || i-start >= 14 || images+im > 6) {
			batches = append(batches, nodes[start:i])
			start, runes, bytes, images = i, 0, 0, 0
		}
		runes, bytes, images = runes+r, bytes+b, images+im
	}
	if start < len(nodes) {
		batches = append(batches, nodes[start:])
	}
	return batches
}

// ForwardParams constructs the protocol payload only; it never downloads images
// or writes chat history. Node authors always use this bot's configured account.
func ForwardParams(account string, r ForwardRequest) (string, map[string]any, error) {
	if err := r.Validate(); err != nil {
		return "", nil, err
	}
	if len(r.Nodes) == 0 {
		op, p := TextReply(Message{Kind: r.Kind, Actor: r.TargetID, Group: r.TargetID}, r.FallbackText)
		return op, p, nil
	}
	if !ID(account).Positive() {
		return "", nil, errors.New("机器人 QQ 未配置")
	}
	nodes := make([]any, 0, len(r.Nodes))
	for _, n := range r.Nodes {
		name := CleanName(n.Name)
		if name == "" {
			name = "插件推送"
		}
		content := []any{}
		if n.Text != "" {
			content = append(content, Segment{Type: "text", Data: map[string]string{"text": n.Text}})
		}
		for _, image := range n.Images {
			content = append(content, Segment{Type: "image", Data: map[string]string{"file": image}})
		}
		nodes = append(nodes, map[string]any{"type": "node", "data": map[string]any{"uin": json.Number(account), "name": name, "content": content}})
	}
	if r.Kind == "group" {
		return "send_group_forward_msg", map[string]any{"group_id": json.Number(r.TargetID), "messages": nodes}, nil
	}
	return "send_private_forward_msg", map[string]any{"user_id": json.Number(r.TargetID), "messages": nodes}, nil
}
