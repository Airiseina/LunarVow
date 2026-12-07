package napcat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"lunarvow/internal/qq"
)

type ActionSender interface {
	Send(context.Context, string, map[string]any, string) (Response, bool, error)
}

// ActionError retains diagnostics for classification. Error deliberately omits
// upstream wording, which can contain cookies, URLs or submitted content.
type ActionError struct {
	Action           string
	Retcode          int
	Wording, Message string
}

func (e *ActionError) Error() string {
	return fmt.Sprintf("napcat %s rejected (%d)", e.Action, e.Retcode)
}
func IsRiskControlError(err error) bool {
	var e *ActionError
	if !errors.As(err, &e) {
		return false
	}
	if e.Retcode == 429 || e.Retcode == 401 || e.Retcode == 403 {
		return true
	}
	s := strings.ToLower(e.Wording + " " + e.Message)
	for _, term := range []string{"风控", "操作频繁", "频率", "频控", "风险", "登录失效", "登录过期", "未登录", "cookie", "skey", "rate limit", "too frequent", "risk control", "not logged in", "login expired"} {
		if strings.Contains(s, term) {
			return true
		}
	}
	return false
}

func CallAction(ctx context.Context, sender ActionSender, action string, params any, echo string) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	var values map[string]any
	if err = json.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	r, _, err := sender.Send(ctx, action, values, echo)
	if err != nil {
		return nil, err
	}
	if !r.OK() {
		code := -1
		if r.Retcode != nil {
			code = *r.Retcode
		}
		return nil, &ActionError{Action: action, Retcode: code, Wording: r.Wording, Message: r.Message}
	}
	return r.Data, nil
}

type AvatarParams struct {
	File string `json:"file"`
}
type LongNickParams struct {
	LongNick string `json:"longNick"`
}
type QQProfileParams struct {
	Nickname     string  `json:"nickname"`
	PersonalNote *string `json:"personal_note,omitempty"`
	Sex          *int    `json:"sex,omitempty"`
}
type OnlineStatusParams struct {
	FaceID   string `json:"face_id"`
	FaceType string `json:"face_type"`
	Wording  string `json:"wording"`
}
type QzoneProfileParams struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
}
type QzonePostParams struct {
	Content    string   `json:"content"`
	Images     []string `json:"images,omitempty"`
	UGCRight   int      `json:"ugc_right"`
	TargetUins []string `json:"target_uins"`
}
type QzoneFeedsParams struct {
	PageNum int    `json:"page_num"`
	Count   int    `json:"count"`
	Cursor  string `json:"cursor,omitempty"`
}
type QzoneLikeParams struct {
	TID       string `json:"tid"`
	TargetUin string `json:"target_uin"`
	Abstime   int64  `json:"abstime"`
}
type QzoneCommentParams struct {
	Abstime    int64    `json:"abstime"`
	TID        string   `json:"tid"`
	TargetUin  string   `json:"target_uin"`
	Content    string   `json:"content"`
	Images     []string `json:"images,omitempty"`
	CommentID  string   `json:"comment_id,omitempty"`
	CommentUin string   `json:"comment_uin,omitempty"`
}

// SnowLuma format uses uin for the owner in the feed response; actions use target_uin.
type QzoneFeed struct {
	Uin     qq.ID    `json:"uin"`
	TID     string   `json:"tid"`
	Content string   `json:"content"`
	Abstime int64    `json:"abstime"`
	Images  []string `json:"images,omitempty"`
}

func (f *QzoneFeed) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if fields == nil {
		return errors.New("invalid qzone feed")
	}
	*f = QzoneFeed{}
	value := func(keys ...string) json.RawMessage {
		for _, k := range keys {
			if v := fields[k]; len(v) > 0 && string(v) != "null" && string(v) != `""` {
				return v
			}
		}
		return nil
	}
	owner := value("uin", "target_uin", "user_id", "opuin", "hostuin")
	if owner == nil {
		var user struct {
			Uin    json.RawMessage `json:"uin"`
			UserID json.RawMessage `json:"user_id"`
		}
		_ = json.Unmarshal(fields["user"], &user)
		for _, candidate := range []json.RawMessage{user.Uin, user.UserID} {
			trimmed := bytes.TrimSpace(candidate)
			if len(trimmed) > 0 && string(trimmed) != "null" && string(trimmed) != `""` {
				owner = trimmed
				break
			}
		}
	}
	if owner != nil {
		if err := json.Unmarshal(owner, &f.Uin); err != nil {
			return err
		}
	}
	if v := value("tid", "cellid", "cell_id", "key", "feed_id"); v != nil {
		if json.Unmarshal(v, &f.TID) != nil {
			var n json.Number
			if err := json.Unmarshal(v, &n); err != nil {
				return err
			}
			f.TID = n.String()
		}
	}
	if v := value("content", "text", "summary"); v != nil {
		if err := json.Unmarshal(v, &f.Content); err != nil {
			return err
		}
	}
	for _, key := range []string{"abstime", "created_time", "createtime", "create_time", "createTime", "time"} {
		if v := value(key); v != nil {
			if ts := qzoneTimestamp(v); ts > 0 {
				f.Abstime = ts
				break
			}
		}
	}
	if v := value("images", "pics", "pic"); v != nil {
		var items []json.RawMessage
		if json.Unmarshal(v, &items) == nil {
			for _, item := range items {
				var img string
				if json.Unmarshal(item, &img) != nil {
					var obj map[string]json.RawMessage
					if json.Unmarshal(item, &obj) != nil {
						continue
					}
					for _, key := range []string{"url", "url1", "url2", "smallurl", "pic_url"} {
						if json.Unmarshal(obj[key], &img) == nil && img != "" {
							break
						}
					}
				}
				if img != "" {
					f.Images = append(f.Images, img)
				}
			}
		}
	}
	return nil
}
func qzoneTimestamp(raw json.RawMessage) int64 {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		text = string(raw)
	}
	text = strings.TrimSpace(text)
	if n, e := strconv.ParseInt(text, 10, 64); e == nil {
		if n > 1e12 {
			n /= 1000
		}
		return n
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02 15:04", "2006/01/02 15:04:05", "2006/01/02 15:04", "2006-01-02"} {
		if t, e := time.ParseInLocation(layout, text, time.FixedZone("Asia/Shanghai", 8*3600)); e == nil {
			return t.Unix()
		}
	}
	// Relative or otherwise unknown dates must not be invented from today's date.
	return 0
}

type QzoneFeeds struct {
	Feeds      []QzoneFeed `json:"feeds"`
	HasMore    bool        `json:"has_more"`
	NextCursor string      `json:"next_cursor"`
	Skipped    int         `json:"-"`
}

func (f *QzoneFeeds) UnmarshalJSON(raw []byte) error {
	*f = QzoneFeeds{Feeds: []QzoneFeed{}}
	var items []json.RawMessage
	found := false
	for range 2 {
		raw = bytes.TrimSpace(raw)
		if len(raw) > 0 && raw[0] == '[' {
			if json.Unmarshal(raw, &items) == nil {
				found = true
			}
			break
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return err
		}
		_ = json.Unmarshal(fields["has_more"], &f.HasMore)
		_ = json.Unmarshal(fields["next_cursor"], &f.NextCursor)
		nullList := false
		for _, key := range []string{"feeds", "items", "list", "msglist"} {
			v, exists := fields[key]
			if !exists {
				continue
			}
			trimmed := bytes.TrimSpace(v)
			if string(trimmed) == "null" {
				nullList = true
				continue
			}
			if len(trimmed) > 0 && json.Unmarshal(trimmed, &items) == nil {
				found = true
				break
			}
		}
		if !found && nullList {
			found = true
		}
		if found {
			break
		}
		raw = fields["data"]
		if len(raw) == 0 {
			break
		}
	}
	if !found {
		return errors.New("qzone_feed_list_missing")
	}
	for _, item := range items {
		var feed QzoneFeed
		if json.Unmarshal(item, &feed) != nil {
			f.Skipped++
			continue
		}
		f.Feeds = append(f.Feeds, feed)
	}
	return nil
}

type QzoneMsgListParams struct {
	TargetUin string `json:"target_uin"`
	Pos       int    `json:"pos"`
	Num       int    `json:"num"`
}

func (c *Client) GetQzoneMsgList(ctx context.Context, p QzoneMsgListParams, echo string) (QzoneFeeds, error) {
	raw, e := CallAction(ctx, c, "get_qzone_msg_list", p, echo)
	var out QzoneFeeds
	if e == nil {
		e = json.Unmarshal(raw, &out)
	}
	return out, e
}

func (c *Client) SetQQAvatar(ctx context.Context, p AvatarParams, echo string) error {
	_, e := CallAction(ctx, c, "set_qq_avatar", p, echo)
	return e
}
func (c *Client) SetSelfLongNick(ctx context.Context, p LongNickParams, echo string) error {
	_, e := CallAction(ctx, c, "set_self_longnick", p, echo)
	return e
}
func (c *Client) SetQQProfile(ctx context.Context, p QQProfileParams, echo string) error {
	_, e := CallAction(ctx, c, "set_qq_profile", p, echo)
	return e
}
func (c *Client) SetDIYOnlineStatus(ctx context.Context, p OnlineStatusParams, echo string) error {
	_, e := CallAction(ctx, c, "set_diy_online_status", p, echo)
	return e
}
func (c *Client) SetQzoneProfile(ctx context.Context, p QzoneProfileParams, echo string) error {
	_, e := CallAction(ctx, c, "set_qzone_profile", p, echo)
	return e
}
func (c *Client) SendQzoneMsg(ctx context.Context, p QzonePostParams, echo string) error {
	_, e := CallAction(ctx, c, "send_qzone_msg", p, echo)
	return e
}
func (c *Client) GetQzoneFeeds(ctx context.Context, p QzoneFeedsParams, echo string) (QzoneFeeds, error) {
	raw, e := CallAction(ctx, c, "get_qzone_feeds", p, echo)
	var out QzoneFeeds
	if e == nil {
		e = json.Unmarshal(raw, &out)
	}
	return out, e
}
func (c *Client) LikeQzone(ctx context.Context, p QzoneLikeParams, echo string) error {
	_, e := CallAction(ctx, c, "like_qzone", p, echo)
	return e
}
func (c *Client) CommentQzone(ctx context.Context, p QzoneCommentParams, echo string) error {
	_, e := CallAction(ctx, c, "comment_qzone", p, echo)
	return e
}
