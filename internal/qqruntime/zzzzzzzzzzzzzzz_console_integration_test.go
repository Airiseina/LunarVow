//go:build integration

package qqruntime_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/app"
	"lunarvow/internal/config"
	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"lunarvow/internal/transport"
	"lunarvow/internal/worker/chat"
	"lunarvow/internal/worker/profile"
)

// Former control and memory phrases now finish through the production chat
// worker, including its before-reply semantic memory analysis.
func (f *phaseOne) replyNaturally() {
	f.t.Helper()
	t := f.turn(false, true)
	g := model.New(visualLedger{}, model.TRPC{}, model.Uniform(model.Target{Provider: "mock", Model: "mock"}), map[string]bool{"mock": true})
	w := chat.Worker{Gateway: g, Policy: f.p, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	w.Run(f.ctx, f.s, t)
}

func TestConsoleJSONAPIsAndCuratedEdits(t *testing.T) {
	f := phaseOneDB(t, "27561")
	const actor = "27562"
	f.set("friend", actor, 75)
	f.receive(1, actor, "", "聊聊周末咖啡", false, qq.GroupRoster{}, true)
	turn := f.turn(false, true)
	f.finish(turn, "")
	console := &store.Console{Pool: f.pool, Account: f.p.Account}
	models := store.Models{Pool: f.pool}
	gateway := model.New(models, model.TRPC{}, model.Uniform(model.Target{Provider: "mock", Model: "mock"}), map[string]bool{"mock": true})
	rsi := &store.RSI{Pool: f.pool, Defaults: config.RSI{}}
	h := transport.NewHTTP(app.StatusService{}, "admin", "fixture-password", slog.New(slog.NewTextHandler(io.Discard, nil)), transport.Options{Console: console, Models: &transport.ModelAdmin{Store: models, Gateway: gateway, Providers: []string{"mock"}}, Tasks: &store.Tasks{Pool: f.pool}, Library: &store.Library{Pool: f.pool, Account: f.p.Account}, Relations: &store.Relations{Pool: f.pool, Account: f.p.Account}, RSI: rsi})
	token := ""
	request := func(method, path string, value any) *httptest.ResponseRecorder {
		var body io.Reader
		if value != nil {
			raw, _ := json.Marshal(value)
			body = strings.NewReader(string(raw))
		}
		r := httptest.NewRequest(method, path, body)
		r.SetBasicAuth("admin", "fixture-password")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := request("GET", "/api/auth/session", nil)
	var auth struct {
		Token string `json:"csrf_token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &auth); err != nil {
		t.Fatal(err)
	}
	token = auth.Token
	for _, path := range []string{"models", "threads", "audit", "usage", "memories?layer=L0", "memories?layer=L1", "memories?layer=L2", "memories?layer=L3", "library", "stickers", "users", "groups", "tasks", "triggers", "rsi"} {
		w := request("GET", "/api/admin/"+path, nil)
		if w.Code != 200 || !json.Valid(w.Body.Bytes()) {
			t.Fatalf("GET %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	in := store.MemoryEdit{Thread: turn.Thread, Subject: actor, Key: "咖啡偏好", Body: "周末喝手冲", Visibility: "PRIVATE", Level: "private_only", External: true}
	w = request("POST", "/api/admin/memories", in)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var saved struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &saved)
	in.ID = saved.ID
	in.Body = "周末喝浅烘手冲"
	in.Level = "chat_shareable"
	if w = request("POST", "/api/admin/memories", in); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND active AND admin_curated AND visibility_level='chat_shareable' AND body='周末喝浅烘手冲'`, f.s.SourceID) != 1 {
		t.Fatal("JSON edit did not replace curated memory")
	}
	if w = request("POST", "/api/admin/triggers", map[string]string{"kind": "rsi"}); w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestConsoleLowScoreMemoryMaintenanceAndNaturalPhrases(t *testing.T) {
	f := phaseOneDB(t, "27501")
	const actor = "27511"
	f.set("friend", actor, 75)
	f.s.Memory.ClassifyConversations = true
	say := func(id int, text string) {
		f.receive(id, actor, "", text, false, qq.GroupRoster{}, true)
		f.replyNaturally()
		f.confirm()
	}
	say(1, "我喜欢玩星露谷")
	f.set("friend", actor, 12)
	say(2, "别在群里提我的偏好")
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND subject=$2 AND active AND visibility_level='private_only'`, f.s.SourceID, actor) != 1 {
		t.Fatal("low-score friend could not tighten privacy")
	}
	say(3, "可以在群里提我的偏好")
	say(4, "记住：新爱好=露营")
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND subject=$2 AND active`, f.s.SourceID, actor) != 1 || f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND active AND visibility_level='chat_shareable'`, f.s.SourceID) != 0 {
		t.Fatal("low-score maintenance authorized new data or broader sharing")
	}
	say(5, "把我的偏好忘掉吧")
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND subject=$2 AND active`, f.s.SourceID, actor) != 0 {
		t.Fatal("low-score forget failed")
	}
	for i, text := range []string{"/help", "/bot status", "/status", "仅本地记住：普通文字", "临时资料：普通.md=文字", "查看记忆：偏好", "回复进度", "停止回复", "开启配图"} {
		say(10+i, text)
	}
	if f.n(`SELECT count(*) FROM event_assignments a JOIN events e ON e.id=a.event_id WHERE e.source_id=$1 AND a.handler<>'chat'`, f.s.SourceID) != 0 {
		t.Fatal("ordinary phrase swallowed outside chat")
	}
	if f.n(`SELECT count(*) FROM actions WHERE source_id=$1 AND turn_id IS NULL`, f.s.SourceID) != 0 {
		t.Fatal("mechanical response bypassed chat worker")
	}
}

func TestConsoleCuratedMemoryRecallDiagnosticAndLibraryScope(t *testing.T) {
	f := phaseOneDB(t, "27521")
	const actor, other, group = "27522", "27523", "37521"
	f.set("friend", actor, 75)
	f.set("friend", other, 75)
	f.set("group", group, 80)
	for i, item := range []struct{ actor, group string }{{actor, ""}, {other, ""}, {actor, group}} {
		f.receive(i+1, item.actor, item.group, "今天聊聊远足路线", item.group != "", qq.GroupRoster{SenderIsFriend: true}, true)
		f.finish(f.turn(false, true), "")
	}
	var thread, groupThread string
	if err := f.pool.QueryRow(f.ctx, `SELECT id::text FROM threads WHERE logical_key=$1`, "qq:"+f.p.Account+":dm:"+actor).Scan(&thread); err != nil {
		t.Fatal(err)
	}
	if err := f.pool.QueryRow(f.ctx, `SELECT id::text FROM threads WHERE logical_key=$1`, "qq:"+f.p.Account+":group:"+group).Scan(&groupThread); err != nil {
		t.Fatal(err)
	}
	m := &memoryModels{calls: map[string]int{}}
	f.s.Memory = store.MemoryServices{Encoder: m, Reranker: m, Transform: m.transform}
	c := store.Console{Pool: f.pool, Account: f.p.Account, Memory: f.s.Memory}
	in := store.MemoryEdit{Thread: thread, Subject: actor, Key: "远足路线", Body: "私聊远足路线走青松山", Visibility: "PRIVATE", Level: "private_only", External: true}
	id, err := c.EditMemory(f.ctx, in, "test-admin")
	if err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM user_memories WHERE id=$1 AND admin_curated AND source_event_id IS NULL`, id) != 1 {
		t.Fatal("curated provenance missing")
	}
	before := func() string {
		var snapshot string
		if err := f.pool.QueryRow(f.ctx, `SELECT jsonb_build_array((SELECT count(*) FROM memory_embeddings),(SELECT count(*) FROM memory_dependencies),(SELECT coalesce(sum(hits),0) FROM user_memories),(SELECT count(*) FROM memory_summaries),(SELECT count(*) FROM events),(SELECT count(*) FROM turns))::text`).Scan(&snapshot); err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	snapshot := before()
	d, err := f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: thread, Actor: actor, Kind: "dm"}, "远足路线青松山")
	if err != nil || !d.Eligible || len(d.Stages) != 5 || len(d.Facts) == 0 {
		t.Fatal("diagnostic missing stages or curated memory", d, err)
	}
	if snapshot != before() {
		t.Fatal("read-only diagnostic mutated persistence")
	}
	groupResult, err := f.s.DiagnoseRecall(f.ctx, store.AccessScope{Thread: groupThread, Actor: actor, Kind: "group", Group: group}, "远足路线青松山")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(groupResult)
	if strings.Contains(string(raw), "青松山") {
		t.Fatal("sandbox exposed private-only memory to group")
	}
	for _, layer := range []string{"L0", "L1", "L2", "L3"} {
		if _, err := c.Memories(f.ctx, layer, ""); err != nil {
			t.Fatal("inspector", layer, err)
		}
	}
	for range 6 {
		progress, err := f.s.RunMemoryBatch(f.ctx, time.Now(), true)
		if err != nil {
			t.Fatal("manual compression", err)
		}
		if !progress {
			break
		}
	}
	if f.n(`SELECT count(*) FROM user_persona_nav WHERE source_id=$1`, f.s.SourceID) == 0 {
		t.Fatal("curated memory excluded from compaction")
	}
	library := store.Library{Pool: f.pool, Account: f.p.Account}
	if _, err := library.ImportTemporary(f.ctx, actor, "远足资料.md", "远足路线的终点是临时资料专属营地"); err != nil {
		t.Fatal(err)
	}
	for i, item := range []struct {
		actor, group string
		visible      bool
	}{{actor, "", false}, {other, "", false}, {actor, group, false}} {
		f.receive(i+10, item.actor, item.group, "远足路线的终点在哪？", item.group != "", qq.GroupRoster{SenderIsFriend: true}, true)
		turn := f.turn(false, true)
		messages, err := f.s.PrepareContext(f.ctx, turn)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(messages)
		if strings.Contains(string(raw), "专属营地") != item.visible {
			t.Fatal("temporary library scope", item)
		}
		f.finish(turn, "")
	}
}

func TestConsoleAdminCommandsQueueAndScoreReplay(t *testing.T) {
	f := phaseOneDB(t, "27541")
	const actor, group = "27542", "37541"
	f.receive(1, f.admin, "", "/bot relation "+actor+" 73", false, qq.GroupRoster{}, true)
	f.confirm()
	f.receive(1, f.admin, "", "/bot relation "+actor+" 73", false, qq.GroupRoster{}, false)
	if f.n(`SELECT score FROM qq_relations WHERE source_id=$1 AND actor_id=$2`, f.s.SourceID, actor) != 73 || f.n(`SELECT count(*) FROM affinity_ledger WHERE source_id=$1 AND target_id=$2 AND change_reason='admin_set' AND raw_message_id='1'`, f.s.SourceID, actor) != 1 {
		t.Fatal("QQ direct score not idempotent")
	}
	f.receive(2, f.admin, "", "/bot group "+group+" 85", false, qq.GroupRoster{}, true)
	f.confirm()
	f.receive(3, f.admin, "", "/bot trigger memory", false, qq.GroupRoster{}, true)
	f.confirm()
	if f.n(`SELECT count(*) FROM admin_triggers WHERE source_id=$1 AND kind='memory' AND state='queued'`, f.s.SourceID) != 1 {
		t.Fatal("trigger executed inside ingress or was not queued")
	}
	job, err := f.s.ClaimAdminTrigger(f.ctx)
	if err != nil || job == nil {
		t.Fatal(err)
	}
	if err = f.s.FinishAdminTrigger(f.ctx, job, "本轮测试完成", false); err != nil {
		t.Fatal(err)
	}
	f.confirm()
	f.receive(4, f.admin, "", "/help", false, qq.GroupRoster{}, true)
	f.confirm()
}

func TestConsoleManualDMAndRSIKeepRealClockAndBudget(t *testing.T) {
	f := phaseOneDB(t, "27581")
	const actor = "27582"
	f.set("friend", actor, 85)
	f.p.ProactiveDM = true
	if err := f.s.ConfigurePrivateChat(f.ctx, f.p); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, _, err := f.s.SchedulePrivateChat(f.ctx, f.p, []string{actor}, now, true); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM events WHERE source_id=$1 AND kind='qq_dm_open' AND proactive_until>clock_timestamp()`, f.s.SourceID) != 1 {
		t.Fatal("manual DM expired at the automatic window boundary")
	}
	if _, _, err := f.s.SchedulePrivateChat(f.ctx, f.p, []string{actor}, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM events WHERE source_id=$1 AND kind='qq_dm_open'`, f.s.SourceID) != 1 {
		t.Fatal("manual DM bypassed the global two-minute interval")
	}
	turn := f.turn(true, true)
	f.finish(turn, "今天过得怎么样？")
	f.confirm()
	g := rsiGateway(f, nil, model.Target{Provider: "mock", Model: "critic"})
	service := rsiService(f, g)
	f.sql(`UPDATE rsi_deliveries SET confirmed_at=now()-interval '3 hours' WHERE source_id=$1`, f.s.SourceID)
	if progress, err := service.RunBatch(f.ctx, f.s.SourceID, time.Now(), true); err != nil || !progress {
		t.Fatal("manual RSI", progress, err)
	}
	if f.n(`SELECT count(*) FROM rsi_watermarks WHERE source_id=$1 AND night=(now() AT TIME ZONE 'Asia/Shanghai')::date AND used=1`, f.s.SourceID) != 1 {
		t.Fatal("manual RSI used a fabricated clock or skipped budget")
	}
}

func TestAdminStopMissingThread(t *testing.T) {
	f := phaseOneDB(t, "94971")
	for i, kind := range []string{"dm", "group"} {
		f.receive(i+1, f.admin, "", "/bot stop "+kind+" 94972", false, qq.GroupRoster{}, true)
		f.confirm()
	}
	if f.n(`SELECT count(*) FROM actions a JOIN outbox o ON o.action_id=a.id WHERE a.source_id=$1 AND o.status='confirmed' AND o.payload::text LIKE '%未找到该会话%'`, f.s.SourceID) != 2 {
		t.Fatal("missing stop response")
	}
}

func TestRestrictedQzoneAuditAndPublicContext(t *testing.T) {
	f := phaseOneDB(t, "94973")
	profileConfig(t, f)
	for _, params := range []string{`{"content":"public-example","ugc_right":4}`, `{"content":"private-example","ugc_right":64}`, `{"content":"limited-example","ugc_right":16,"target_uins":["94974"]}`} {
		id, err := f.s.EnqueueProfile(f.ctx, profile.Request{Action: "send_qzone_msg", Params: json.RawMessage(params)}, "admin", "")
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		f.sql(`UPDATE bot_profile_actions SET planned_at=$2 WHERE id=$1`, id, now)
		a, ok, err := f.s.ClaimProfile(f.ctx, "qzone", now)
		if err != nil || !ok || a.ID != id {
			t.Fatal("claim", ok, err)
		}
		if _, err = f.s.FinishProfile(f.ctx, a, "done", "", false, now); err != nil {
			t.Fatal(err)
		}
	}
	if f.n(`SELECT count(*) FROM bot_profile_actions WHERE source_id=$1 AND state='done' AND action='send_qzone_msg'`, f.s.SourceID) != 3 {
		t.Fatal("lost audit record")
	}
	if f.n(`SELECT count(*) FROM user_memories WHERE source_id=$1 AND subject='bot_self' AND visibility='BOT_PUBLIC' AND external_allowed`, f.s.SourceID) != 1 {
		t.Fatal("incorrect public promotion")
	}
	m, err := f.s.ProfileMaterial(f.ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(m)
	if err != nil || !strings.Contains(m.LifeState, "public-example") || strings.Contains(string(b), "private-example") || strings.Contains(string(b), "limited-example") || strings.Contains(string(b), "94974") {
		t.Fatal("incorrect public profile context", err)
	}
}

func TestQuotedVideoCardsFromUserAndConfirmedBot(t *testing.T) {
	f := phaseOneDB(t, "94975")
	f.receive(1, "94976", "", "https://www.bilibili.com/video/av12345", false, qq.GroupRoster{}, true)
	x := f.turn(false, true)
	x.VideoShare = &qq.VideoShare{Title: "推荐", URL: "https://www.bilibili.com/video/av56789"}
	f.finish(x, "推荐")
	f.confirm()
	for i, ref := range []struct{ id, aid string }{{"1", "12345"}, {"700001", "56789"}} {
		f.receive(i+2, "94976", "", "这个讲了啥", false, qq.GroupRoster{}, true, ref.id)
		x = f.turn(false, true)
		if _, err := f.s.PrepareContext(f.ctx, x); err != nil {
			t.Fatal(err)
		}
		if len(x.Message.VideoCards) != 1 || x.Message.VideoCards[0].AID != ref.aid {
			t.Fatal("missing quoted card", ref.id, x.Message.VideoCards)
		}
		f.finish(x, "收到")
		f.confirm()
	}
}
