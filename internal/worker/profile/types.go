// Package profile maintains the bot's appearance and public social presence.
// It has no access to chat turns or private conversation context.
package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
)

type Config struct {
	AvatarEnabled       bool `json:"avatar_enabled"`
	LongNickEnabled     bool `json:"longnick_enabled"`
	OnlineEnabled       bool `json:"online_enabled"`
	QQProfileEnabled    bool `json:"qq_profile_enabled"`
	QzoneProfileEnabled bool `json:"qzone_profile_enabled"`
	PostEnabled         bool `json:"post_enabled"`
	BrowseEnabled       bool `json:"browse_enabled"`
	LikeEnabled         bool `json:"like_enabled"`
	CommentEnabled      bool `json:"comment_enabled"`
	AvatarHours         int  `json:"avatar_hours"`
	LongNickHours       int  `json:"longnick_hours"`
	OnlineHours         int  `json:"online_hours"`
	QQProfileHours      int  `json:"qq_profile_hours"`
	QzoneProfileHours   int  `json:"qzone_profile_hours"`
	PostDailyLimit      int  `json:"post_daily_limit"`
	LikeDailyLimit      int  `json:"like_daily_limit"`
	CommentDailyLimit   int  `json:"comment_daily_limit"`
	DelayMinMinutes     int  `json:"delay_min_minutes"`
	DelayMaxMinutes     int  `json:"delay_max_minutes"`
	ActiveStartHour     int  `json:"active_start_hour"`
	ActiveEndHour       int  `json:"active_end_hour"`
}

func (c Config) Validate() error {
	// time.Duration stores nanoseconds; keep operator-supplied hours representable.
	for _, field := range []struct {
		name  string
		hours int
	}{{"头像", c.AvatarHours}, {"个签", c.LongNickHours}, {"在线状态", c.OnlineHours}, {"个人资料", c.QQProfileHours}, {"空间资料", c.QzoneProfileHours}} {
		if field.hours < 1 || field.hours > int((1<<63-1)/int64(time.Hour)) {
			return fmt.Errorf("%s间隔须为1至%d小时", field.name, int((1<<63-1)/int64(time.Hour)))
		}
	}
	if c.PostDailyLimit < 1 || c.PostDailyLimit > 10 {
		return errors.New("每日说说上限须为1至10条")
	}
	if c.LikeDailyLimit < 1 || c.LikeDailyLimit > 50 {
		return errors.New("每日点赞上限须为1至50次")
	}
	if c.CommentDailyLimit < 1 || c.CommentDailyLimit > 20 {
		return errors.New("每日评论上限须为1至20条")
	}
	if c.DelayMinMinutes < 0 || c.DelayMinMinutes > 120 {
		return errors.New("互动延迟下限须为0至120分钟")
	}
	if c.DelayMaxMinutes < c.DelayMinMinutes || c.DelayMaxMinutes > 120 {
		return errors.New("互动延迟上限须不小于下限，且不超过120分钟")
	}
	if c.ActiveStartHour < 0 || c.ActiveStartHour > 23 {
		return errors.New("作息开始须为0至23时")
	}
	if c.ActiveEndHour < 0 || c.ActiveEndHour > 24 {
		return errors.New("作息结束须为0至24时")
	}
	if c.ActiveStartHour == c.ActiveEndHour {
		return errors.New("作息起止不能相同")
	}
	return nil
}
func (c Config) InWindow(now time.Time) bool {
	h := now.In(time.FixedZone("Asia/Shanghai", 8*3600)).Hour()
	if c.ActiveStartHour < c.ActiveEndHour {
		return h >= c.ActiveStartHour && h < c.ActiveEndHour
	}
	return h >= c.ActiveStartHour || h < c.ActiveEndHour
}
func Module(action string) string {
	switch action {
	case "set_qq_avatar", "set_self_longnick", "set_qq_profile", "set_diy_online_status":
		return "profile"
	case "set_qzone_profile", "send_qzone_msg", "get_qzone_feeds", "like_qzone", "comment_qzone", "qzone_interact":
		return "qzone"
	}
	return ""
}
func (c Config) Limits(action string) (enabled bool, interval time.Duration, daily int) {
	hours := 0
	switch action {
	case "set_qq_avatar":
		enabled, hours = c.AvatarEnabled, c.AvatarHours
	case "set_self_longnick":
		enabled, hours = c.LongNickEnabled, c.LongNickHours
	case "set_qq_profile":
		enabled, hours = c.QQProfileEnabled, c.QQProfileHours
	case "set_diy_online_status":
		enabled, hours = c.OnlineEnabled, c.OnlineHours
	case "set_qzone_profile":
		enabled, hours = c.QzoneProfileEnabled, c.QzoneProfileHours
	case "send_qzone_msg":
		enabled, daily = c.PostEnabled, c.PostDailyLimit
	case "get_qzone_feeds":
		enabled, hours = c.BrowseEnabled, 1
	case "like_qzone":
		enabled, daily = c.LikeEnabled, c.LikeDailyLimit
	case "comment_qzone":
		enabled, daily = c.CommentEnabled, c.CommentDailyLimit
	case "qzone_interact":
		enabled = c.BrowseEnabled && (c.LikeEnabled || c.CommentEnabled)
	}
	return enabled, time.Duration(hours) * time.Hour, daily
}

type Request struct {
	Action   string          `json:"action"`
	Params   json.RawMessage `json:"params"`
	DedupKey string          `json:"dedup_key,omitempty"`
}
type Action struct {
	ID        int64           `json:"id"`
	Module    string          `json:"module"`
	Action    string          `json:"action"`
	Origin    string          `json:"origin"`
	PluginID  *string         `json:"plugin_id"`
	TargetUin string          `json:"target_uin"`
	RefTID    string          `json:"ref_tid"`
	Summary   string          `json:"payload_summary"`
	Params    json.RawMessage `json:"-"`
	State     string          `json:"state"`
	ErrorCode string          `json:"error_code"`
	ErrorText string          `json:"error_text"`
	PlannedAt time.Time       `json:"planned_at"`
	DoneAt    *time.Time      `json:"done_at"`
}
type Breaker struct {
	Module   string     `json:"module"`
	State    string     `json:"state"`
	Failures int        `json:"consecutive_failures"`
	OpenedAt *time.Time `json:"opened_at"`
	Reason   string     `json:"reason"`
}
type Material struct {
	AllowedActions []string      `json:"allowed_actions,omitempty"`
	Versions       []FactVersion `json:"-"`
	Self           []string      `json:"bot_public"`
	Friend         []string      `json:"friend_chat_shareable"`
	Images         []string      `json:"images"`
}
type FactVersion struct{ ID, Revision int64 }
type Decision struct {
	Action string          `json:"action"`
	Params json.RawMessage `json:"params"`
}
type Repository interface {
	ProfileConfig(context.Context) (Config, error)
	PlanProfile(context.Context, string, time.Time) error
	ClaimProfile(context.Context, string, time.Time) (Action, bool, error)
	ProfileMaterial(context.Context, string) (Material, error)
	ProfileMaterialCurrent(context.Context, []FactVersion) (bool, error)
	ProfileFriend(context.Context, string) (bool, error)
	PlanQzoneFeed(context.Context, napcat.QzoneFeed, time.Time) error
	ReserveProfile(context.Context, Action, time.Time) (bool, error)
	ResolveProfileImages(context.Context, json.RawMessage) (json.RawMessage, error)
	FinishProfile(context.Context, Action, string, string, bool, time.Time) (bool, error)
}

// Normalize restricts the wire surface to documented native parameters. It is
// shared by admin, plugin and model results, so none can bypass the cloud gate.
func Normalize(r Request) (Request, error) {
	if len(r.DedupKey) > 128 {
		return r, errors.New("幂等键最多128字节")
	}
	var p any
	switch r.Action {
	case "set_qq_avatar":
		p = &napcat.AvatarParams{}
	case "set_self_longnick":
		p = &napcat.LongNickParams{}
	case "set_qq_profile":
		p = &napcat.QQProfileParams{}
	case "set_diy_online_status":
		p = &napcat.OnlineStatusParams{}
	case "set_qzone_profile":
		p = &napcat.QzoneProfileParams{}
	case "send_qzone_msg":
		p = &napcat.QzonePostParams{}
	case "get_qzone_feeds":
		p = &napcat.QzoneFeedsParams{}
	case "like_qzone":
		p = &napcat.QzoneLikeParams{}
	case "comment_qzone":
		p = &napcat.QzoneCommentParams{}
	default:
		return r, errors.New("未知形象或空间 Action")
	}
	if json.Unmarshal(r.Params, p) != nil {
		return r, errors.New("Action 参数无效")
	}
	valid := true
	images := []string{}
	switch v := p.(type) {
	case *napcat.AvatarParams:
		valid = v.File != ""
		images = append(images, v.File)
	case *napcat.LongNickParams:
		valid = strings.TrimSpace(v.LongNick) != "" && len([]rune(v.LongNick)) <= 200
	case *napcat.QQProfileParams:
		valid = strings.TrimSpace(v.Nickname) != "" && len([]rune(v.Nickname)) <= 100 && (v.Sex == nil || *v.Sex >= 0 && *v.Sex <= 2)
	case *napcat.OnlineStatusParams:
		valid = v.FaceID != "" && v.FaceType != "" && v.Wording != "" && len([]rune(v.Wording)) <= 200
	case *napcat.QzoneProfileParams:
		valid = (v.Name != nil || v.Description != nil)
	case *napcat.QzonePostParams:
		if v.UGCRight == 0 {
			v.UGCRight = 4
		}
		if v.TargetUins == nil {
			v.TargetUins = []string{}
		}
		valid = strings.TrimSpace(v.Content) != "" && len([]rune(v.Content)) <= 2000
		switch v.UGCRight {
		case 1, 4, 16, 64, 128:
		default:
			valid = false
		}
		for _, uin := range v.TargetUins {
			valid = valid && qq.ID(uin).Positive()
		}
		images = v.Images
	case *napcat.QzoneFeedsParams:
		if v.PageNum == 0 {
			v.PageNum = 1
		}
		if v.Count == 0 {
			v.Count = 10
		}
		valid = v.PageNum > 0 && v.Count > 0 && v.Count <= 20
	case *napcat.QzoneLikeParams:
		valid = v.TID != "" && qq.ID(v.TargetUin).Positive()
	case *napcat.QzoneCommentParams:
		valid = v.TID != "" && qq.ID(v.TargetUin).Positive() && strings.TrimSpace(v.Content) != "" && len([]rune(v.Content)) <= 1000 && ((v.CommentID == "") == (v.CommentUin == ""))
		images = v.Images
	}
	if !valid {
		return r, errors.New("Action 必填参数或范围无效")
	}
	if len(images) > 6 {
		return r, errors.New("最多6张图")
	}
	for _, img := range images {
		if strings.HasPrefix(img, "profile-asset:") {
			if _, e := AssetID(img); e == nil {
				continue
			}
		}
		if e := (qq.ForwardRequest{Kind: "dm", TargetID: "1", Nodes: []qq.ForwardNode{{Text: "素材", Images: []string{img}}}}).Validate(); e != nil {
			return r, e
		}
	}
	r.Params, _ = json.Marshal(p)
	return r, nil
}
func AssetID(s string) (int64, error) {
	var id int64
	_, e := fmt.Sscanf(s, "profile-asset:%d", &id)
	if e != nil || id <= 0 || s != fmt.Sprintf("profile-asset:%d", id) {
		return 0, errors.New("素材编号无效")
	}
	return id, nil
}
