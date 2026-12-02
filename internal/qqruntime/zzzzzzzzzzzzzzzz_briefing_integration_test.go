//go:build integration

package qqruntime_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"lunarvow/internal/app"
	"lunarvow/internal/diagnostics"
	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
	"lunarvow/internal/qqruntime"
	"lunarvow/internal/store"
	"lunarvow/internal/transport"
	"lunarvow/internal/worker/briefing"
	"lunarvow/migrations"
)

func TestBriefingAdminAPIAndCommands(t *testing.T) {
	f := phaseOneDB(t, "29831")
	previous, e := f.s.BriefingConfig(f.ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer f.s.SaveBriefingConfig(f.ctx, previous, "cleanup")
	h := transport.NewHTTP(app.StatusService{}, "admin", "fixture-password", slog.New(slog.NewTextHandler(io.Discard, nil)), transport.Options{Console: &store.Console{Pool: f.pool, Account: f.p.Account, AdminID: f.admin}})
	token := ""
	request := func(method, path string, input any) *httptest.ResponseRecorder {
		var body io.Reader
		if input != nil {
			raw, _ := json.Marshal(input)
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
	json.Unmarshal(w.Body.Bytes(), &auth)
	if w = request("POST", "/api/admin/briefing/config", previous); w.Code != 403 {
		t.Fatal("missing CSRF accepted", w.Code)
	}
	token = auth.Token
	c := previous
	c.Enabled = true
	c.PushTimeBJ = "22:15"
	c.MaxItems = 6
	if w = request("POST", "/api/admin/briefing/config", c); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = request("POST", "/api/admin/briefing/recipients", briefing.Recipient{Kind: "dm", TargetID: "020002", Enabled: true}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("topic") != "go" {
			t.Error("probe lost query")
		}
		io.WriteString(w, `<rss><channel><item><title>API实测</title><link>https://example.org/api-test</link></item></channel></rss>`)
	}))
	defer feed.Close()
	source := briefing.SourceConfig{Name: "API测试源", Kind: "rss", URL: feed.URL + "?topic=go", Enabled: true}
	if w = request("POST", "/api/admin/briefing/sources", source); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = request("POST", "/api/admin/briefing/sources/probe", source); w.Code != 200 || !strings.Contains(w.Body.String(), `"hits":1`) {
		t.Fatal(w.Code, w.Body.String())
	}
	sources, e := f.s.BriefingSources(f.ctx)
	if e != nil {
		t.Fatal(e)
	}
	for _, s := range sources {
		if s.Name == source.Name {
			if f.n(`SELECT count(*) FROM audit_log WHERE object_kind='briefing' AND object_key=$1`, "source:"+strconv.FormatInt(s.ID, 10)) == 0 {
				t.Fatal("source audit lost row ID")
			}
			if w = request("DELETE", "/api/admin/briefing/sources/"+strconv.FormatInt(s.ID, 10), nil); w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
		}
	}
	recipients, e := f.s.BriefingRecipients(f.ctx)
	if e != nil || len(recipients) != 1 || recipients[0].TargetID != "20002" {
		t.Fatal("recipient number normalization", recipients, e)
	}
	if w = request("DELETE", "/api/admin/briefing/recipients/"+strconv.FormatInt(recipients[0].ID, 10), nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = request("GET", "/api/admin/briefing", nil); w.Code != 200 || !strings.Contains(w.Body.String(), f.admin) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = request("POST", "/api/admin/triggers", map[string]string{"kind": "briefing"}); w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = request("POST", "/api/admin/briefing/sources", briefing.SourceConfig{Kind: "rss", Name: "非法源", URL: "file:///tmp/a"}); w.Code != 400 {
		t.Fatal("bad scheme accepted", w.Code)
	}
	f.receive(1, f.admin, "", "/bot briefing limit 9", false, qq.GroupRoster{}, true)
	updated, e := f.s.BriefingConfig(f.ctx)
	if e != nil || updated.MaxItems != 9 {
		t.Fatal(updated, e)
	}
	f.receive(2, "29832", "", "/bot briefing off", false, qq.GroupRoster{}, true)
	updated, e = f.s.BriefingConfig(f.ctx)
	if e != nil || !updated.Enabled || updated.MaxItems != 9 || updated.PushTimeBJ != "22:15" {
		t.Fatal("ordinary user changed config", updated, e)
	}
	if f.n(`SELECT count(*) FROM audit_log WHERE object_kind='briefing' AND object_key=$1`, "config:"+f.s.SourceID) == 0 {
		t.Fatal("audit query failed")
	}
}

func TestBriefingMigration25To26RoundTrip(t *testing.T) {
	f := phaseOneDB(t, "29801")
	name := "briefing_upgrade_" + strings.ToLower(rand.Text())
	schema := pgx.Identifier{name}.Sanitize()
	f.sql("CREATE SCHEMA " + schema)
	defer f.sql("DROP SCHEMA " + schema + " CASCADE")
	cfg := f.pool.Config().ConnConfig.Copy()
	cfg.RuntimeParams["search_path"] = schema + ",public"
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	p, e := goose.NewProvider(goose.DialectPostgres, db, migrations.FS, goose.WithTableName(name+".goose_db_version"))
	if e != nil {
		t.Fatal(e)
	}
	for _, step := range []struct {
		up      bool
		version int64
	}{{true, 25}, {true, 26}, {false, 25}, {true, 26}} {
		if step.up {
			_, e = p.UpTo(f.ctx, step.version)
		} else {
			_, e = p.DownTo(f.ctx, step.version)
		}
		if e != nil {
			t.Fatal(e)
		}
	}
	var count int
	if e = db.QueryRowContext(f.ctx, `SELECT count(*) FROM briefing_config WHERE NOT enabled AND max_items=10 AND push_time_bj='21:30'`).Scan(&count); e != nil || count != 1 {
		t.Fatal("migration defaults", count, e)
	}
}

func TestBriefingHotConfigClaimAndManualWindow(t *testing.T) {
	f := phaseOneDB(t, "29811")
	c, e := f.s.BriefingConfig(f.ctx)
	if e != nil {
		t.Fatal(e)
	}
	previous := c
	t.Cleanup(func() {
		f.s.SaveBriefingConfig(f.ctx, previous, "test cleanup")
		f.sql(`UPDATE briefing_config SET last_scheduled_day=''`)
	})
	now := time.Now().In(time.FixedZone("BJ", 8*3600))
	c.Enabled = true
	c.PushTimeBJ = "23:59"
	c.MaxItems = 3
	if e = f.s.SaveBriefingConfig(f.ctx, c, "test"); e != nil {
		t.Fatal(e)
	}
	early := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, now.Location())
	if id, _, e := f.s.ClaimBriefing(f.ctx, early, false); e != nil || id != 0 {
		t.Fatal("ran before hot time", id, e)
	}
	c.PushTimeBJ = "10:00"
	c.MaxItems = 7
	if e = f.s.SaveBriefingConfig(f.ctx, c, "test"); e != nil {
		t.Fatal(e)
	}
	f.sql(`UPDATE briefing_config SET last_scheduled_day=''`)
	manual, hot, e := f.s.ClaimBriefing(f.ctx, early, true)
	if e != nil || manual == 0 || hot.MaxItems != 7 {
		t.Fatal(manual, hot, e)
	}
	f.sql(`UPDATE briefing_runs SET state='empty',finished_at=now() WHERE id=$1`, manual)
	const workers = 6
	ids := make(chan int64, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() { id, _, e := f.s.ClaimBriefing(f.ctx, early, false); ids <- id; errs <- e })
	}
	wg.Wait()
	close(ids)
	close(errs)
	claimed := 0
	for id := range ids {
		if id != 0 {
			claimed++
			f.sql(`UPDATE briefing_runs SET state='empty',finished_at=now() WHERE id=$1`, id)
		}
	}
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	if claimed != 1 {
		t.Fatal("daily claim", claimed)
	}
	if id, _, e := f.s.ClaimBriefing(f.ctx, early, false); e != nil || id != 0 {
		t.Fatal("restart replayed day", id, e)
	}
}

func TestBriefingPipelineForwardFallbackAndSideEffectIsolation(t *testing.T) {
	f := phaseOneDB(t, "29821")
	f.sql(`DELETE FROM briefing_runs WHERE source_id=$1`, f.s.SourceID)
	f.sql(`DELETE FROM briefing_seen_items WHERE source_id=$1`, f.s.SourceID)
	c, e := f.s.BriefingConfig(f.ctx)
	if e != nil {
		t.Fatal(e)
	}
	previous := c
	c.Enabled = false
	c.Topics = []string{}
	c.MaxItems = 3
	if e = f.s.SaveBriefingConfig(f.ctx, c, "test"); e != nil {
		t.Fatal(e)
	}
	defer f.s.SaveBriefingConfig(f.ctx, previous, "cleanup")
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<rss><channel><item><title>游戏新动态</title><link>https://example.org/briefing-test</link><description>已验证的原始资讯摘录</description></item></channel></rss>`)
	}))
	defer feed.Close()
	source := briefing.SourceConfig{Name: "集成RSS", Kind: "rss", URL: feed.URL + "?topic=games", Enabled: true}
	if e = f.s.SaveBriefingSource(f.ctx, source, "test"); e != nil {
		t.Fatal(e)
	}
	defer f.sql(`DELETE FROM briefing_sources WHERE name='集成RSS'`)
	for _, r := range []briefing.Recipient{{Kind: "dm", TargetID: "20002", Enabled: true}, {Kind: "group", TargetID: "30005", Enabled: true}, {Kind: "group", TargetID: "39999", Enabled: true}, {Kind: "dm", TargetID: "20099", Enabled: true}} {
		if e = f.s.SaveBriefingRecipient(f.ctx, r, "test"); e != nil {
			t.Fatal(e)
		}
	}
	var mu sync.Mutex
	sent := []request{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, e := websocket.Accept(w, r, nil)
		if e != nil {
			return
		}
		defer conn.CloseNow()
		for {
			var req request
			if wsjson.Read(r.Context(), conn, &req) != nil {
				return
			}
			data := any(map[string]any{"message_id": 90001})
			ret := 0
			status := "ok"
			switch req.Action {
			case "get_login_info":
				data = map[string]string{"user_id": f.p.Account}
			case "get_status":
				data = map[string]bool{"online": true}
			case "get_friend_list":
				data = []map[string]int{{"user_id": 20002}}
			default:
				mu.Lock()
				sent = append(sent, req)
				mu.Unlock()
				if req.Action == "send_private_forward_msg" && string(req.Params["user_id"]) == "20002" {
					ret = 1404
					status = "failed"
				}
				if string(req.Params["group_id"]) == "30005" {
					ret = 100
					status = "failed"
				}
			}
			if wsjson.Write(r.Context(), conn, map[string]any{"echo": req.Echo, "status": status, "retcode": ret, "data": data}) != nil {
				return
			}
		}
	}))
	defer server.Close()
	client := diagnostics.NewClient()
	defer client.CloseIdleConnections()
	onebot := napcat.New("ws"+strings.TrimPrefix(server.URL, "http"), "test-token", f.p.Account, time.Second, client)
	f.p.DisabledGroups["39999"] = true
	work, cancel := context.WithCancel(f.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		qqruntime.Runtime{Client: onebot, Pool: f.pool, Policy: f.p, AdminID: f.admin, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}.Run(work)
	}()
	defer func() { cancel(); <-done }()
	eventually(t, "briefing OneBot ready", onebot.Ready)
	// Preserve an existing fatigue count and verify no chat or scoring writes.
	f.set("friend", "20002", 70)
	f.sql(`UPDATE qq_relations SET unanswered_proactive_count=1 WHERE source_id=$1 AND actor_id='20002'`, f.s.SourceID)
	ledgerBefore := f.n(`SELECT count(*) FROM affinity_ledger WHERE source_id=$1`, f.s.SourceID)
	f.s.BriefingCollector = &briefing.Collector{}
	f.s.BriefingConsumer = briefing.BriefingConsumer{Summarize: func(context.Context, []briefing.Candidate, int) ([]briefing.Item, error) {
		return nil, io.ErrUnexpectedEOF
	}}
	result, e := f.s.RunBriefing(f.ctx, time.Now(), true)
	if e != nil || !strings.Contains(result, "送达 2 个") {
		t.Fatal(result, e)
	}
	mu.Lock()
	requests := append([]request{}, sent...)
	mu.Unlock()
	fallbacks := 0
	for _, r := range requests {
		if r.Action == "send_private_msg" && string(r.Params["user_id"]) == "20002" {
			fallbacks++
		}
		if string(r.Params["group_id"]) == "39999" || string(r.Params["user_id"]) == "20099" {
			t.Fatal("ineligible target sent")
		}
	}
	if fallbacks != 1 {
		t.Fatal("protocol fallback count", fallbacks)
	}
	if f.n(`SELECT count(*) FROM affinity_ledger WHERE source_id=$1`, f.s.SourceID) != ledgerBefore || f.n(`SELECT unanswered_proactive_count FROM qq_relations WHERE source_id=$1 AND actor_id='20002'`, f.s.SourceID) != 1 || f.n(`SELECT count(*) FROM qq_messages q JOIN events e ON e.id=q.event_id WHERE e.source_id=$1`, f.s.SourceID) != 0 || f.n(`SELECT count(*) FROM rsi_deliveries WHERE source_id=$1`, f.s.SourceID) != 0 {
		t.Fatal("briefing polluted chat, affinity, fatigue or RSI input")
	}
	if f.n(`SELECT count(*) FROM briefing_seen_items WHERE source_id=$1`, f.s.SourceID) != 2 {
		t.Fatal("delivered fingerprints absent")
	}
	// A second manual run sees the 72-hour dedup ledger, producing an empty edition.
	result, e = f.s.RunBriefing(f.ctx, time.Now(), true)
	if e != nil || !strings.Contains(result, "精选 0 条") {
		t.Fatal("72h dedup", result, e)
	}
	f.s.AdminID = ""
	if _, e = f.s.RunBriefing(f.ctx, time.Now(), true); e == nil || !strings.Contains(e.Error(), "ADMIN_ID") {
		t.Fatal("missing required admin not reported", e)
	}
}
