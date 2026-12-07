//go:build integration

package qqruntime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/app"
	"lunarvow/internal/napcat"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"lunarvow/internal/transport"
	"lunarvow/internal/worker/profile"
)

type profileWire struct {
	send    func(context.Context, string, map[string]any) (napcat.Response, error)
	friends []string
}

func (w profileWire) Send(ctx context.Context, a string, p map[string]any, _ string) (napcat.Response, bool, error) {
	r, e := w.send(ctx, a, p)
	return r, true, e
}
func (w profileWire) FriendIDs(context.Context) ([]string, error) { return w.friends, nil }
func profileConfig(t *testing.T, f *phaseOne) profile.Config {
	t.Helper()
	original, err := f.s.ProfileConfig(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		_ = f.s.SaveProfileConfig(ctx, original)
	})
	c := original
	c.AvatarEnabled = true
	c.LongNickEnabled = true
	c.PostEnabled = true
	c.BrowseEnabled = true
	c.LikeEnabled = true
	c.CommentEnabled = true
	c.ActiveStartHour = 0
	c.ActiveEndHour = 24
	if err = f.s.SaveProfileConfig(f.ctx, c); err != nil {
		t.Fatal(err)
	}
	return c
}
func TestProfileSQLFrequencyBoundaries(t *testing.T) {
	f := phaseOneDB(t, "93801")
	profileConfig(t, f)
	now := time.Now()
	for _, tc := range []struct {
		action, params string
		limit          int
		interval       time.Duration
	}{
		{"set_qq_avatar", `{"file":"https://example.com/a.gif"}`, 1, 7 * 24 * time.Hour},
		{"set_self_longnick", `{"longNick":"慢慢来"}`, 1, 3 * 24 * time.Hour},
		{"send_qzone_msg", `{"content":"今天听爵士"}`, 1, 0},
		{"like_qzone", `{"tid":"a","target_uin":"93802"}`, 15, 0},
		{"comment_qzone", `{"tid":"a","target_uin":"93802","content":"真好听"}`, 5, 0},
	} {
		t.Run(tc.action, func(t *testing.T) {
			for i := 0; i <= tc.limit; i++ {
				id, e := f.s.EnqueueProfile(f.ctx, profile.Request{Action: tc.action, Params: json.RawMessage(tc.params)}, "admin", "")
				if e != nil {
					t.Fatal(e)
				}
				// Exercise automatic quotas; explicit administrator tests bypass them.
				f.sql(`UPDATE bot_profile_actions SET planned_at=$2,origin='bot' WHERE id=$1`, id, now)
				a, ok, e := f.s.ClaimProfile(f.ctx, profile.Module(tc.action), now)
				if e != nil || !ok || a.ID != id {
					t.Fatal(a, ok, e)
				}
				allowed, e := f.s.ReserveProfile(f.ctx, a, now)
				if e != nil {
					t.Fatal(e)
				}
				if allowed != (i < tc.limit) {
					t.Fatal(i, allowed)
				}
				if allowed {
					if _, e = f.s.FinishProfile(f.ctx, a, "done", "", false, now); e != nil {
						t.Fatal(e)
					}
				} else {
					at := now.Add(tc.interval)
					if tc.interval == 0 {
						at = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.FixedZone("CST", 8*3600)).AddDate(0, 0, 1)
					}
					if tc.interval > 0 {
						_, ok, e = f.s.ClaimProfile(f.ctx, profile.Module(tc.action), at.Add(-time.Microsecond))
						if e != nil || ok {
							t.Fatal("early", ok, e)
						}
					}
					a, ok, e = f.s.ClaimProfile(f.ctx, profile.Module(tc.action), at)
					if e != nil || !ok {
						t.Fatal("boundary claim", ok, e)
					}
					ok, e = f.s.ReserveProfile(f.ctx, a, at)
					if e != nil || !ok {
						t.Fatal("boundary", ok, e)
					}
					if _, e = f.s.FinishProfile(f.ctx, a, "done", "", false, at); e != nil {
						t.Fatal(e)
					}
				}
			}
		})
	}
}
func TestProfilePrivacyRecallDelayAndIndependentBreakers(t *testing.T) {
	f := phaseOneDB(t, "93811")
	profileConfig(t, f)
	const actor = "93812"
	const group = "93813"
	f.set("friend", actor, 80)
	f.set("friend", "93814", 59)
	roster := qq.GroupRoster{SenderIsFriend: true}
	f.receive(1, actor, "", "爵士音乐", false, roster, true)
	f.receive(2, actor, group, "看看头像", true, roster, true)
	var thread string
	if e := f.pool.QueryRow(f.ctx, `SELECT id::text FROM threads WHERE logical_key=$1`, "qq:"+f.s.Account+":dm:"+actor).Scan(&thread); e != nil {
		t.Fatal(e)
	}
	f.sql(`INSERT INTO user_memories(source_id,thread_id,subject,fact_key,body,visibility,visibility_level,admin_curated,external_allowed,revision) VALUES
 ($1,$2,$3,'私事','PRIVATE_SENTINEL_938','PRIVATE','private_only',true,true,nextval('memory_version_seq')),
 ($1,$2,$3,'公开爱好','喜欢爵士','PRIVATE','chat_shareable',true,true,nextval('memory_version_seq'))`, f.s.SourceID, thread, actor)
	f.sql(`INSERT INTO user_memories(source_id,subject,fact_key,body,visibility,visibility_level,admin_curated,external_allowed,revision) VALUES($1,'bot_self','爵士见闻','最近听到一首很喜欢的爵士','BOT_PUBLIC','chat_shareable',false,true,nextval('memory_version_seq'))`, f.s.SourceID)
	var alerts int
	var sent []string
	risk := false
	wire := profileWire{friends: []string{actor, "93814"}, send: func(ctx context.Context, action string, p map[string]any) (napcat.Response, error) {
		// NOWAIT succeeds only if the worker committed its reservation before IO.
		tx, e := f.pool.Begin(ctx)
		if e != nil {
			return napcat.Response{}, e
		}
		defer tx.Rollback(ctx)
		if _, e = tx.Exec(ctx, `SELECT id FROM bot_profile_actions WHERE source_id=$1 FOR UPDATE NOWAIT`, f.s.SourceID); e != nil {
			return napcat.Response{}, e
		}
		if strings.Contains(fmt.Sprint(p), "PRIVATE_SENTINEL") {
			t.Fatal(p)
		}
		sent = append(sent, action)
		zero := 0
		if action == "get_qzone_feeds" {
			return napcat.Response{Status: "ok", Retcode: &zero, Data: json.RawMessage(fmt.Sprintf(`{"feeds":[{"uin":"%s","tid":"jazz","content":"爵士音乐"},{"uin":"93814","tid":"low"},{"uin":"93815","tid":"stranger"}]}`, actor))}, nil
		}
		if risk && action == "send_qzone_msg" {
			code := 1200
			return napcat.Response{Status: "failed", Retcode: &code, Wording: "Cookie expired secret-cookie"}, nil
		}
		return napcat.Response{Status: "ok", Retcode: &zero, Data: json.RawMessage(`{"message_id":42}`)}, nil
	}}
	clock := time.Now()
	decisions := 0
	w := profile.Worker{Repo: f.s, Client: wire, Now: func() time.Time { return clock }, Notify: func(_ context.Context, text string) error {
		alerts++
		if strings.Contains(text, "secret-cookie") {
			t.Fatal(text)
		}
		return nil
	}, ReviewAvatar: func(context.Context, string) (profile.Review, error) {
		return profile.Review{Score: 8, Description: "蓝色月亮头像"}, nil
	}, Decide: func(ctx context.Context, action string, _ json.RawMessage, m profile.Material) (profile.Decision, error) {
		raw, _ := json.Marshal(m)
		if strings.Contains(string(raw), "PRIVATE_SENTINEL") {
			t.Fatal(string(raw))
		}
		decisions++
		if action == "qzone_interact" {
			if !strings.Contains(string(raw), "喜欢爵士") {
				t.Fatal(string(raw))
			}
			return profile.Decision{Action: "comment_qzone", Params: json.RawMessage(`{"content":"爵士真好听"}`)}, nil
		}
		return profile.Decision{Action: action, Params: json.RawMessage(`{"content":"爵士音乐见闻","longNick":"听点爵士"}`)}, nil
	}}
	if e := w.Tick(f.ctx, "qzone"); e != nil {
		t.Fatal(e)
	}
	if f.n(`SELECT count(*) FROM qzone_seen WHERE source_id=$1`, f.s.SourceID) != 1 {
		t.Fatal("ineligible feed retained")
	}
	var at time.Time
	if e := f.pool.QueryRow(f.ctx, `SELECT planned_at FROM bot_profile_actions WHERE source_id=$1 AND action='qzone_interact'`, f.s.SourceID).Scan(&at); e != nil {
		t.Fatal(e)
	}
	if at.Sub(clock) < 5*time.Minute || at.Sub(clock) > 40*time.Minute {
		t.Fatal("delay", at.Sub(clock))
	}
	// The same feed cannot create a second plan, including after restart.
	if _, e := f.s.PlanQzoneFeed(f.ctx, napcat.QzoneFeed{Uin: actor, TID: "jazz"}, clock, false); e != nil {
		t.Fatal(e)
	}
	if f.n(`SELECT count(*) FROM bot_profile_actions WHERE source_id=$1 AND ref_tid='jazz'`, f.s.SourceID) != 1 {
		t.Fatal("seen dedup")
	}
	clock = at.Add(time.Second)
	if e := w.Tick(f.ctx, "qzone"); e != nil {
		t.Fatal(e)
	}
	if e := w.Tick(f.ctx, "profile"); e != nil {
		t.Fatal(e)
	}
	// Explicit avatar input exercises vision + memory without an image fixture service.
	id, e := f.s.EnqueueProfile(f.ctx, profile.Request{Action: "set_qq_avatar", Params: json.RawMessage(`{"file":"https://example.com/avatar.gif"}`)}, "admin", "")
	if e != nil {
		t.Fatal(e)
	}
	f.sql(`UPDATE bot_profile_actions SET planned_at=$2 WHERE id=$1`, id, clock)
	if e = w.Tick(f.ctx, "profile"); e != nil {
		t.Fatal(e)
	}
	for _, kind := range []string{"dm", "group"} {
		var tid string
		if e = f.pool.QueryRow(f.ctx, `SELECT id::text FROM threads WHERE logical_key LIKE 'qq:'||$1||':%' AND kind=$2`, f.s.Account, kind).Scan(&tid); e != nil {
			t.Fatal(e)
		}
		for _, query := range []string{"爵士音乐见闻", "蓝色月亮头像"} {
			d, e := f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: tid, Actor: actor, Kind: kind}, query)
			if e != nil {
				t.Fatal(e)
			}
			found := false
			for _, fact := range d.Facts {
				found = found || fact.Subject == "bot_self"
			}
			if !found {
				t.Fatalf("%s/%s: %+v", kind, query, d.Facts)
			}
		}
	}
	material, e := f.s.ProfileMaterial(f.ctx, actor)
	if e != nil {
		t.Fatal(e)
	}
	f.sql(`UPDATE user_memories SET visibility_level='private_only' WHERE source_id=$1 AND subject=$2 AND fact_key='公开爱好'`, f.s.SourceID, actor)
	if current, e := f.s.ProfileMaterialCurrent(f.ctx, material.Versions); e != nil || current {
		t.Fatal("visibility change not observed", current, e)
	}
	clock = clock.AddDate(0, 0, 1)
	risk = true
	if _, e = f.s.EnqueueProfile(f.ctx, profile.Request{Action: "send_qzone_msg", Params: json.RawMessage(`{"content":"公开文字"}`)}, "admin", ""); e != nil {
		t.Fatal(e)
	}
	if e = w.Tick(f.ctx, "qzone"); e != nil {
		t.Fatal(e)
	}
	if f.n(`SELECT count(*) FROM bot_circuit_breakers WHERE source_id=$1 AND module='qzone' AND state='open'`, f.s.SourceID) != 1 || alerts != 1 {
		t.Fatal("breaker", alerts)
	}
	if e = w.Tick(f.ctx, "qzone"); e != nil {
		t.Fatal(e)
	}
	if alerts != 1 {
		t.Fatal("duplicate alert")
	}
	if _, _, e = wire.Send(f.ctx, "send_private_msg", map[string]any{"message": "正常聊天"}, "chat"); e != nil {
		t.Fatal(e)
	}
	if f.n(`SELECT count(*) FROM bot_circuit_breakers WHERE source_id=$1 AND module='profile' AND state='open'`, f.s.SourceID) != 0 {
		t.Fatal("cross-module breaker")
	}
	if decisions == 0 || len(sent) == 0 {
		t.Fatal("no model or wire calls")
	}
}
func TestProfilePluginGrantDedupAndRevocation(t *testing.T) {
	f := phaseOneDB(t, "93821")
	profileConfig(t, f)
	repo := store.ExternalPlugins{Pool: f.pool, SourceID: f.s.SourceID, AdminID: f.admin}
	s := &pluginhost.ExternalService{Open: func(context.Context) (pluginhost.ExternalRepository, error) { return repo, nil }}
	token, sync, e := s.Connect(f.ctx, pluginhost.PluginConnect{ExternalManifest: store.ExternalManifest{PluginID: "profile-fixture", Name: "形象测试"}})
	if e != nil {
		t.Fatal(e)
	}
	h := transport.NewHTTP(app.StatusService{}, "admin", "password", slog.New(slog.NewTextHandler(io.Discard, nil)), transport.Options{ExternalPlugins: s})
	call := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/plugins/v1/profile-actions", strings.NewReader(`{"action":"set_self_longnick","params":{"longNick":"听爵士"},"dedup_key":"one"}`))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := call(); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = repo.GrantPluginCapabilities(f.ctx, sync.PluginID, []string{"profile_write"}, "fixture"); e != nil {
		t.Fatal(e)
	}
	for range 2 {
		if w := call(); w.Code != 202 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if f.n(`SELECT count(*) FROM bot_profile_actions WHERE source_id=$1`, f.s.SourceID) != 1 {
		t.Fatal("dedup")
	}
	if e = repo.GrantPluginCapabilities(f.ctx, sync.PluginID, []string{}, "fixture"); e != nil {
		t.Fatal(e)
	}
	a, ok, e := f.s.ClaimProfile(f.ctx, "profile", time.Now())
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	ok, e = f.s.ReserveProfile(f.ctx, a, time.Now())
	if e != nil || ok {
		t.Fatal("revocation", ok, e)
	}
}
