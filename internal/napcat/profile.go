package napcat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	type feed QzoneFeed
	var v struct {
		feed
		TargetUin qq.ID `json:"target_uin"`
		Time      int64 `json:"time"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	*f = QzoneFeed(v.feed)
	if f.Uin == "" {
		f.Uin = v.TargetUin
	}
	if f.Abstime == 0 {
		f.Abstime = v.Time
	}
	return nil
}

type QzoneFeeds struct {
	Feeds      []QzoneFeed `json:"feeds"`
	HasMore    bool        `json:"has_more"`
	NextCursor string      `json:"next_cursor"`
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
