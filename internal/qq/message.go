// Package qq owns normalized QQ messages and protocol-level admission.
package qq

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"lunarvow/internal/redline"
)

// ID preserves int64 IDs without conversion through float64.
type ID string

func (id *ID) UnmarshalJSON(b []byte) error {
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		*id = ""
		return nil
	}
	var s string
	if len(b) > 0 && b[0] == '"' {
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
	} else {
		s = string(b)
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return err
	}
	*id = ID(strconv.FormatInt(n, 10))
	return nil
}
func (id ID) Positive() bool { n, e := strconv.ParseInt(string(id), 10, 64); return e == nil && n > 0 }
func (id ID) ValidMessage() bool {
	n, e := strconv.ParseInt(string(id), 10, 64)
	return e == nil && n != 0
}

type Segment struct {
	Type string            `json:"type"`
	Data map[string]string `json:"data"`
}
type Message struct {
	Account, ThreadKey, Kind, Actor, Group, MessageID, ReplyID, Text, DedupKey string
	DisplayName                                                                string
	OccurredAt                                                                 time.Time
	Segments                                                                   []Segment
	VideoCards                                                                 []VideoCard
	Mentioned, Anonymous, Observed                                             bool
}
type Policy struct {
	Account        string
	DisabledGroups map[string]bool
	TrialGroup     string
	ProactiveDM    bool
	AdminID        string
	SendMedia      bool
	Redline        redline.RedlineChecker
}

func (p Policy) CheckText(text string) redline.Level {
	if p.Redline == nil {
		return redline.Clear
	}
	return p.Redline.Check(text)
}

// GroupRoster contains only the membership evidence needed by the score engine.
type GroupRoster struct {
	SenderIsFriend bool
	MemberCount    int
	FriendMembers  []string
}

func NewPolicy(account string, disabled []string) Policy {
	p := Policy{Account: account, DisabledGroups: make(map[string]bool, len(disabled))}
	for _, s := range disabled {
		p.DisabledGroups[s] = true
	}
	return p
}

// Normalize deliberately never parses CQ codes embedded inside text.
// Only an array's actual at segment can grant group admission.
func (p Policy) Normalize(raw []byte) (m Message, reason string) {
	if len(raw) > 64<<10 {
		return m, "oversize"
	}
	var e struct {
		PostType    string          `json:"post_type"`
		NoticeType  string          `json:"notice_type"`
		TargetID    ID              `json:"target_id"`
		SenderID    ID              `json:"sender_id"`
		MessageType string          `json:"message_type"`
		SubType     string          `json:"sub_type"`
		SelfID      ID              `json:"self_id"`
		UserID      ID              `json:"user_id"`
		GroupID     ID              `json:"group_id"`
		MessageID   ID              `json:"message_id"`
		Time        int64           `json:"time"`
		Message     json.RawMessage `json:"message"`
		Anonymous   json.RawMessage `json:"anonymous"`
		Sender      struct {
			Card     string `json:"card"`
			Nickname string `json:"nickname"`
		} `json:"sender"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return m, "malformed"
	}
	if e.PostType == "notice" {
		if e.NoticeType != "notify" || e.SubType != "poke" {
			return m, "non_message"
		}
		if string(e.SelfID) != p.Account {
			return m, "wrong_account"
		}
		actor := e.UserID
		if actor == "" {
			actor = e.SenderID
		}
		if actor == e.SelfID {
			return m, "self_message"
		}
		if string(e.TargetID) != p.Account {
			return m, "poke_other_target"
		}
		if !actor.Positive() || e.Time <= 0 {
			return m, "malformed"
		}
		m.Account, m.Actor, m.Kind = p.Account, string(actor), "dm"
		m.ThreadKey = "qq:" + p.Account + ":dm:" + m.Actor
		if e.GroupID.Positive() {
			m.Kind, m.Group, m.Mentioned = "group", string(e.GroupID), true
			m.ThreadKey = "qq:" + p.Account + ":group:" + m.Group
			if p.DisabledGroups[m.Group] {
				return Message{}, "disabled_group"
			}
		}
		m.MessageID = "poke:" + m.Actor + ":" + strconv.FormatInt(e.Time, 10)
		m.OccurredAt = time.Unix(e.Time, 0).UTC()
		m.Segments = []Segment{{Type: "poke", Data: map[string]string{"actor": m.Actor, "target": p.Account}}}
		sum := sha256.Sum256([]byte(m.ThreadKey + ":poke:" + m.MessageID))
		m.DedupKey = hex.EncodeToString(sum[:])
		return m, ""
	}
	if e.PostType != "message" && e.PostType != "message_sent" {
		return m, "non_message"
	}
	if string(e.SelfID) != p.Account {
		return m, "wrong_account"
	}
	if e.PostType == "message_sent" || e.UserID == e.SelfID {
		return m, "self_message"
	}
	if !e.UserID.Positive() || !e.MessageID.ValidMessage() || e.Time <= 0 {
		return m, "malformed"
	}
	m.Account = p.Account
	m.Actor = string(e.UserID)
	m.DisplayName = CleanName(e.Sender.Card)
	if m.DisplayName == "" {
		m.DisplayName = CleanName(e.Sender.Nickname)
	}
	m.Group = string(e.GroupID)
	m.MessageID = string(e.MessageID)
	m.OccurredAt = time.Unix(e.Time, 0).UTC()
	switch e.MessageType {
	case "group":
		if !e.GroupID.Positive() {
			return Message{}, "malformed"
		}
		m.Kind = "group"
		m.ThreadKey = "qq:" + p.Account + ":group:" + m.Group
		if p.DisabledGroups[m.Group] {
			return Message{}, "disabled_group"
		}
	case "private":
		if e.SubType == "friend" {
			m.Kind = "dm"
			m.Group = ""
			m.ThreadKey = "qq:" + p.Account + ":dm:" + m.Actor
		} else {
			m.Kind = "temp"
			origin := "unknown"
			if e.GroupID.Positive() {
				origin = m.Group
			} else {
				m.Group = ""
			}
			m.ThreadKey = "qq:" + p.Account + ":temp:" + origin + ":" + m.Actor
			if m.Group != "" && p.DisabledGroups[m.Group] {
				return Message{}, "disabled_group"
			}
		}
	default:
		return Message{}, "unsupported_message"
	}
	parts, err := ParseSegments(e.Message)
	if err != nil {
		return Message{}, "malformed"
	}
	var text strings.Builder
	for _, s := range parts {
		if s.Type == "json" {
			v, ok := unpackVideoCard(s.Data["data"])
			if !ok || len(m.VideoCards) >= maxVideoRefs || slices.ContainsFunc(m.VideoCards, func(existing VideoCard) bool { return existing.key() == v.key() }) {
				continue
			}
			m.VideoCards = append(m.VideoCards, v)
			s = Segment{Type: "bilibili_video", Data: map[string]string{"url": v.URL, "title": v.Title, "author": v.Author, "pic_url": v.PicURL}}
		}
		if s.Type == "text" {
			text.WriteString(s.Data["text"])
		}
		if s.Type == "forward" && s.Data["id"] == "" {
			continue
		}
		if s.Type == "file" {
			text.WriteString(" [文件：" + CleanName(s.Data["name"]) + "] ")
		}
		if s.Type == "at" {
			s.Data["qq"] = NormalizeMention(s.Data["qq"])
			s.Data["name"] = CleanName(s.Data["name"])
			if s.Data["qq"] == p.Account {
				m.Mentioned = true
			}
		}
		if s.Type == "reply" && m.ReplyID == "" {
			var id ID
			if id.UnmarshalJSON([]byte(strconv.Quote(s.Data["id"]))) == nil && id.ValidMessage() {
				m.ReplyID = string(id)
			}
		}
		m.Segments = append(m.Segments, s)
	}
	if m.Kind == "group" && !m.Mentioned {
		if p.TrialGroup != "" && m.Group != p.TrialGroup {
			return Message{}, "not_trial_group"
		}
		m.Observed = true
	}
	m.Anonymous = e.SubType == "anonymous" || (len(e.Anonymous) > 0 && !bytes.Equal(bytes.TrimSpace(e.Anonymous), []byte("null")))
	if m.Anonymous {
		m.Actor = "anonymous"
		m.DisplayName = "匿名群友"
	}
	m.Text = text.String()
	sum := sha256.Sum256([]byte(m.ThreadKey + ":message:" + m.MessageID))
	m.DedupKey = hex.EncodeToString(sum[:])
	return m, ""
}

// SegmentKeys is the common protocol whitelist for ingress and forwarded nodes.
var SegmentKeys = map[string][]string{"text": {"text"}, "at": {"qq", "name"}, "reply": {"id"}, "forward": {"id"}, "image": {"file", "file_id", "url", "sub_type", "type", "emoji_id", "emoji_package_id", "key", "summary"}, "file": {"id", "file_id", "name", "size"}, "face": {"id"}, "mface": {"emoji_id", "emoji_package_id", "key", "url", "summary"}, "record": {}, "video": {}}

func ForwardID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 256 || strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return ""
	}
	return id
}

// NormalizeMention accepts only all or a positive decimal QQ number.
// Display names never participate in admission or identity checks.
func NormalizeMention(value string) string {
	value = strings.TrimSpace(value)
	if value == "all" {
		return value
	}
	if value == "" || strings.IndexFunc(value, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return ""
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n <= 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

func CleanName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
	runes := []rune(strings.TrimSpace(name))
	return string(runes[:min(len(runes), 40)])
}

const FixedReply = "收到！我已经收到你的消息，聊天功能还在准备中。"

// Temporary sessions are normalized and isolated, but cannot be safely routed
// with the portable OneBot 11 private-send API. They remain receive-only in A2.
func (p Policy) CanSend(kind, group string) bool {
	return kind == "dm" || kind == "group" && !p.DisabledGroups[group]
}

func TextReply(m Message, text string) (string, map[string]any) {
	segments := []Segment{{Type: "text", Data: map[string]string{"text": text}}}
	if m.Kind == "group" {
		return "send_group_msg", map[string]any{"group_id": json.Number(m.Group), "message": segments}
	}
	return "send_private_msg", map[string]any{"user_id": json.Number(m.Actor), "message": segments}
}

// ParseSegments accepts OneBot arrays or literal text, retaining only protocol fields.
func ParseSegments(raw json.RawMessage) ([]Segment, error) {
	var parts []struct {
		Type string                     `json:"type"`
		Data map[string]json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		var text string
		if json.Unmarshal(raw, &text) != nil {
			return nil, fmt.Errorf("invalid OneBot message segments")
		}
		parts = append(parts, struct {
			Type string                     `json:"type"`
			Data map[string]json.RawMessage `json:"data"`
		}{"text", map[string]json.RawMessage{"text": raw}})
	}
	if len(parts) == 0 || len(parts) > 128 {
		return nil, fmt.Errorf("invalid OneBot message segments")
	}
	result := make([]Segment, 0, len(parts))
	for _, part := range parts {
		// Only Normalize may create this internal segment.
		if part.Type == "bilibili_video" {
			continue
		}
		s := Segment{Type: part.Type, Data: map[string]string{}}
		// Keep only protocol fields needed for context and future media inspection.
		// JSON is accepted only at ingress. Forwarded nodes must not expose
		// opaque card data through the shared segment whitelist.
		keys := SegmentKeys[part.Type]
		if part.Type == "json" {
			keys = []string{"data"}
		}
		for _, k := range keys {
			raw, ok := part.Data[k]
			if !ok {
				continue
			}
			var value string
			if json.Unmarshal(raw, &value) != nil {
				var n json.Number
				if json.Unmarshal(raw, &n) != nil {
					continue
				}
				value = n.String()
			}
			if part.Type == "json" && (len(value) > 32<<10 || !json.Valid([]byte(value))) {
				continue
			}
			s.Data[k] = value
		}
		if part.Type == "forward" {
			if id := ForwardID(s.Data["id"]); id != "" {
				s.Data["id"] = id
			} else {
				delete(s.Data, "id")
			}
		}
		result = append(result, s)
	}
	return result, nil
}
