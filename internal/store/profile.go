package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	mathrand "math/rand/v2"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/napcat"
	"lunarvow/internal/worker/profile"
)

func (s ExternalPlugins) EnqueueProfile(ctx context.Context, r profile.Request, origin, plugin string) (int64, error) {
	return (&QQStore{Pool: s.Pool, SourceID: s.SourceID}).EnqueueProfile(ctx, r, origin, plugin)
}
func (s *QQStore) AddProfileAsset(ctx context.Context, data []byte) (int64, error) {
	raw, _ := json.Marshal(napcat.AvatarParams{File: "base64://" + base64.StdEncoding.EncodeToString(data)})
	if _, err := profile.Normalize(profile.Request{Action: "set_qq_avatar", Params: raw}); err != nil {
		return 0, InputError(err.Error())
	}
	var id int64
	err := s.Pool.QueryRow(ctx, `INSERT INTO bot_profile_assets(source_id,data,content_sha) VALUES($1,$2,$3) ON CONFLICT(source_id,content_sha) WHERE content_sha<>'' DO UPDATE SET origin='admin' RETURNING id`, s.SourceID, data, fmt.Sprintf("%x", sha256.Sum256(data))).Scan(&id)
	return id, err
}

type ProfileAsset struct {
	Origin         string     `json:"origin"`
	Score          int        `json:"taste_score"`
	Description    string     `json:"description"`
	SourceURL      string     `json:"source_url"`
	UsedAt         *time.Time `json:"used_at"`
	LastReviewedAt *time.Time `json:"last_reviewed_at"`
	ID             int64      `json:"id"`
	CreatedAt      time.Time  `json:"created_at"`
}

func (s *QQStore) ProfileAssets(ctx context.Context) ([]ProfileAsset, error) {
	rows, err := s.Pool.Query(ctx, `SELECT origin,taste_score,description,source_url,used_at,last_reviewed_at,id,created_at FROM bot_profile_assets WHERE source_id=$1 ORDER BY id DESC LIMIT 100`, s.SourceID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ProfileAsset])
}
func (s *QQStore) ProfileAssetImage(ctx context.Context, id int64) ([]byte, error) {
	var data []byte
	err := s.Pool.QueryRow(ctx, `SELECT data FROM bot_profile_assets WHERE source_id=$1 AND id=$2`, s.SourceID, id).Scan(&data)
	return data, err
}
func (s *QQStore) TestProfile(ctx context.Context, r profile.Request) (int64, error) {

	if profile.Module(r.Action) == "" {
		return 0, InputError("测试动作无效")
	}
	if r.Mode != "" && r.Mode != "ai" && r.Mode != "direct" {
		return 0, InputError("测试模式无效")
	}
	if len(r.Params) == 0 || string(r.Params) == "null" {
		r.Params = json.RawMessage(`{}`)
	}
	if r.Mode == "direct" {
		if r.Action == "qzone_interact" {
			return 0, InputError("自主互动请使用AI模式")
		}
		normalized, err := profile.Normalize(r)
		if err != nil {
			return 0, InputError(err.Error())
		}
		return s.enqueueProfile(ctx, normalized, "admin", "")
	}
	// An explicit AI mode preserves action-specific options but leaves generation to the worker.
	if r.Mode == "ai" || r.Action == "qzone_interact" {
		var obj map[string]json.RawMessage
		if json.Unmarshal(r.Params, &obj) != nil || obj == nil {
			return 0, InputError("Action参数无效")
		}
		return s.enqueueProfile(ctx, r, "admin", "")
	}
	if string(r.Params) != "{}" {
		normalized, err := normalizeProfileTest(r)
		if err != nil {
			return 0, InputError(err.Error())
		}
		return s.enqueueProfile(ctx, normalized, "admin", "")
	}
	return s.enqueueProfile(ctx, r, "admin", "")
}

// Admin tests may provide post visibility and images while leaving the text to
// the model. Validate the other fields with the same rules as a complete post.
func normalizeProfileTest(r profile.Request) (profile.Request, error) {
	var post napcat.QzonePostParams
	if r.Action != "send_qzone_msg" || json.Unmarshal(r.Params, &post) != nil || strings.TrimSpace(post.Content) != "" {
		return profile.Normalize(r)
	}
	var supplied map[string]json.RawMessage
	if json.Unmarshal(r.Params, &supplied) == nil && string(supplied["content"]) == `""` && len(post.Images) > 0 {
		return profile.Normalize(r)
	}
	post.Content = "待生成"
	r.Params, _ = json.Marshal(post)
	r, err := profile.Normalize(r)
	if err != nil {
		return r, err
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(r.Params, &fields)
	delete(fields, "content")
	r.Params, _ = json.Marshal(fields)
	return r, nil
}

func (s *QQStore) ProfileConfig(ctx context.Context) (c profile.Config, err error) {
	var raw []byte
	err = s.Pool.QueryRow(ctx, `SELECT to_jsonb(c) FROM profile_config c`).Scan(&raw)
	if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	return
}
func (s *QQStore) SaveProfileConfig(ctx context.Context, c profile.Config) error {
	if err := c.Validate(); err != nil {
		return InputError(err.Error())
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,741))`, s.SourceID); err != nil {
		return err
	}
	raw, _ := json.Marshal(c)
	_, err = tx.Exec(ctx, `UPDATE profile_config c SET
 avatar_enabled=v.avatar_enabled,longnick_enabled=v.longnick_enabled,online_enabled=v.online_enabled,qq_profile_enabled=v.qq_profile_enabled,
 qzone_profile_enabled=v.qzone_profile_enabled,post_enabled=v.post_enabled,browse_enabled=v.browse_enabled,like_enabled=v.like_enabled,comment_enabled=v.comment_enabled,
 avatar_hours=v.avatar_hours,longnick_hours=v.longnick_hours,online_hours=v.online_hours,qq_profile_hours=v.qq_profile_hours,qzone_profile_hours=v.qzone_profile_hours,
 post_daily_limit=v.post_daily_limit,like_daily_limit=v.like_daily_limit,comment_daily_limit=v.comment_daily_limit,
 delay_min_minutes=v.delay_min_minutes,delay_max_minutes=v.delay_max_minutes,active_start_hour=v.active_start_hour,active_end_hour=v.active_end_hour,
 avatar_pool_max=v.avatar_pool_max,avatar_min_score=v.avatar_min_score,avatar_cleanup_enabled=v.avatar_cleanup_enabled,avatar_cleanup_days=v.avatar_cleanup_days
 FROM jsonb_populate_record(NULL::profile_config,$1::jsonb) v`, raw)
	if err != nil {
		return err
	}
	if err = s.evictProfileAssets(ctx, tx, c.AvatarPoolMax); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

const profileColumns = `mode,id,module,action,origin,plugin_id,target_uin,ref_tid,payload_summary,payload,state,error_code,error_text,planned_at,done_at`

func scanProfile(row pgx.Row) (a profile.Action, err error) {
	err = row.Scan(&a.Mode, &a.ID, &a.Module, &a.Action, &a.Origin, &a.PluginID, &a.TargetUin, &a.RefTID, &a.Summary, &a.Params, &a.State, &a.ErrorCode, &a.ErrorText, &a.PlannedAt, &a.DoneAt)
	return
}
func (s *QQStore) ProfileActions(ctx context.Context) ([]profile.Action, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+profileColumns+` FROM bot_profile_actions WHERE source_id=$1 ORDER BY id DESC LIMIT 100`, s.SourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []profile.Action{}
	for rows.Next() {
		a, e := scanProfile(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
func (s *QQStore) ProfileBreakers(ctx context.Context) ([]profile.Breaker, error) {
	out := []profile.Breaker{}
	for _, m := range []string{"profile", "qzone"} {
		b := profile.Breaker{Module: m, State: "closed"}
		err := s.Pool.QueryRow(ctx, `SELECT state,consecutive_failures,opened_at,reason FROM bot_circuit_breakers WHERE source_id=$1 AND module=$2`, s.SourceID, m).Scan(&b.State, &b.Failures, &b.OpenedAt, &b.Reason)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}
func (s *QQStore) ResetProfileBreaker(ctx context.Context, module string) error {
	if module != "profile" && module != "qzone" {
		return InputError("熔断模块无效")
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO bot_circuit_breakers(source_id,module) VALUES($1,$2) ON CONFLICT(source_id,module) DO UPDATE SET state='closed',consecutive_failures=0,opened_at=NULL,reason=''`, s.SourceID, module)
	return err
}
func delayProfile(c profile.Config) time.Duration {
	return time.Duration(c.DelayMinMinutes*60+mathrand.IntN((c.DelayMaxMinutes-c.DelayMinMinutes)*60+1)) * time.Second
}

// EnqueueProfile never executes a remote action. Inline images are kept in the
// asset store, so the ledger and admin history contain no image bodies.
func (s *QQStore) EnqueueProfile(ctx context.Context, r profile.Request, origin, plugin string) (int64, error) {
	r, err := profile.Normalize(r)
	if err != nil {
		return 0, InputError(err.Error())
	}
	return s.enqueueProfile(ctx, r, origin, plugin)
}

func (s *QQStore) enqueueProfile(ctx context.Context, r profile.Request, origin, plugin string) (int64, error) {
	if origin != "admin" && origin != "plugin" {
		return 0, InputError("动作来源无效")
	}
	c, err := s.ProfileConfig(ctx)
	if err != nil {
		return 0, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if origin == "plugin" {
		var allowed bool
		err = tx.QueryRow(ctx, `SELECT enabled AND granted_capabilities ? 'profile_write' FROM external_plugins WHERE plugin_id=$1 FOR SHARE`, plugin).Scan(&allowed)
		if err != nil {
			return 0, err
		}
		if !allowed {
			return 0, ErrPluginDisabled
		}
	}
	key := r.DedupKey
	if key == "" {
		key = rand.Text()
	}
	key = origin + ":" + plugin + ":" + key
	var id int64
	err = tx.QueryRow(ctx, `SELECT id FROM bot_profile_actions WHERE source_id=$1 AND dedup_key=$2`, s.SourceID, key).Scan(&id)
	if err == nil {
		return id, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	params, err := s.storeProfileImages(ctx, tx, r.Params)
	if err != nil {
		return 0, err
	}
	var p struct {
		Target string `json:"target_uin"`
		TID    string `json:"tid"`
	}
	_ = json.Unmarshal(params, &p)
	at := time.Now()
	if origin != "admin" && (r.Action == "like_qzone" || r.Action == "comment_qzone") {
		at = at.Add(delayProfile(c))
	}
	err = tx.QueryRow(ctx, `INSERT INTO bot_profile_actions(source_id,module,action,origin,plugin_id,target_uin,ref_tid,payload_summary,payload,dedup_key,planned_at,mode)
 VALUES($1,$2,$3,$4,NULLIF($5,''),$6,$7,$8,$9,$10,$11,$12) ON CONFLICT(source_id,dedup_key) DO UPDATE SET dedup_key=excluded.dedup_key RETURNING id`, s.SourceID, profile.Module(r.Action), r.Action, origin, plugin, p.Target, p.TID, profileSummary(r.Action, params), params, key, at, r.Mode).Scan(&id)
	if err != nil {
		return 0, err
	}
	if _, err = tx.Exec(ctx, `UPDATE bot_profile_actions SET state='skipped',error_code='circuit_open',done_at=now() WHERE id=$1 AND EXISTS(SELECT FROM bot_circuit_breakers WHERE source_id=$2 AND module=$3 AND state='open')`, id, s.SourceID, profile.Module(r.Action)); err != nil {
		return 0, err
	}
	return id, tx.Commit(ctx)
}
func profileSummary(action string, raw json.RawMessage) string {
	var p map[string]any
	_ = json.Unmarshal(raw, &p)
	for _, k := range []string{"file", "images"} {
		delete(p, k)
	}
	b, _ := json.Marshal(p)
	text := []rune(string(b))
	return action + " " + string(text[:min(500, len(text))])
}
func (s *QQStore) storeProfileImages(ctx context.Context, tx pgx.Tx, raw json.RawMessage) (json.RawMessage, error) {
	var p map[string]any
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	save := func(img string) (string, error) {
		if strings.HasPrefix(img, "profile-asset:") {
			id, e := profile.AssetID(img)
			if e != nil {
				return "", e
			}
			var ok bool
			e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM bot_profile_assets WHERE source_id=$1 AND id=$2)`, s.SourceID, id).Scan(&ok)
			if e == nil && !ok {
				e = InputError("素材不存在")
			}
			return img, e
		}
		if !strings.HasPrefix(img, "base64://") {
			return img, nil
		}
		data, e := base64.StdEncoding.DecodeString(strings.TrimPrefix(img, "base64://"))
		if e != nil {
			return "", e
		}
		var id int64
		e = tx.QueryRow(ctx, `INSERT INTO bot_profile_assets(source_id,data,content_sha) VALUES($1,$2,$3) ON CONFLICT(source_id,content_sha) WHERE content_sha<>'' DO UPDATE SET origin='admin' RETURNING id`, s.SourceID, data, fmt.Sprintf("%x", sha256.Sum256(data))).Scan(&id)
		return fmt.Sprintf("profile-asset:%d", id), e
	}
	if img, ok := p["file"].(string); ok {
		v, e := save(img)
		if e != nil {
			return nil, e
		}
		p["file"] = v
	}
	if imgs, ok := p["images"].([]any); ok {
		for i, img := range imgs {
			imgStr, ok := img.(string)
			if !ok {
				return nil, InputError("图片参数无效")
			}
			v, e := save(imgStr)
			if e != nil {
				return nil, e
			}
			imgs[i] = v
		}
	}
	return json.Marshal(p)
}
func (s *QQStore) ResolveProfileImages(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
	var p map[string]any
	if e := json.Unmarshal(raw, &p); e != nil {
		return nil, e
	}
	load := func(img string) (string, error) {
		if id, ok := profile.StickerID(img); ok {
			var backend, key string
			err := s.Pool.QueryRow(ctx, `SELECT storage_backend,CASE WHEN storage_backend='pg' THEN blob_sha ELSE storage_key END FROM qq_media_items WHERE source_id=$1 AND id=$2 AND thread_id IS NULL AND state='ready'`, s.SourceID, id).Scan(&backend, &key)
			if err != nil {
				return "", err
			}
			data, err := getStickerBlob(ctx, s.Pool, s.Blobs, backend, key)
			if err != nil {
				return "", err
			}
			return "base64://" + base64.StdEncoding.EncodeToString(data), nil
		}
		if !strings.HasPrefix(img, "profile-asset:") {
			return img, nil
		}
		id, e := profile.AssetID(img)
		if e != nil {
			return "", e
		}
		var data []byte
		e = s.Pool.QueryRow(ctx, `SELECT data FROM bot_profile_assets WHERE id=$1 AND source_id=$2`, id, s.SourceID).Scan(&data)
		return "base64://" + base64.StdEncoding.EncodeToString(data), e
	}
	if img, ok := p["file"].(string); ok {
		v, e := load(img)
		if e != nil {
			return nil, e
		}
		p["file"] = v
	}
	if imgs, ok := p["images"].([]any); ok {
		for i, img := range imgs {
			imgStr, ok := img.(string)
			if !ok {
				return nil, InputError("图片参数无效")
			}
			v, e := load(imgStr)
			if e != nil {
				return nil, e
			}
			imgs[i] = v
		}
	}
	return json.Marshal(p)
}

func (s *QQStore) PlanProfile(ctx context.Context, module string, now time.Time) error {
	c, err := s.ProfileConfig(ctx)
	if err != nil {
		return err
	}
	if !c.InWindow(now) {
		return nil
	}
	for _, action := range []string{"set_qq_avatar", "set_self_longnick", "set_qq_profile", "set_diy_online_status", "set_qzone_profile", "send_qzone_msg", "get_qzone_feeds"} {
		if profile.Module(action) != module {
			continue
		}
		enabled, interval, daily := c.Limits(action)
		if !enabled {
			continue
		}
		key := fmt.Sprintf("bot:%s:%d", action, now.Unix()/3600)
		_, err = s.Pool.Exec(ctx, `INSERT INTO bot_profile_actions(source_id,module,action,origin,payload,dedup_key,planned_at)
 SELECT $1,$2,$3,'bot','{}',$4,$5::timestamptz WHERE NOT EXISTS(SELECT FROM bot_profile_actions WHERE source_id=$1 AND action=$3 AND
 state IN ('planned','running'))
 AND ($7::int=0 OR (SELECT count(*) FROM bot_profile_actions WHERE source_id=$1 AND action=$3 AND state IN ('done','failed') AND started_at>=$8)<$7)
 AND ($6::double precision<=0 OR NOT EXISTS(SELECT FROM bot_profile_actions WHERE source_id=$1 AND action=$3 AND state IN ('done','failed') AND started_at>$5::timestamptz-make_interval(secs=>$6)))
 AND NOT EXISTS(SELECT FROM bot_profile_actions WHERE source_id=$1 AND action=$3 AND state='skipped' AND error_code<>'circuit_open' AND done_at>$5::timestamptz-interval '6 hours')
 AND NOT EXISTS(SELECT FROM bot_circuit_breakers WHERE source_id=$1 AND module=$2 AND state='open')
 ON CONFLICT(source_id,dedup_key) DO UPDATE SET state='planned',payload='{}',payload_summary='',error_code='',error_text='',started_at=NULL,done_at=NULL,planned_at=excluded.planned_at
 WHERE bot_profile_actions.state='skipped' AND bot_profile_actions.error_code='circuit_open'`, s.SourceID, module, action, key, now, interval.Seconds(), daily, dayStart(now))
		if err != nil {
			return err
		}
	}
	return nil
}
func (s *QQStore) ClaimProfile(ctx context.Context, module string, now time.Time) (profile.Action, bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return profile.Action{}, false, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,738))`, s.SourceID+":"+module); err != nil {
		return profile.Action{}, false, err
	}
	// A process may die after submitting an action. Preserve that uncertainty and
	// consume its frequency reservation rather than automatically replaying it.
	if _, err = tx.Exec(ctx, `UPDATE bot_profile_actions SET state='failed',error_code='interrupted',done_at=$3::timestamptz WHERE source_id=$1 AND module=$2 AND state='running' AND started_at<$3::timestamptz-interval '3 minutes'`, s.SourceID, module, now); err != nil {
		return profile.Action{}, false, err
	}
	if _, err = tx.Exec(ctx, `UPDATE bot_profile_actions SET state='skipped',error_code='circuit_open',done_at=$3 WHERE source_id=$1 AND module=$2 AND state='planned' AND EXISTS(SELECT FROM bot_circuit_breakers WHERE source_id=$1 AND module=$2 AND state='open')`, s.SourceID, module, now); err != nil {
		return profile.Action{}, false, err
	}
	a, err := scanProfile(tx.QueryRow(ctx, `SELECT `+profileColumns+` FROM bot_profile_actions WHERE source_id=$1 AND module=$2 AND state='planned' AND planned_at<=$3
 AND NOT EXISTS(SELECT FROM bot_profile_actions WHERE source_id=$1 AND module=$2 AND state='running') ORDER BY planned_at,id LIMIT 1 FOR UPDATE SKIP LOCKED`, s.SourceID, module, now))
	if errors.Is(err, pgx.ErrNoRows) {
		return a, false, tx.Commit(ctx)
	}
	if err != nil {
		return a, false, err
	}
	_, err = tx.Exec(ctx, `UPDATE bot_profile_actions SET state='running',started_at=$2 WHERE id=$1`, a.ID, now)
	if err != nil {
		return a, false, err
	}
	return a, true, tx.Commit(ctx)
}

// Match profile.PublicQzonePost on stored, normalized actions. Filter before
// ranking so a private post never displaces the last public one.
const publicProfileAction = `(a.action<>'send_qzone_msg' OR (
 coalesce(a.payload->>'ugc_right','') IN ('1','4')
 AND coalesce(a.payload->'target_uins','[]'::jsonb)='[]'::jsonb))`

// ProfileMaterial reads public inspiration and only the target friend's public
// memory. No chat history or private_only branch exists in this query.
func (s *QQStore) ProfileMaterial(ctx context.Context, target string) (m profile.Material, err error) {
	m.ImageHints = map[string]string{}
	m.AvatarReviews = map[string]profile.Review{}
	m.Self = []string{}
	m.Friend = []string{}
	m.Images = []string{}
	m.AvatarCandidates = []string{}
	rows, err := s.Pool.Query(ctx, `SELECT p.id,p.taste_score,p.description,p.origin,(p.used_at IS NULL AND NOT EXISTS(SELECT FROM bot_profile_actions a WHERE a.source_id=$1 AND a.action='set_qq_avatar' AND a.state='done' AND a.payload->>'file'='profile-asset:'||p.id::text)) FROM bot_profile_assets p WHERE p.source_id=$1 ORDER BY p.taste_score DESC,p.id DESC LIMIT 100`, s.SourceID)
	if err != nil {
		return m, err
	}
	for rows.Next() {
		var id int64
		var score int
		var description, origin string
		var unused bool
		if err = rows.Scan(&id, &score, &description, &origin, &unused); err != nil {
			rows.Close()
			return m, err
		}
		ref := fmt.Sprintf("profile-asset:%d", id)
		if unused && len(m.AvatarCandidates) < 10 {
			m.AvatarCandidates = append(m.AvatarCandidates, ref)
		}
		m.ImageHints[ref] = description
		if origin == "surf" || origin == "chat" {
			m.AvatarReviews[ref] = profile.Review{Score: score, Description: description}
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return m, err
	}
	rows, err = s.Pool.Query(ctx, `SELECT f.id,f.title,f.url,f.summary,f.impression,left(f.summary||' '||f.impression,600),
 ARRAY(SELECT image FROM jsonb_array_elements_text(f.images) AS images(image))
 FROM bot_life_feeds f WHERE f.source_id=$1 AND f.state='ready' AND f.interest_score>=7 AND `+availableFeed+` ORDER BY f.summarized_at DESC LIMIT (SELECT profile_context_limit FROM life_feed_config)`, s.SourceID)
	if err != nil {
		return m, err
	}
	for rows.Next() {
		var text string
		var imgs []string
		var feed profile.FeedMaterial
		if err = rows.Scan(&feed.ID, &feed.Title, &feed.URL, &feed.Summary, &feed.Impression, &text, &imgs); err != nil {
			rows.Close()
			return m, err
		}
		if !PublicFeedURL(feed.URL) {
			feed.URL = ""
		}
		m.Feeds = append(m.Feeds, feed)
		for _, img := range imgs {
			m.ImageHints[img] = text
		}
		m.Images = append(m.Images, imgs...)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return m, err
	}
	rows, err = s.Pool.Query(ctx, `SELECT 'sticker:'||id,concat_ws(' ',tag,array_to_string(tags,' '),left(description,120)) FROM qq_media_items
 WHERE source_id=$1 AND state='ready' AND thread_id IS NULL AND (blob_sha IS NOT NULL OR storage_key<>'')
 ORDER BY random() LIMIT 6`, s.SourceID)
	if err != nil {
		return m, err
	}
	for rows.Next() {
		var ref, hint string
		if err = rows.Scan(&ref, &hint); err != nil {
			rows.Close()
			return m, err
		}
		m.Images = append(m.Images, ref)
		m.ImageHints[ref] = "表情包 " + hint
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return m, err
	}
	rows, err = s.Pool.Query(ctx, `SELECT subject,left(fact_key||': '||full_body,600),id,revision FROM memory_fact_contents m WHERE source_id=$1 AND active AND external_allowed AND visibility_level='chat_shareable'
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=m.source_event_id)
 AND NOT EXISTS(SELECT FROM bot_profile_actions a WHERE a.source_id=m.source_id AND m.subject='bot_self'
 AND starts_with(m.fact_key,'形象与空间:'||a.id::text||':') AND NOT `+publicProfileAction+`)
 AND ((subject='bot_self' AND visibility='BOT_PUBLIC' AND NOT EXISTS(SELECT FROM bot_life_feeds f WHERE f.promoted_memory_id=m.id AND f.source_id=m.source_id AND NOT (`+availableFeed+`))) OR (subject=$2 AND $2<>'' AND visibility IN ('PRIVATE','GROUP_ONLY') AND `+admittedMemoryFact+`
 AND EXISTS(SELECT FROM qq_relations r WHERE r.source_id=$1 AND r.actor_id=$2 AND r.score>=60))) ORDER BY valid_from DESC LIMIT 20`, s.SourceID, target)
	if err != nil {
		return m, err
	}
	for rows.Next() {
		var subject, text string
		var version profile.FactVersion
		if err = rows.Scan(&subject, &text, &version.ID, &version.Revision); err != nil {
			rows.Close()
			return m, err
		}
		m.Versions = append(m.Versions, version)
		if subject == "bot_self" {
			m.Self = append(m.Self, text)
		} else {
			m.Friend = append(m.Friend, text)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return m, err
	}

	m.CurrentProfile = map[string]json.RawMessage{}
	history, e := s.Pool.Query(ctx, `SELECT action,payload FROM (
 SELECT action,payload,row_number() OVER(PARTITION BY action ORDER BY done_at DESC,id DESC) AS n
 FROM bot_profile_actions a WHERE source_id=$1 AND state='done' AND `+publicProfileAction+`
 ) h WHERE n<=5 ORDER BY action,n`, s.SourceID)
	if e != nil {
		return m, e
	}
	for history.Next() {
		var action string
		var payload json.RawMessage
		if e = history.Scan(&action, &payload); e != nil {
			break
		}
		switch action {
		case "send_qzone_msg":
			m.RecentPosts = append(m.RecentPosts, payload)
		case "set_self_longnick":
			m.RecentLongnicks = append(m.RecentLongnicks, payload)
		case "set_qq_profile", "set_qzone_profile", "set_diy_online_status":
			if m.CurrentProfile[action] == nil {
				m.CurrentProfile[action] = payload
			}
		}
	}
	if e == nil {
		e = history.Err()
	}
	history.Close()
	if e != nil {
		return m, e
	}
	m.LifeState = s.publicLifeState(ctx, time.Now())
	return m, nil
}
func (s *QQStore) ProfileMaterialCurrent(ctx context.Context, versions []profile.FactVersion) (bool, error) {
	if len(versions) == 0 {
		return true, nil
	}
	ids, revisions := []int64{}, []int64{}
	for _, v := range versions {
		ids = append(ids, v.ID)
		revisions = append(revisions, v.Revision)
	}
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT count(*)=$4 FROM user_memories m JOIN unnest($2::bigint[],$3::bigint[]) v(id,revision) ON m.id=v.id AND m.revision=v.revision
 WHERE m.source_id=$1 AND active AND external_allowed AND visibility_level='chat_shareable'
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=m.source_event_id)`, s.SourceID, ids, revisions, len(versions)).Scan(&ok)
	return ok, err
}
func (s *QQStore) ProfileFriend(ctx context.Context, target string) (ok bool, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM qq_relations WHERE source_id=$1 AND actor_id=$2 AND score>=60)`, s.SourceID, target).Scan(&ok)
	return
}
func (s *QQStore) PlanQzoneFeed(ctx context.Context, f napcat.QzoneFeed, now time.Time, immediate bool) (bool, error) {
	return s.saveQzoneFeed(ctx, f, now, immediate, true)
}

// RecordQzoneFeed keeps public material for an immediate test without scheduling a second interaction.
func (s *QQStore) RecordQzoneFeed(ctx context.Context, f napcat.QzoneFeed, now time.Time) (bool, error) {
	return s.saveQzoneFeed(ctx, f, now, false, false)
}
func (s *QQStore) saveQzoneFeed(ctx context.Context, f napcat.QzoneFeed, now time.Time, immediate, plan bool) (bool, error) {
	if f.TID == "" || !f.Uin.Positive() {
		return false, nil
	}
	at := now
	if plan && !immediate {
		c, e := s.ProfileConfig(ctx)
		if e != nil {
			return false, e
		}
		at = now.Add(delayProfile(c))
	}
	raw, _ := json.Marshal(f)
	target := string(f.Uin)
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `INSERT INTO qzone_seen(source_id,target_uin,tid,seen_at,content_excerpt,abstime,images_count,images) VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING`, s.SourceID, target, f.TID, now, f.Content, f.Abstime, len(f.Images), mustJSONImages(f.Images))
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	if !plan {
		return true, tx.Commit(ctx)
	}
	origin, mode := "bot", ""
	if immediate {
		origin = "admin"
		mode = "ai"
	}
	_, err = tx.Exec(ctx, `INSERT INTO bot_profile_actions(source_id,module,action,origin,mode,target_uin,ref_tid,payload,payload_summary,planned_at,dedup_key) VALUES($1,'qzone','qzone_interact',$2,$3,$4,$5,$6,'好友公开动态',$7,$8) ON CONFLICT DO NOTHING`, s.SourceID, origin, mode, target, f.TID, raw, at, "feed:"+target+":"+f.TID)
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// ReserveProfile rechecks hot switches, grants, the breaker and frequency after
// model work. It commits before NapCat IO; all instances share the SQL gate.
func (s *QQStore) ReserveProfile(ctx context.Context, a profile.Action, now time.Time) (bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,738))`, s.SourceID+":"+a.Module); err != nil {
		return false, err
	}
	var state string
	err = tx.QueryRow(ctx, `SELECT state FROM bot_profile_actions WHERE id=$1 AND source_id=$2 AND module=$3 FOR UPDATE`, a.ID, s.SourceID, a.Module).Scan(&state)
	if err != nil {
		return false, err
	}
	if state != "running" {
		return false, tx.Commit(ctx)
	}
	var raw []byte
	err = tx.QueryRow(ctx, `SELECT to_jsonb(c) FROM profile_config c FOR SHARE`).Scan(&raw)
	if err != nil {
		return false, err
	}
	var c profile.Config
	if err = json.Unmarshal(raw, &c); err != nil {
		return false, err
	}
	enabled, interval, daily := c.Limits(a.Action)
	var open bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM bot_circuit_breakers WHERE source_id=$1 AND module=$2 AND state='open')`, s.SourceID, a.Module).Scan(&open)
	if err != nil {
		return false, err
	}
	code := ""
	if !enabled {
		code = "disabled"
	}
	if open {
		code = "circuit_open"
	}
	if a.PluginID != nil {
		var granted bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM external_plugins WHERE plugin_id=$1 AND enabled AND granted_capabilities ? 'profile_write')`, *a.PluginID).Scan(&granted)
		if err != nil {
			return false, err
		}
		if !granted {
			code = "plugin_disabled"
		}
	}
	if code != "" {
		_, err = tx.Exec(ctx, `UPDATE bot_profile_actions SET state='skipped',error_code=$2,done_at=$3 WHERE id=$1 AND state='running'`, a.ID, code, now)
		if err != nil {
			return false, err
		}
		return false, tx.Commit(ctx)
	}
	if a.Origin != "admin" {
		var last *time.Time
		var count int
		err = tx.QueryRow(ctx, `SELECT max(started_at),count(*) FILTER(WHERE started_at>=$4) FROM bot_profile_actions WHERE source_id=$1 AND action=$2 AND id<>$3 AND state IN ('running','done','failed')`, s.SourceID, a.Action, a.ID, dayStart(now)).Scan(&last, &count)
		if err != nil {
			return false, err
		}
		next := now
		if last != nil && interval > 0 && last.Add(interval).After(next) {
			next = last.Add(interval)
		}
		if daily > 0 && count >= daily {
			next = dayStart(now).AddDate(0, 0, 1)
		}
		if !c.InWindow(now) && now.Add(10*time.Minute).After(next) {
			next = now.Add(10 * time.Minute)
		}
		if next.After(now) {
			_, err = tx.Exec(ctx, `UPDATE bot_profile_actions SET state='planned',planned_at=$2,started_at=NULL,error_code='frequency_wait' WHERE id=$1 AND state='running'`, a.ID, next)
			if err != nil {
				return false, err
			}
			return false, tx.Commit(ctx)
		}
	}
	if a.Action == "send_qzone_msg" && a.FeedID > 0 {
		ok, e := claimFeed(ctx, tx, s.SourceID, a.FeedID, "schedule", fmt.Sprintf("qzone:%d", a.ID))
		if e != nil {
			return false, e
		}
		if !ok {
			if _, e = tx.Exec(ctx, `UPDATE bot_profile_actions SET state='skipped',error_code='already_shared',done_at=$2 WHERE id=$1`, a.ID, now); e != nil {
				return false, e
			}
			return false, tx.Commit(ctx)
		}
	}
	// JSON contains only validated fields and asset references at this point.
	params, err := s.storeProfileImages(ctx, tx, a.Params)
	if err != nil {
		return false, err
	}
	summary := profileSummary(a.Action, a.Params)
	if a.Action == "set_qq_avatar" && a.Summary != "" {
		summary = a.Summary
	}
	_, err = tx.Exec(ctx, `UPDATE bot_profile_actions SET action=$2,payload=$3,payload_summary=$4,started_at=$5,error_code='',target_uin=coalesce(nullif($7,''),target_uin),ref_tid=coalesce(nullif($8,''),ref_tid) WHERE id=$1 AND source_id=$6 AND state='running'`, a.ID, a.Action, params, summary, now, s.SourceID, a.TargetUin, a.RefTID)
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}
func (s *QQStore) FinishProfile(ctx context.Context, a profile.Action, state, code string, risk bool, now time.Time) (bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,738))`, s.SourceID+":"+a.Module); err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `UPDATE bot_profile_actions SET state=$3,error_code=$4,error_text=$4,done_at=$5,payload_summary=CASE WHEN $6<>'' AND action IN ('get_qzone_feeds','set_qq_avatar') THEN $6 ELSE payload_summary END WHERE id=$1 AND source_id=$2 AND state='running'`, a.ID, s.SourceID, state, code, now, a.Summary)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	if state == "done" && a.Action == "send_qzone_msg" && a.FeedID > 0 {
		if _, err = tx.Exec(ctx, `INSERT INTO bot_feed_deliveries(source_id,feed_id,channel_kind,target_id,delivered_at) SELECT $1,id,'qzone','bot_self',$3 FROM bot_life_feeds WHERE source_id=$1 AND id=$2 ON CONFLICT DO NOTHING`, s.SourceID, a.FeedID, now); err != nil {
			return false, err
		}
	}
	if a.FeedID > 0 && state != "done" && code != "napcat_failed" {
		if _, err = tx.Exec(ctx, `DELETE FROM bot_feed_claims WHERE source_id=$1 AND owner_kind='schedule' AND owner_id=$2`, s.SourceID, fmt.Sprintf("qzone:%d", a.ID)); err != nil {
			return false, err
		}
	}
	opened := false
	if state == "failed" || state == "done" {
		if _, err = tx.Exec(ctx, `INSERT INTO bot_circuit_breakers(source_id,module) VALUES($1,$2) ON CONFLICT DO NOTHING`, s.SourceID, a.Module); err != nil {
			return false, err
		}
		if state == "done" {
			_, err = tx.Exec(ctx, `UPDATE bot_circuit_breakers SET consecutive_failures=0 WHERE source_id=$1 AND module=$2 AND state='closed'`, s.SourceID, a.Module)
		} else {
			var failures int
			var before string
			err = tx.QueryRow(ctx, `SELECT state,consecutive_failures FROM bot_circuit_breakers WHERE source_id=$1 AND module=$2 FOR UPDATE`, s.SourceID, a.Module).Scan(&before, &failures)
			if err != nil {
				return false, err
			}
			opened = before == "closed" && (risk || failures+1 >= 2)
			_, err = tx.Exec(ctx, `UPDATE bot_circuit_breakers SET consecutive_failures=consecutive_failures+1,state=CASE WHEN $3 THEN 'open' ELSE state END,opened_at=CASE WHEN $3 THEN $4 ELSE opened_at END,reason=CASE WHEN $3 THEN $5 ELSE reason END WHERE source_id=$1 AND module=$2`, s.SourceID, a.Module, opened, now, code)
		}
		if err != nil {
			return false, err
		}
	}
	if opened {
		_, err = tx.Exec(ctx, `UPDATE bot_profile_actions SET state='skipped',error_code='circuit_open',done_at=$3 WHERE source_id=$1 AND module=$2 AND state='planned'`, s.SourceID, a.Module, now)
		if err != nil {
			return false, err
		}
	}
	if (state == "done" || state == "skipped" && code == "chose_silence") && a.DMFollowup != nil {
		if err = s.saveQzoneFollowup(ctx, tx, a, now); err != nil {
			return false, err
		}
	}
	if state == "done" && a.Action == "set_qq_avatar" {
		var p napcat.AvatarParams
		_ = json.Unmarshal(a.Params, &p)
		if id, e := profile.AssetID(p.File); e == nil {
			if _, err = tx.Exec(ctx, `UPDATE bot_profile_assets SET used_at=$3 WHERE source_id=$1 AND id=$2`, s.SourceID, id, now); err != nil {
				return false, err
			}
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return opened, err
	}
	if state == "done" {
		switch a.Action {
		case "send_qzone_msg":
			s.NudgeMood(ctx, 0.08, 0.05, 0.02, "")
		case "set_self_longnick", "set_qq_avatar", "set_diy_online_status":
			s.NudgeMood(ctx, 0.05, 0.03, 0.02, "")
		}
	}
	return opened, nil
}
