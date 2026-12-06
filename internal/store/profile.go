package store

import (
	"context"
	"crypto/rand"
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
	err := s.Pool.QueryRow(ctx, `INSERT INTO bot_profile_assets(source_id,data) VALUES($1,$2) RETURNING id`, s.SourceID, data).Scan(&id)
	return id, err
}

type ProfileAsset struct {
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *QQStore) ProfileAssets(ctx context.Context) ([]ProfileAsset, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,created_at FROM bot_profile_assets WHERE source_id=$1 ORDER BY id DESC LIMIT 100`, s.SourceID)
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
	params := strings.TrimSpace(string(r.Params))
	var object map[string]json.RawMessage
	empty := params == "" || params == "null" || json.Unmarshal([]byte(params), &object) == nil && len(object) == 0 && object != nil
	if !empty {
		r, err := normalizeProfileTest(r)
		if err != nil {
			return 0, InputError(err.Error())
		}
		return s.enqueueProfile(ctx, r, "admin", "")
	}
	switch r.Action {
	case "set_qq_avatar", "set_self_longnick", "set_diy_online_status", "set_qzone_profile", "send_qzone_msg", "get_qzone_feeds":
	default:
		return 0, InputError("该动作需提供参数")
	}
	var id int64
	err := s.Pool.QueryRow(ctx, `WITH b AS(SELECT EXISTS(SELECT FROM bot_circuit_breakers WHERE source_id=$1 AND module=$2 AND state='open') AS open)
 INSERT INTO bot_profile_actions(source_id,module,action,origin,payload,dedup_key,state,error_code,done_at)
 SELECT $1,$2,$3,'admin','{}',$4,CASE WHEN open THEN 'skipped' ELSE 'planned' END,CASE WHEN open THEN 'circuit_open' ELSE '' END,CASE WHEN open THEN now() END FROM b RETURNING id`, s.SourceID, profile.Module(r.Action), r.Action, "admin:test:"+rand.Text()).Scan(&id)
	return id, err
}

// Admin tests may provide post visibility and images while leaving the text to
// the model. Validate the other fields with the same rules as a complete post.
func normalizeProfileTest(r profile.Request) (profile.Request, error) {
	var post napcat.QzonePostParams
	if r.Action != "send_qzone_msg" || json.Unmarshal(r.Params, &post) != nil || strings.TrimSpace(post.Content) != "" {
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
	raw, _ := json.Marshal(c)
	_, err := s.Pool.Exec(ctx, `UPDATE profile_config c SET
 avatar_enabled=v.avatar_enabled,longnick_enabled=v.longnick_enabled,online_enabled=v.online_enabled,qq_profile_enabled=v.qq_profile_enabled,
 qzone_profile_enabled=v.qzone_profile_enabled,post_enabled=v.post_enabled,browse_enabled=v.browse_enabled,like_enabled=v.like_enabled,comment_enabled=v.comment_enabled,
 avatar_hours=v.avatar_hours,longnick_hours=v.longnick_hours,online_hours=v.online_hours,qq_profile_hours=v.qq_profile_hours,qzone_profile_hours=v.qzone_profile_hours,
 post_daily_limit=v.post_daily_limit,like_daily_limit=v.like_daily_limit,comment_daily_limit=v.comment_daily_limit,
 delay_min_minutes=v.delay_min_minutes,delay_max_minutes=v.delay_max_minutes,active_start_hour=v.active_start_hour,active_end_hour=v.active_end_hour
 FROM jsonb_populate_record(NULL::profile_config,$1::jsonb) v`, raw)
	return err
}

const profileColumns = `id,module,action,origin,plugin_id,target_uin,ref_tid,payload_summary,payload,state,error_code,error_text,planned_at,done_at`

func scanProfile(row pgx.Row) (a profile.Action, err error) {
	err = row.Scan(&a.ID, &a.Module, &a.Action, &a.Origin, &a.PluginID, &a.TargetUin, &a.RefTID, &a.Summary, &a.Params, &a.State, &a.ErrorCode, &a.ErrorText, &a.PlannedAt, &a.DoneAt)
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
	if r.Action == "like_qzone" || r.Action == "comment_qzone" {
		at = at.Add(delayProfile(c))
	}
	err = tx.QueryRow(ctx, `INSERT INTO bot_profile_actions(source_id,module,action,origin,plugin_id,target_uin,ref_tid,payload_summary,payload,dedup_key,planned_at)
 VALUES($1,$2,$3,$4,NULLIF($5,''),$6,$7,$8,$9,$10,$11) ON CONFLICT(source_id,dedup_key) DO UPDATE SET dedup_key=excluded.dedup_key RETURNING id`, s.SourceID, profile.Module(r.Action), r.Action, origin, plugin, p.Target, p.TID, profileSummary(r.Action, params), params, key, at).Scan(&id)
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
		e = tx.QueryRow(ctx, `INSERT INTO bot_profile_assets(source_id,data) VALUES($1,$2) RETURNING id`, s.SourceID, data).Scan(&id)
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
	for _, action := range []string{"set_qq_avatar", "set_self_longnick", "set_diy_online_status", "set_qzone_profile", "send_qzone_msg", "get_qzone_feeds"} {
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
 AND ($7::int>0 OR NOT EXISTS(SELECT FROM bot_profile_actions WHERE source_id=$1 AND action=$3 AND state IN ('done','failed') AND started_at>$5::timestamptz-make_interval(secs=>$6)))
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

// ProfileMaterial reads public inspiration and only the target friend's public
// memory. No chat history or private_only branch exists in this query.
func (s *QQStore) ProfileMaterial(ctx context.Context, target string) (m profile.Material, err error) {
	m.Self = []string{}
	m.Friend = []string{}
	m.Images = []string{}
	rows, err := s.Pool.Query(ctx, `SELECT p.id FROM bot_profile_assets p WHERE p.source_id=$1
 AND NOT EXISTS(SELECT FROM bot_profile_actions a WHERE a.source_id=$1 AND a.action='set_qq_avatar' AND a.state='done' AND a.payload->>'file'='profile-asset:'||p.id::text)
 ORDER BY p.id DESC LIMIT 5`, s.SourceID)
	if err != nil {
		return m, err
	}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return m, err
		}
		m.Images = append(m.Images, fmt.Sprintf("profile-asset:%d", id))
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return m, err
	}
	rows, err = s.Pool.Query(ctx, `SELECT left(f.summary||' '||f.impression,600),
 ARRAY(SELECT image FROM jsonb_array_elements_text(f.images) AS images(image)
 WHERE NOT EXISTS(SELECT FROM bot_profile_actions a WHERE a.source_id=$1 AND a.action='set_qq_avatar' AND a.state='done' AND a.payload->>'file'=image))
 FROM bot_life_feeds f WHERE f.source_id=$1 AND f.state='ready' AND f.interest_score>=7 ORDER BY f.summarized_at DESC LIMIT (SELECT profile_context_limit FROM life_feed_config)`, s.SourceID)
	if err != nil {
		return m, err
	}
	for rows.Next() {
		var text string
		var imgs []string
		if err = rows.Scan(&text, &imgs); err != nil {
			rows.Close()
			return m, err
		}
		m.Self = append(m.Self, text)
		m.Images = append(m.Images, imgs...)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return m, err
	}
	rows, err = s.Pool.Query(ctx, `SELECT subject,left(fact_key||': '||full_body,600),id,revision FROM memory_fact_contents m WHERE source_id=$1 AND active AND external_allowed AND visibility_level='chat_shareable'
 AND NOT EXISTS(SELECT FROM memory_hidden_events h WHERE h.event_id=m.source_event_id)
 AND ((subject='bot_self' AND visibility='BOT_PUBLIC') OR (subject=$2 AND $2<>'' AND visibility IN ('PRIVATE','GROUP_ONLY') AND `+admittedMemoryFact+`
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
func (s *QQStore) PlanQzoneFeed(ctx context.Context, f napcat.QzoneFeed, now time.Time) error {
	c, err := s.ProfileConfig(ctx)
	if err != nil {
		return err
	}
	if f.TID == "" || !f.Uin.Positive() {
		return nil
	}
	raw, _ := json.Marshal(f)
	target := string(f.Uin)
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `INSERT INTO qzone_seen(source_id,target_uin,tid,seen_at) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, s.SourceID, target, f.TID, now)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO bot_profile_actions(source_id,module,action,origin,target_uin,ref_tid,payload,payload_summary,planned_at,dedup_key)
 VALUES($1,'qzone','qzone_interact','bot',$2,$3,$4,'好友公开动态',$5,$6) ON CONFLICT DO NOTHING`, s.SourceID, target, f.TID, raw, now.Add(delayProfile(c)), "feed:"+target+":"+f.TID)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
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
	// JSON contains only validated fields and asset references at this point.
	params, err := s.storeProfileImages(ctx, tx, a.Params)
	if err != nil {
		return false, err
	}
	summary := profileSummary(a.Action, a.Params)
	if a.Action == "set_qq_avatar" && a.Summary != "" {
		summary = a.Summary
	}
	_, err = tx.Exec(ctx, `UPDATE bot_profile_actions SET action=$2,payload=$3,payload_summary=$4,started_at=$5,error_code='' WHERE id=$1 AND source_id=$6 AND state='running'`, a.ID, a.Action, params, summary, now, s.SourceID)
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
	tag, err := tx.Exec(ctx, `UPDATE bot_profile_actions SET state=$3,error_code=$4,error_text=$4,done_at=$5 WHERE id=$1 AND source_id=$2 AND state='running'`, a.ID, s.SourceID, state, code, now)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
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
	if state == "done" && (a.Action == "set_qq_avatar" || a.Action == "set_self_longnick" || a.Action == "send_qzone_msg") {
		body := profileMemoryBody(a)
		_, err = tx.Exec(ctx, `INSERT INTO user_memories(source_id,subject,fact_key,body,visibility,visibility_level,thread_id,admin_curated,external_allowed,source_event_id,revision,memory_type)
 VALUES($1,'bot_self',$2,$3,'BOT_PUBLIC','chat_shareable',NULL,false,true,NULL,nextval('memory_version_seq'),'episodic')`, s.SourceID, fmt.Sprintf("形象与空间:%d:%s", a.ID, rand.Text()), body)
		if err != nil {
			return false, err
		}
	}
	return opened, tx.Commit(ctx)
}

func profileMemoryBody(a profile.Action) string {
	switch a.Action {
	case "set_self_longnick":
		var p napcat.LongNickParams
		_ = json.Unmarshal(a.Params, &p)
		return "我把QQ个性签名改成了：" + p.LongNick
	case "send_qzone_msg":
		var p napcat.QzonePostParams
		_ = json.Unmarshal(a.Params, &p)
		body := "我发了一条QQ空间说说：" + p.Content
		if len(p.Images) > 0 {
			body += "（带了配图）"
		}
		return body
	case "set_qq_avatar":
		if a.Summary != "" {
			return a.Summary
		}
		return "我换了新的QQ头像。"
	}
	return ""
}
