package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"lunarvow/internal/jsonobject"
	"lunarvow/internal/napcat"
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
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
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
		if e = w.execute(ctx, a); e != nil {
			return e
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}
func (w Worker) finish(ctx context.Context, a Action, state, code string, risk bool) error {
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
	call, stop := context.WithTimeout(ctx, 100*time.Second)
	defer stop()
	var versions []FactVersion
	var wire json.RawMessage
	avatarReviewed := false
	// The first gate prevents model calls for disabled, exhausted or revoked work.
	allowed, err := w.Repo.ReserveProfile(call, a, w.now())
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
	if a.Action == "get_qzone_feeds" && string(a.Params) == "{}" {
		a.Params, _ = json.Marshal(napcat.QzoneFeedsParams{PageNum: 1, Count: 10})
	}
	var postParams map[string]json.RawMessage
	generatePost := false
	if a.Action == "send_qzone_msg" && json.Unmarshal(a.Params, &postParams) == nil && postParams != nil {
		var content string
		generatePost = json.Unmarshal(postParams["content"], &content) == nil && strings.TrimSpace(content) == ""
		if _, exists := postParams["content"]; !exists {
			generatePost = true
		}
	}
	if a.Action == "qzone_interact" || string(a.Params) == "{}" || generatePost {
		material, e := w.Repo.ProfileMaterial(call, a.TargetUin)
		if e != nil {
			return w.finish(ctx, a, "failed", "material_unavailable", false)
		}
		if a.Action == "set_qq_avatar" {
			if len(material.Images) == 0 {
				return w.finish(ctx, a, "skipped", "no_avatar_candidate", false)
			}
			if w.ReviewAvatar == nil {
				return w.finish(ctx, a, "skipped", "vision_unavailable", false)
			}
			scored := false
			visionFailure := ""
			localFailure := ""
			for _, image := range material.Images[:min(5, len(material.Images))] {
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
				review, e := w.ReviewAvatar(call, p.File)
				if e != nil {
					visionFailure = avatarReviewCode(e)
					continue
				}
				scored = true
				if review.Score < 7 || review.Score > 10 {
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
				material.AllowedActions = nil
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
				if len(material.AllowedActions) == 0 {
					return w.finish(ctx, a, "skipped", "disabled", false)
				}
			}
			if w.Decide == nil {
				return w.finish(ctx, a, "skipped", "model_unavailable", false)
			}
			if a.Action != "qzone_interact" && len(material.Self) == 0 {
				return w.finish(ctx, a, "skipped", "no_public_inspiration", false)
			}
			versions = material.Versions
			decision, e := w.Decide(call, a.Action, a.Params, material)
			if e != nil {
				return w.finish(ctx, a, "failed", "decision_failed", false)
			}
			if decision.Action == "skip" || decision.Action == "" {
				return w.finish(ctx, a, "skipped", "chose_silence", false)
			}
			if a.Action == "qzone_interact" {
				if decision.Action != "like_qzone" && decision.Action != "comment_qzone" {
					return w.finish(ctx, a, "failed", "invalid_decision", false)
				}
				// The model chooses engagement, never the recipient or post identity.
				var p map[string]any
				if json.Unmarshal(decision.Params, &p) != nil || p == nil {
					return w.finish(ctx, a, "failed", "invalid_decision", false)
				}
				p["tid"], p["target_uin"] = a.RefTID, a.TargetUin
				var f napcat.QzoneFeed
				_ = json.Unmarshal(a.Params, &f)
				p["abstime"] = f.Abstime
				delete(p, "comment_id")
				delete(p, "comment_uin")
				decision.Params, _ = json.Marshal(p)
			} else if decision.Action != a.Action {
				return w.finish(ctx, a, "failed", "invalid_decision", false)
			} else if generatePost {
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
		if w.ReviewAvatar == nil {
			return w.finish(ctx, a, "skipped", "vision_unavailable", false)
		}
		var p napcat.AvatarParams
		_ = json.Unmarshal(wire, &p)
		review, e := w.ReviewAvatar(call, p.File)
		if e != nil {
			return w.finish(ctx, a, "skipped", avatarReviewCode(e), false)
		}
		if review.Score < 7 || review.Score > 10 {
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
		code := "napcat_failed"
		var platform *napcat.ActionError
		if errors.As(err, &platform) {
			code = fmt.Sprintf("napcat_%d", platform.Retcode)
			if napcat.IsRiskControlError(err) {
				code = fmt.Sprintf("napcat_risk_%d", platform.Retcode)
			}
		}
		return w.finish(ctx, a, "failed", code, napcat.IsRiskControlError(err))
	}
	if a.Action == "get_qzone_feeds" {
		var result napcat.QzoneFeeds
		if json.Unmarshal(data, &result) != nil {
			return w.finish(ctx, a, "failed", "invalid_feeds", false)
		}
		friends, e := w.Client.FriendIDs(call)
		if e != nil {
			return w.finish(ctx, a, "failed", "friend_lookup_failed", false)
		}
		for _, f := range result.Feeds {
			if !f.Uin.Positive() || f.TID == "" || !slices.Contains(friends, string(f.Uin)) {
				continue
			}
			ok, e := w.Repo.ProfileFriend(call, string(f.Uin))
			if e != nil {
				return w.finish(ctx, a, "failed", "feed_plan_failed", false)
			}
			if !ok {
				continue
			}
			// Keep a bounded text excerpt, never the response's raw HTML/cookies.
			f.Content = string([]rune(f.Content)[:min(1500, len([]rune(f.Content)))])
			if e = w.Repo.PlanQzoneFeed(call, f, w.now()); e != nil {
				return w.finish(ctx, a, "failed", "feed_plan_failed", false)
			}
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
