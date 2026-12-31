package profile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"
	"lunarvow/internal/jsonobject"
	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
	"lunarvow/internal/telemetry"
	"lunarvow/internal/worker/surf"
)

type Client interface {
	napcat.ActionSender
	FriendIDs(context.Context) ([]string, error)
}
type Review struct {
	Score       int    `json:"score"`
	Description string `json:"description"`
}
type Worker struct {
	Wake         func(string)
	Repo         Repository
	Client       Client
	Decide       func(context.Context, string, json.RawMessage, Material) (Decision, error)
	ReviewAvatar func(context.Context, string) (Review, error)
	Notify       func(context.Context, string) error
	Now          func() time.Time
}

func (w Worker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// Each module is called from its own goroutine and has its own bounded context.
func (w Worker) Tick(ctx context.Context, module string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if err := w.Repo.PlanProfile(ctx, module, w.now()); err != nil {
		return err
	}
	for range 20 {
		a, ok, e := w.Repo.ClaimProfile(ctx, module, w.now())
		if e != nil {
			return e
		}
		if !ok {
			return nil
		}
		work, span := telemetry.Root(ctx, "scheduler."+module, "profile", attribute.String("operation", a.Action), attribute.Int64("profile_action_id", a.ID))
		e = w.execute(work, a)
		telemetry.End(span, e, "profile_action_failed")
		if e != nil {
			return e
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}
func (w Worker) finish(ctx context.Context, a Action, state, code string, risk bool) error {
	span := oteltrace.SpanFromContext(ctx)
	span.SetAttributes(attribute.String("outcome", state))
	if state == "failed" {
		telemetry.Fail(span, code, "")
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	opened, err := w.Repo.FinishProfile(save, a, state, code, risk, w.now())
	if err == nil && opened && w.Notify != nil {
		alert, stop := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer stop()
		err = w.Notify(alert, fmt.Sprintf("%s 子模块已因接口风险或连续失败暂停，请在「形象与空间」检查后手动恢复。聊天和另一子模块继续运行。", a.Module))
	}
	return err
}
func (w Worker) execute(ctx context.Context, a Action) error {
	call, stop := context.WithTimeout(ctx, 150*time.Second)
	defer stop()
	var versions []FactVersion
	var wire json.RawMessage
	avatarReviewed := false
	// The first gate prevents model calls for disabled, exhausted or revoked work.
	allowed, err := w.Repo.ReserveProfile(call, a, w.now())
	if err != nil || !allowed {
		return err
	}

	if a.Mode == "ai" && (a.Action == "like_qzone" || a.Action == "comment_qzone" || a.Action == "qzone_interact") {
		var selected napcat.QzoneFeed
		_ = json.Unmarshal(a.Params, &selected)
		feed, ok, e := w.Repo.RecentQzoneFeed(call, string(selected.Uin), selected.TID)
		if e != nil {
			return w.finish(ctx, a, "failed", "material_unavailable", false)
		}
		if !ok {
			if _, e = w.fetchFeeds(call, a); e != nil {
				return w.finishActionFailure(ctx, a, e, "invalid_feeds")
			}
			feed, ok, e = w.Repo.RecentQzoneFeed(call, string(selected.Uin), selected.TID)
			if e != nil {
				return w.finish(ctx, a, "failed", "material_unavailable", false)
			}
		}
		if !ok {
			return w.finish(ctx, a, "skipped", "no_friend_feed", false)
		}
		a.TargetUin, a.RefTID = string(feed.Uin), feed.TID
		a.Params, _ = json.Marshal(feed)
	}
	if a.TargetUin != "" {
		ok, e := w.friend(call, a.TargetUin)
		if e != nil {
			return w.finish(ctx, a, "failed", "friend_lookup_failed", false)
		}
		if !ok {
			return w.finish(ctx, a, "skipped", "ineligible_friend", false)
		}
	}
	if a.Action == "get_qzone_feeds" && string(a.Params) == "{}" {
		a.Params, _ = json.Marshal(napcat.QzoneFeedsParams{PageNum: 1, Count: 10})
	}
	var postParams map[string]json.RawMessage
	generatePost := false
	if a.Action == "send_qzone_msg" && json.Unmarshal(a.Params, &postParams) == nil && postParams != nil {
		var content string
		// An explicit empty caption with images is a finished image-only post.
		var images []string
		_ = json.Unmarshal(postParams["images"], &images)
		generatePost = json.Unmarshal(postParams["content"], &content) == nil && strings.TrimSpace(content) == "" && (content != "" || len(images) == 0)
		if _, exists := postParams["content"]; !exists {
			generatePost = true
		}
	}
	if a.Action == "qzone_interact" || a.Mode == "ai" && a.Action != "get_qzone_feeds" || a.Mode != "direct" && (string(a.Params) == "{}" || generatePost) {
		material, e := w.Repo.ProfileMaterial(call, a.TargetUin)
		if e != nil {
			return w.finish(ctx, a, "failed", "material_unavailable", false)
		}
		if a.Action == "set_qq_avatar" {
			var requested napcat.AvatarParams
			_ = json.Unmarshal(a.Params, &requested)
			if requested.File != "" {
				material.AvatarCandidates = []string{requested.File}
			}
			if len(material.AvatarCandidates) == 0 {
				return w.finish(ctx, a, "skipped", "no_avatar_candidate", false)
			}

			cfg, e := w.Repo.ProfileConfig(call)
			if e != nil {
				return w.finish(ctx, a, "failed", "config_unavailable", false)
			}

			scored := false
			visionFailure := ""
			localFailure := ""
			for _, image := range material.AvatarCandidates[:min(5, len(material.AvatarCandidates))] {
				params, _ := json.Marshal(napcat.AvatarParams{File: image})
				candidate, e := Normalize(Request{Action: a.Action, Params: params})
				if e != nil {
					localFailure = "invalid_parameters"
					continue
				}
				candidateWire, e := w.Repo.ResolveProfileImages(call, candidate.Params)
				if e != nil {
					localFailure = "asset_unavailable"
					continue
				}
				var p napcat.AvatarParams
				_ = json.Unmarshal(candidateWire, &p)
				review, cached := material.AvatarReviews[image]
				if !cached || review.Score < cfg.AvatarMinScore {
					if w.ReviewAvatar == nil {
						visionFailure = "vision_unavailable"
						continue
					}
					review, e = w.ReviewAvatar(call, p.File)
				}
				if e != nil {
					visionFailure = avatarReviewCode(e)
					continue
				}
				scored = true
				if review.Score < cfg.AvatarMinScore || review.Score > 10 {
					continue
				}
				a.Params, wire = candidate.Params, candidateWire
				a.Summary = avatarSummary(review.Description)
				avatarReviewed = true
				break
			}
			if !avatarReviewed {
				if visionFailure != "" {
					return w.finish(ctx, a, "skipped", visionFailure, false)
				}
				if !scored && localFailure != "" {
					return w.finish(ctx, a, "failed", localFailure, false)
				}
				return w.finish(ctx, a, "skipped", "avatar_taste_low", false)
			}
		} else {
			if a.Action == "qzone_interact" {
				material.AllowedActions = []string{}
				cfg, e := w.Repo.ProfileConfig(call)
				if e != nil {
					return w.finish(ctx, a, "failed", "config_unavailable", false)
				}
				if cfg.LikeEnabled {
					material.AllowedActions = append(material.AllowedActions, "like_qzone")
				}
				if cfg.CommentEnabled {
					material.AllowedActions = append(material.AllowedActions, "comment_qzone")
				}

			}
			if w.Decide == nil {
				return w.finish(ctx, a, "skipped", "model_unavailable", false)
			}
			versions = material.Versions
			decisionParams := a.Params
			if a.Action == "send_qzone_msg" {
				// Caller-selected recipients and private drafts stay on the wire side.
				var post napcat.QzonePostParams
				if json.Unmarshal(a.Params, &post) != nil || !PublicQzonePost(post) && (post.Content != "" || len(post.TargetUins) != 0) {
					decisionParams = json.RawMessage(`{}`)
				}
			}
			decision, e := w.Decide(call, a.Action, decisionParams, material)
			if e != nil {
				return w.finish(ctx, a, "failed", "decision_failed", false)
			}

			if a.Action == "send_qzone_msg" && decision.Action == a.Action && decision.FeedID > 0 {
				for _, f := range material.Feeds {
					if f.ID == decision.FeedID {
						a.FeedID = f.ID
						break
					}
				}
			}
			if a.Action == "qzone_interact" {
				var feed napcat.QzoneFeed
				_ = json.Unmarshal(a.Params, &feed)
				a.FeedTime = feed.Abstime
				a.DMFollowup = decision.DMFollowup
				if len(material.AllowedActions) == 0 {
					decision.Action = "skip"
				}
			}
			if decision.Action == "skip" || decision.Action == "" {
				if a.DMFollowup != nil && len(versions) > 0 {
					current, e := w.Repo.ProfileMaterialCurrent(call, versions)
					if e != nil || !current {
						a.DMFollowup = nil
					}
				}
				// A skip decision may still carry a public-feed followup; recheck hot admission first.
				if a.DMFollowup != nil {
					allowed, e := w.Repo.ReserveProfile(call, a, w.now())
					if e != nil || !allowed {
						return e
					}
				}
				return w.finish(ctx, a, "skipped", "chose_silence", false)
			}
			if a.Action == "qzone_interact" || a.Mode == "ai" && (a.Action == "like_qzone" || a.Action == "comment_qzone") {
				if a.Action != "qzone_interact" && decision.Action != a.Action {
					return w.finish(ctx, a, "failed", "invalid_decision", false)
				}
				if decision.Action != "like_qzone" && decision.Action != "comment_qzone" {
					return w.finish(ctx, a, "failed", "invalid_decision", false)
				}
				// The model chooses engagement, never the recipient or post identity.
				var p map[string]any
				if decision.Action == "like_qzone" && (len(bytes.TrimSpace(decision.Params)) == 0 || string(bytes.TrimSpace(decision.Params)) == "null") {
					p = map[string]any{}
				} else if json.Unmarshal(decision.Params, &p) != nil || p == nil {
					return w.finish(ctx, a, "failed", "invalid_decision", false)
				}
				p["tid"], p["target_uin"] = a.RefTID, a.TargetUin
				if decision.Action == "like_qzone" {
					var f napcat.QzoneFeed
					_ = json.Unmarshal(a.Params, &f)
					p["abstime"] = f.Abstime
				} else {
					delete(p, "abstime")
				}
				delete(p, "comment_id")
				delete(p, "comment_uin")
				decision.Params, _ = json.Marshal(p)
			} else if decision.Action != a.Action {
				return w.finish(ctx, a, "failed", "invalid_decision", false)
			} else if generatePost || a.Action == "send_qzone_msg" && a.Mode == "ai" {
				var p map[string]json.RawMessage
				if json.Unmarshal(decision.Params, &p) != nil || p == nil {
					return w.finish(ctx, a, "failed", "invalid_decision", false)
				}
				// Caller-selected visibility and recipients belong to the request.
				for _, key := range []string{"ugc_right", "target_uins"} {
					if value, exists := postParams[key]; exists {
						p[key] = value
					}
				}
				var images []string
				if json.Unmarshal(postParams["images"], &images) == nil && len(images) > 0 {
					p["images"] = postParams["images"]
				}
				decision.Params, _ = json.Marshal(p)
			}
			a.Action, a.Params = decision.Action, decision.Params
		}
	}
	r, err := Normalize(Request{Action: a.Action, Params: a.Params})
	if err != nil {
		return w.finish(ctx, a, "failed", "invalid_parameters", false)
	}
	a.Params = r.Params
	// Resolve assets before vision and NapCat, outside all database transactions.
	if wire == nil {
		wire, err = w.Repo.ResolveProfileImages(call, a.Params)
		if err != nil {
			return w.finish(ctx, a, "failed", "asset_unavailable", false)
		}
	}

	if a.Action == "set_qq_avatar" && !avatarReviewed {
		material, e := w.Repo.ProfileMaterial(call, "")
		if e != nil {
			return w.finish(ctx, a, "failed", "material_unavailable", false)
		}
		cfg, e := w.Repo.ProfileConfig(call)
		if e != nil {
			return w.finish(ctx, a, "failed", "config_unavailable", false)
		}
		var ref napcat.AvatarParams
		_ = json.Unmarshal(a.Params, &ref)
		review, cached := material.AvatarReviews[ref.File]
		if !cached || review.Score < cfg.AvatarMinScore {
			if w.ReviewAvatar == nil {
				return w.finish(ctx, a, "skipped", "vision_unavailable", false)
			}
			var p napcat.AvatarParams
			_ = json.Unmarshal(wire, &p)
			review, e = w.ReviewAvatar(call, p.File)
		}
		if e != nil {
			return w.finish(ctx, a, "skipped", avatarReviewCode(e), false)
		}
		if review.Score < cfg.AvatarMinScore || review.Score > 10 {
			return w.finish(ctx, a, "skipped", "avatar_taste_low", false)
		}
		a.Summary = avatarSummary(review.Description)
	}

	// Recheck after generation: hot changes made during remote IO take effect.
	allowed, err = w.Repo.ReserveProfile(call, a, w.now())
	if err != nil || !allowed {
		return err
	}
	if a.TargetUin != "" {
		ok, e := w.friend(call, a.TargetUin)
		if e != nil {
			return w.finish(ctx, a, "failed", "friend_lookup_failed", false)
		}
		if !ok {
			return w.finish(ctx, a, "skipped", "ineligible_friend", false)
		}
	}
	if len(versions) > 0 {
		ok, e := w.Repo.ProfileMaterialCurrent(call, versions)
		if e != nil {
			return w.finish(ctx, a, "failed", "material_unavailable", false)
		}
		if !ok {
			return w.finish(ctx, a, "skipped", "material_changed", false)
		}
	}
	var params map[string]any
	_ = json.Unmarshal(wire, &params)
	data, err := napcat.CallAction(call, w.Client, a.Action, params, fmt.Sprintf("profile:%d", a.ID))
	if err != nil {
		return w.finishActionFailure(ctx, a, err, "napcat_failed")
	}

	if a.Action == "get_qzone_feeds" {
		summary, e := w.planFeeds(call, a, data)
		a.Summary = summary
		if e != nil {
			slog.WarnContext(ctx, "空间动态解析或规划失败", "code", "invalid_feeds")
			return w.finishActionFailure(ctx, a, e, "invalid_feeds")
		}
	}
	return w.finish(ctx, a, "done", "", false)
}
func (w Worker) friend(ctx context.Context, id string) (bool, error) {
	friends, e := w.Client.FriendIDs(ctx)
	if e != nil {
		return false, e
	}
	if !slices.Contains(friends, id) {
		return false, nil
	}
	return w.Repo.ProfileFriend(ctx, id)
}

func avatarReviewCode(err error) string {
	if jsonobject.Reason(err) == "vision_invalid_json" {
		return "vision_invalid_json"
	}
	return "vision_unavailable"
}

func avatarSummary(description string) string {
	if strings.TrimSpace(description) == "" {
		return "我换了新的QQ头像。"
	}
	return "我换了新的QQ头像：" + description
}

func (w Worker) fetchFeeds(ctx context.Context, a Action) (string, error) {
	raw, e := napcat.CallAction(ctx, w.Client, "get_qzone_feeds", napcat.QzoneFeedsParams{PageNum: 1, Count: 10}, fmt.Sprintf("profile:%d:feeds", a.ID))
	if e != nil {
		return "", e
	}
	return w.planFeeds(ctx, a, raw)
}
func (w Worker) planFeeds(ctx context.Context, a Action, raw json.RawMessage) (string, error) {
	friends, e := w.Client.FriendIDs(ctx)
	if e != nil {
		return "", e
	}
	eligible, planned, seen, recorded, total, extra, extraCalls, extraFailed, invalid := 0, 0, 0, 0, 0, 0, 0, 0, 0
	recordOnly := a.Mode == "ai" && (a.Action == "like_qzone" || a.Action == "comment_qzone" || a.Action == "qzone_interact")
	consume := func(result napcat.QzoneFeeds, owner string) error {
		invalid += result.Skipped
		for _, f := range result.Feeds {
			if owner != "" {
				f.Uin = qq.ID(owner)
			}
			if !f.Uin.Positive() || f.TID == "" || !slices.Contains(friends, string(f.Uin)) {
				continue
			}
			ok, e := w.Repo.ProfileFriend(ctx, string(f.Uin))
			if e != nil {
				return e
			}
			if !ok {
				continue
			}
			eligible++
			f.Content = qzoneContentExcerpt(f.Content)
			immediate := a.Mode == "ai" && a.Action == "get_qzone_feeds" && planned < 3
			var added bool
			if recordOnly {
				added, e = w.Repo.RecordQzoneFeed(ctx, f, w.now())
			} else {
				added, e = w.Repo.PlanQzoneFeed(ctx, f, w.now(), immediate)
			}
			if e != nil {
				return e
			}
			if added && recordOnly {
				recorded++
			} else if added {
				planned++
				if immediate && w.Wake != nil {
					w.Wake("qzone")
				}
			} else {
				seen++
			}
		}
		return nil
	}
	var result napcat.QzoneFeeds
	globalErr := json.Unmarshal(raw, &result)
	if globalErr != nil {
		logQzoneShape(ctx, "get_qzone_feeds", raw)
	} else {
		total = len(result.Feeds) + result.Skipped
		if e = consume(result, ""); e != nil {
			return "", e
		}
	}
	if eligible == 0 {
		candidates, e := w.Repo.ProfileFamiliarFriends(ctx, 50)
		if e != nil {
			return "", e
		}
		for _, target := range candidates {
			if extraCalls >= 5 {
				break
			}
			if !slices.Contains(friends, target) {
				continue
			}
			extraCalls++
			data, e := napcat.CallAction(ctx, w.Client, "get_qzone_msg_list", napcat.QzoneMsgListParams{TargetUin: target, Pos: 0, Num: 5}, fmt.Sprintf("profile:%d:friend:%s", a.ID, target))
			if e != nil {
				if napcat.IsRiskControlError(e) {
					return "", e
				}
				extraFailed++
				slog.WarnContext(ctx, "好友空间定点补拉跳过", "action", "get_qzone_msg_list", "target_uin", target, "code", "qzone_friend_fetch_failed")
				continue
			}
			var page napcat.QzoneFeeds
			if json.Unmarshal(data, &page) != nil {
				extraFailed++
				logQzoneShape(ctx, "get_qzone_msg_list", data)
				continue
			}
			globalErr = nil
			extra += len(page.Feeds) + page.Skipped
			if e = consume(page, target); e != nil {
				return "", e
			}
		}
	}
	summary := fmt.Sprintf("拉取 %d 条动态，补拉 %d 位好友 %d 条（失败 %d 位），命中 ≥60 分好友 %d 条，新安排互动 %d 条，已读跳过 %d 条，坏数据跳过 %d 条", total, extraCalls, extra, extraFailed, eligible, planned, seen, invalid)
	if recordOnly {
		summary += fmt.Sprintf("，新记录 %d 条（仅供本次测试）", recorded)
	}
	slog.InfoContext(ctx, "空间动态拉取完成", "fetched", total, "fallback_friends", extraCalls, "fallback_fetched", extra, "fallback_failed", extraFailed, "eligible", eligible, "planned", planned, "seen", seen, "recorded", recorded, "invalid", invalid)
	return summary, globalErr
}
func logQzoneShape(ctx context.Context, action string, raw json.RawMessage) {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	keys := []string{}
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	slog.WarnContext(ctx, "空间动态列表结构无法识别", "action", action, "code", "qzone_feed_list_missing", "fields", keys)
}

func (w Worker) finishActionFailure(ctx context.Context, a Action, err error, code string) error {
	var platform *napcat.ActionError
	if errors.As(err, &platform) {
		code = fmt.Sprintf("napcat_%d", platform.Retcode)
		if napcat.IsRiskControlError(err) {
			code = fmt.Sprintf("napcat_risk_%d", platform.Retcode)
		}
	}
	return w.finish(ctx, a, "failed", code, napcat.IsRiskControlError(err))
}

var qzoneHTMLTag = regexp.MustCompile(`(?i)</?(?:div|p|br|span|a|img|b|strong|i|em|ul|ol|li|blockquote|html|body|script|style|table|tr|td)(?:\s[^<>]*|/?)>`)

func qzoneContentExcerpt(text string) string {
	if qzoneHTMLTag.MatchString(text) {
		text = surf.Extract([]byte(text))
	}
	runes := []rune(text)
	return string(runes[:min(1500, len(runes))])
}
