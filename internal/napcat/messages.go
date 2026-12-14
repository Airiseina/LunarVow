package napcat

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode"

	"lunarvow/internal/qq"
	"lunarvow/internal/worker/sticker"
)

type QuotedMessage struct {
	SenderID, SenderName, Text string
	IsBot                      bool
}

type ForwardNode struct {
	SenderID, SenderName string
	Segments             []qq.Segment
}

type messageSender struct {
	UserID   qq.ID  `json:"user_id"`
	Card     string `json:"card"`
	Nickname string `json:"nickname"`
}

func (c *Client) GetMsg(ctx context.Context, messageID string) (QuotedMessage, error) {
	var id any = messageID
	if _, err := strconv.ParseInt(messageID, 10, 64); err == nil {
		id = json.Number(messageID)
	}
	r, _, err := c.Send(ctx, "get_msg", map[string]any{"message_id": id}, "")
	if err != nil || !r.OK() {
		return QuotedMessage{}, errors.New("onebot quoted message unavailable")
	}
	var data struct {
		Sender  messageSender   `json:"sender"`
		Message json.RawMessage `json:"message"`
		Raw     string          `json:"raw_message"`
	}
	if err := json.Unmarshal(r.Data, &data); err != nil {
		return QuotedMessage{}, err
	}
	segments := readSegments(data.Message, data.Raw)
	idText := string(data.Sender.UserID)
	return QuotedMessage{SenderID: idText, SenderName: senderName(data.Sender), Text: sticker.Bound(SegmentSummary(segments), 240), IsBot: idText != "" && idText == c.Account}, nil
}

func (c *Client) ForwardMessages(ctx context.Context, id string) ([]ForwardNode, error) {
	r, _, err := c.Send(ctx, "get_forward_msg", map[string]any{"message_id": id, "id": id}, "")
	if err != nil || !r.OK() {
		return nil, errors.New("onebot forward unavailable")
	}
	return parseForwardMessages(r.Data)
}

func parseForwardMessages(raw []byte) ([]ForwardNode, error) {
	var data struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	var nodes []ForwardNode
	for _, raw := range data.Messages {
		var n struct {
			Type string `json:"type"`
			Data struct {
				Name     string          `json:"name"`
				Nickname string          `json:"nickname"`
				UIN      qq.ID           `json:"uin"`
				UserID   qq.ID           `json:"user_id"`
				Content  json.RawMessage `json:"content"`
			} `json:"data"`
			Sender  messageSender   `json:"sender"`
			Message json.RawMessage `json:"message"`
			Raw     string          `json:"raw_message"`
		}
		if err := json.Unmarshal(raw, &n); err != nil {
			return nil, err
		}
		sender, body := n.Sender, n.Message
		if n.Type == "node" {
			sender = messageSender{UserID: n.Data.UserID, Card: n.Data.Name, Nickname: n.Data.Nickname}
			if sender.UserID == "" {
				sender.UserID = n.Data.UIN
			}
			body = n.Data.Content
		}
		nodes = append(nodes, ForwardNode{SenderID: string(sender.UserID), SenderName: senderName(sender), Segments: readSegments(body, n.Raw)})
	}
	return nodes, nil
}

func senderName(s messageSender) string {
	if name := qq.CleanName(s.Card); name != "" {
		return name
	}
	return qq.CleanName(s.Nickname)
}

type protocolPart struct {
	Type string                     `json:"type"`
	Data map[string]json.RawMessage `json:"data"`
}

func readSegments(raw json.RawMessage, fallback string) []qq.Segment {
	var parts []protocolPart
	if json.Unmarshal(raw, &parts) != nil || len(parts) == 0 {
		var text string
		_ = json.Unmarshal(raw, &text)
		if strings.TrimSpace(text) == "" {
			text = fallback
		}
		if text == "" {
			return nil
		}
		parts = cqParts(text)
	}
	var result []qq.Segment
	for _, part := range parts {
		keys, ok := qq.SegmentKeys[part.Type]
		if !ok {
			continue
		}
		seg := qq.Segment{Type: part.Type, Data: map[string]string{}}
		for _, key := range keys {
			var v string
			if json.Unmarshal(part.Data[key], &v) != nil {
				var n json.Number
				if json.Unmarshal(part.Data[key], &n) != nil {
					continue
				}
				v = n.String()
			}
			seg.Data[key] = cleanMessageText(v)
		}
		if seg.Type == "forward" {
			seg.Data["id"] = qq.ForwardID(seg.Data["id"])
			if seg.Data["id"] == "" {
				continue
			}
		}
		if seg.Type == "image" || seg.Type == "mface" {
			// Reference/Preview removes local paths and non-QQ download sources.
			_, ref := sticker.Reference(seg)
			preview, _ := sticker.Preview(seg)
			for _, key := range []string{"file", "file_id", "url"} {
				delete(seg.Data, key)
			}
			for key, value := range ref.Data {
				if key == "file" || key == "url" {
					seg.Data[key] = value
				}
			}
			if preview.Data["url"] != "" {
				seg.Data["url"] = preview.Data["url"]
			}
		}
		result = append(result, seg)
	}
	return result
}

// CQ parsing is restricted to read-only protocol responses. Inbound admission
// still requires real array segments and never interprets text as an @.
func cqParts(text string) []protocolPart {
	var parts []protocolPart
	decode := strings.NewReplacer("&#91;", "[", "&#93;", "]", "&#44;", ",", "&amp;", "&")
	addText := func(s string) {
		if s != "" {
			raw, _ := json.Marshal(decode.Replace(s))
			parts = append(parts, protocolPart{Type: "text", Data: map[string]json.RawMessage{"text": raw}})
		}
	}
	for text != "" {
		start := strings.Index(text, "[CQ:")
		if start < 0 {
			addText(text)
			break
		}
		end := strings.IndexByte(text[start:], ']')
		if end < 0 {
			addText(text)
			break
		}
		end += start
		fields := strings.Split(text[start+4:end], ",")
		if _, ok := qq.SegmentKeys[fields[0]]; !ok {
			addText(text[:end+1])
			text = text[end+1:]
			continue
		}
		addText(text[:start])
		part := protocolPart{Type: fields[0], Data: map[string]json.RawMessage{}}
		for _, field := range fields[1:] {
			key, value, ok := strings.Cut(field, "=")
			if ok {
				part.Data[key], _ = json.Marshal(decode.Replace(value))
			}
		}
		parts = append(parts, part)
		text = text[end+1:]
	}
	return parts
}

func cleanMessageText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
}

func SegmentSummary(segments []qq.Segment) string {
	var b strings.Builder
	for _, seg := range segments {
		switch seg.Type {
		case "text":
			b.WriteString(seg.Data["text"])
		case "image", "mface":
			b.WriteString(sticker.MediaLabel(sticker.ClassifySegment(seg), ""))
		case "face":
			b.WriteString("[QQ表情]")
		case "forward":
			b.WriteString("[合并转发消息]")
		case "file":
			b.WriteString("[文件]")
		case "record":
			b.WriteString("[语音]")
		case "video":
			b.WriteString("[视频]")
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}
