//go:build integration

package qqruntime_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"lunarvow/internal/app"
	"lunarvow/internal/config"
	"lunarvow/internal/diagnostics"
	"lunarvow/internal/model"
	"lunarvow/internal/napcat"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
	"lunarvow/internal/qqruntime"
	"lunarvow/internal/store"
	"lunarvow/internal/transport"
)

type request struct {
	Action string                     `json:"action"`
	Echo   string                     `json:"echo"`
	Params map[string]json.RawMessage `json:"params"`
}
type fakeOneBot struct {
	t        *testing.T
	server   *httptest.Server
	mu       sync.Mutex
	conn     *websocket.Conn
	requests []request
}

func newFake(t *testing.T) *fakeOneBot {
	return newFakeForAccount(t, 10001)
}

func newFakeForAccount(t *testing.T, account int64) *fakeOneBot {
	f := &fakeOneBot{t: t}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(401)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		f.serve(r.Context(), c, account)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeOneBot) serve(ctx context.Context, c *websocket.Conn, account int64) {
	defer c.CloseNow()
	f.mu.Lock()
	f.conn = c
	f.mu.Unlock()
	for {
		var req request
		if wsjson.Read(ctx, c, &req) != nil {
			return
		}
		switch req.Action {
		case "get_login_info":
			f.respond(c, req, map[string]any{"user_id": account})
		case "get_status":
			f.respond(c, req, map[string]any{"online": true})
		case "get_friend_list", "get_group_member_list":
			f.respond(c, req, []map[string]any{{"user_id": 20001}, {"user_id": 20002}})
		default:
			f.mu.Lock()
			f.requests = append(f.requests, req)
			index := len(f.requests)
			f.mu.Unlock()
			destination := string(req.Params["group_id"])
			switch destination {
			case "30003":
				continue // the platform accepts, but withholds the receipt
			case "30004":
				return // disconnect after the request reached the server
			case "30005":
				_ = wsjson.Write(ctx, c, map[string]any{"echo": req.Echo, "status": "failed", "retcode": 100})
				continue
			}
			f.respond(c, req, map[string]any{"message_id": 90000 + index})
		}
	}
}
func (f *fakeOneBot) respond(c *websocket.Conn, req request, data any) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = wsjson.Write(ctx, c, map[string]any{"status": "ok", "retcode": 0, "echo": req.Echo, "data": data})
}
func (f *fakeOneBot) push(raw any) {
	f.t.Helper()
	f.mu.Lock()
	c := f.conn
	f.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if c == nil {
		f.t.Fatal("no connection")
	}
	if err := wsjson.Write(ctx, c, raw); err != nil {
		f.t.Fatal("push", err)
	}
}
func (f *fakeOneBot) sent() []request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]request(nil), f.requests...)
}
func (f *fakeOneBot) destinationCount(group string) int {
	n := 0
	for _, r := range f.sent() {
		if string(r.Params["group_id"]) == group {
			n++
		}
	}
	return n
}
func event(id, group int64) map[string]any {
	return map[string]any{"post_type": "message", "self_id": 10001, "user_id": 20001, "group_id": group, "message_id": id, "time": time.Now().Unix(), "message_type": "group", "sub_type": "normal", "message": []qq.Segment{{Type: "at", Data: map[string]string{"qq": "10001"}}, {Type: "text", Data: map[string]string{"text": "hello"}}}}
}
func eventually(t *testing.T, description string, check func() bool) {
	t.Helper()
	eventuallyWithin(t, 8*time.Second, description, check)
}

func eventuallyWithin(t *testing.T, timeout time.Duration, description string, check func() bool) {
	t.Helper()
	end := time.Now().Add(timeout)
	for time.Now().Before(end) {
		if check() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out:", description)
}

func TestA2EndToEnd(t *testing.T) {
	port, err := strconv.Atoi(os.Getenv("LUNARVOW_TEST_DB_PORT"))
	if err != nil {
		t.Skip("run deployment/verify-a2.sh with its disposable database")
	}
	password := os.Getenv("LUNARVOW_TEST_DB_PASSWORD")
	if password == "" {
		t.Fatal("missing disposable database password")
	}
	db := config.Database{Host: "127.0.0.1", Port: port, Name: "lunarvow", User: "lunarvow", SSLMode: "disable", MaxConnections: 8}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err = store.Migrate(ctx, db, password, "up", log); err != nil {
		t.Fatal(err)
	}
	if err = store.Migrate(ctx, db, password, "up", log); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, db, password)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	defer func() {
		if !t.Failed() {
			return
		}
		rows, err := pool.Query(context.Background(), `SELECT 'events',count(*)::text FROM events UNION ALL SELECT 'outbox:'||status||':'||COALESCE(outcome_code,''),count(*)::text FROM outbox GROUP BY status,outcome_code UNION ALL SELECT 'filtered:'||reason,count::text FROM qq_filter_counts`)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var label, value string
				_ = rows.Scan(&label, &value)
				t.Log(label, value)
			}
		}
	}()
	scalar := func(sql string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	f := newFake(t)
	httpClient := diagnostics.NewClient()
	defer httpClient.CloseIdleConnections()
	policy := qq.NewPolicy("10001", []string{"39999"})
	var stop context.CancelFunc
	var done chan struct{}
	var client *napcat.Client
	start := func(p qq.Policy) {
		runCtx, runCancel := context.WithCancel(ctx)
		stop = runCancel
		done = make(chan struct{})
		client = napcat.New("ws"+strings.TrimPrefix(f.server.URL, "http"), "test-token", "10001", 150*time.Millisecond, httpClient)
		go func() {
			defer close(done)
			qqruntime.Runtime{Client: client, Pool: pool, Policy: p, Log: log}.Run(runCtx)
		}()
		eventually(t, "verified connection", client.Ready)
	}
	shutdown := func() {
		stop()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("runtime shutdown blocked")
		}
	}
	start(policy)
	defer func() { shutdown() }()
	confirmed := func(n int64) {
		eventually(t, "confirmed replies", func() bool { return scalar(`SELECT count(*) FROM outbox WHERE status='confirmed'`) == n })
	}
	f.push(event(1, 30001))
	f.push(event(1, 30001))
	f.push(event(1, 30001))
	confirmed(1)
	if scalar(`SELECT count(*) FROM events`) != 1 || scalar(`SELECT next_seq FROM threads WHERE logical_key='qq:10001:group:30001'`) != 2 {
		t.Fatal("duplicate changed event or sequence")
	}
	if len(f.sent()) != 1 {
		t.Fatal("replay sent more than once")
	}
	f.push(event(1, 30002))
	confirmed(2)
	if f.destinationCount("30001") != 1 || f.destinationCount("30002") != 1 {
		t.Fatal("destinations mixed")
	}
	t.Log("PASS: replay x3 => one send; same platform ID in two groups remains isolated")

	spoof := event(2, 30001)
	spoof["message"] = []qq.Segment{{Type: "text", Data: map[string]string{"text": "FILTERED_SECRET [CQ:at,qq=10001]"}}}
	f.push(spoof)
	disabled := event(2, 39999)
	disabled["message"] = []qq.Segment{{Type: "at", Data: map[string]string{"qq": "10001"}}, {Type: "text", Data: map[string]string{"text": "FILTERED_SECRET disabled"}}}
	f.push(disabled)
	replyOnly := event(3, 30001)
	replyOnly["message"] = []qq.Segment{{Type: "reply", Data: map[string]string{"id": "90001"}}}
	f.push(replyOnly)
	own := event(4, 30001)
	own["user_id"] = 10001
	f.push(own)
	eventually(t, "filter aggregates", func() bool { return scalar(`SELECT COALESCE(sum(count),0) FROM qq_filter_counts`) >= 4 })
	if scalar(`SELECT count(*) FROM events`) != 2 || scalar(`SELECT count(*) FROM qq_messages WHERE text_body LIKE '%FILTERED_SECRET%'`) != 0 {
		t.Fatal("filtered body persisted")
	}
	friend := event(5, 0)
	friend["message_type"] = "private"
	friend["sub_type"] = "friend"
	friend["message"] = []qq.Segment{{Type: "text", Data: map[string]string{"text": "friend"}}}
	f.push(friend)
	confirmed(3)
	temp := event(5, 30001)
	temp["message_type"] = "private"
	temp["sub_type"] = "group"
	f.push(temp)
	unknownTemp := event(5, 0)
	unknownTemp["message_type"] = "private"
	unknownTemp["sub_type"] = "other"
	f.push(unknownTemp)
	eventually(t, "isolated temporary events", func() bool { return scalar(`SELECT count(*) FROM events`) == 5 })
	if scalar(`SELECT count(*) FROM threads WHERE kind='temp'`) != 2 || len(f.sent()) != 3 {
		t.Fatal("temporary conversations merged or sent")
	}
	anonymous := event(6, 30001)
	anonymous["sub_type"] = "anonymous"
	anonymous["anonymous"] = map[string]any{"id": 88, "name": "ANON_SECRET"}
	f.push(anonymous)
	confirmed(4)
	if scalar(`SELECT count(*) FROM events WHERE actor_id='anonymous'`) != 1 {
		t.Fatal("anonymous mapped to user")
	}
	t.Log("PASS: real @ only, disabled groups and own echoes filtered; private/temp/anonymous boundaries")

	media := event(7, 0)
	media["message_type"] = "private"
	media["sub_type"] = "friend"
	media["message"] = []qq.Segment{{Type: "reply", Data: map[string]string{"id": "5"}}, {Type: "image", Data: map[string]string{"file": "sample.gif", "url": "https://example.invalid/signed?token=MEDIA_SECRET", "sub_type": "1"}}, {Type: "face", Data: map[string]string{"id": "14"}}, {Type: "mface", Data: map[string]string{"emoji_id": "sample", "key": "MEDIA_SECRET"}}}
	f.push(media)
	confirmed(5)
	summary, err := store.QQSummary(ctx, pool, "10001")
	if err != nil {
		t.Fatal(err)
	}
	report, _ := json.Marshal(summary)
	if strings.Contains(string(report), "MEDIA_SECRET") || len(summary.Media) != 3 {
		t.Fatal("observation report leaked values or lost types")
	}
	for _, m := range summary.Media {
		if m.SendVerified {
			t.Fatal("unverified capability marked verified")
		}
	}
	t.Log("PASS: media/reply metadata retained only on admitted events; report contains field names, no URLs/tokens")

	f.push(event(8, 30003))
	eventually(t, "timeout quarantined", func() bool { return scalar(`SELECT count(*) FROM outbox WHERE status='needs_attention'`) == 1 })
	shutdown()
	start(policy)
	// Replaying input after a process restart must not schedule the unknown send again.
	f.push(event(8, 30003))
	eventually(t, "replayed unknown deduplicated", func() bool { return scalar(`SELECT count(*) FROM events`) == 8 })
	if f.destinationCount("30003") != 1 {
		t.Fatal("uncertain send repeated")
	}
	var late request
	for _, r := range f.sent() {
		if string(r.Params["group_id"]) == "30003" {
			late = r
		}
	}
	f.push(map[string]any{"status": "ok", "retcode": 0, "echo": late.Echo, "data": map[string]any{"message_id": 99003}})
	confirmed(6)
	if scalar(`SELECT count(*) FROM message_anchors WHERE platform_message_id='99003'`) != 1 {
		t.Fatal("late receipt not anchored")
	}
	f.push(event(9, 30004))
	eventually(t, "disconnected send quarantined", func() bool { return scalar(`SELECT count(*) FROM outbox WHERE status='needs_attention'`) == 1 })
	eventually(t, "reconnect", client.Ready)
	if f.destinationCount("30004") != 1 || scalar(`SELECT count(*) FROM qq_connection_gaps WHERE history_state='not_backfilled'`) < 2 {
		t.Fatal("disconnect repeated send or omitted gap")
	}
	f.push(event(10, 30005))
	eventually(t, "explicit rejection", func() bool { return scalar(`SELECT count(*) FROM outbox WHERE status='not_sent'`) == 1 })
	t.Log("PASS: timeout/disconnect do not resend, restart keeps dedup, late receipt resolves and anchors, gaps are explicit")

	shutdown()
	ledger, err := store.OpenQQ(ctx, pool, "10001")
	if err != nil {
		t.Fatal(err)
	}
	accept := func(e map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(e)
		m, reason := policy.Normalize(raw)
		if reason != "" {
			t.Fatal(reason)
		}
		if _, err = ledger.Accept(ctx, m, policy); err != nil {
			t.Fatal(err)
		}
	}
	accept(event(11, 30006))
	crash, err := ledger.Claim(ctx, "crashed-worker", policy)
	if err != nil || crash == nil {
		t.Fatal("claim", err)
	}
	exec(`UPDATE outbox SET lease_until=now()-interval '1 second' WHERE action_id=$1`, crash.ActionID)
	accept(event(12, 30007))
	accept(event(13, 30008))
	exec(`UPDATE outbox SET expires_at=now()-interval '1 second' WHERE action_id IN(SELECT id FROM actions WHERE destination='qq:10001:group:30008')`)
	accept(event(14, 30009))
	exec(`UPDATE outbox SET payload='{"group_id":123,"message":[]}' WHERE action_id IN(SELECT id FROM actions WHERE destination='qq:10001:group:30009')`)
	// Verify a text+image array follows the same ledger/receipt path. This uses a
	// fake file identifier; it does not assert that a QQ account can send GIFs.
	accept(event(15, 30010))
	params := map[string]any{"group_id": json.Number("30010"), "message": []any{map[string]any{"type": "text", "data": map[string]any{"text": "image sample"}}, map[string]any{"type": "image", "data": map[string]any{"file": "fake-fixture.png"}}}}
	payload, _ := json.Marshal(params)
	hash := sha256.Sum256(payload)
	exec(`UPDATE actions SET payload_hash=$1 WHERE destination='qq:10001:group:30010'`, hex.EncodeToString(hash[:]))
	exec(`UPDATE outbox SET payload=$1 WHERE action_id IN(SELECT id FROM actions WHERE destination='qq:10001:group:30010')`, payload)
	changed := qq.NewPolicy("10001", []string{"39999", "30007"})
	start(changed)
	eventually(t, "stale lease quarantine", func() bool {
		return scalar(`SELECT count(*) FROM outbox WHERE action_id=$1 AND status='needs_attention'`, crash.ActionID) == 1
	})
	eventually(t, "pending policy, expiry and hash validation", func() bool { return scalar(`SELECT count(*) FROM outbox WHERE status='cancelled'`) == 3 })
	confirmed(7)
	if f.destinationCount("30006") != 0 || f.destinationCount("30007") != 0 || f.destinationCount("30008") != 0 || f.destinationCount("30009") != 0 {
		t.Fatal("unsafe pending action sent")
	}
	if f.destinationCount("30010") != 1 {
		t.Fatal("combined image did not use outbox")
	}
	if scalar(`SELECT count(*) FROM audit_log WHERE operation='delivery_unknown'`) < 3 {
		t.Fatal("uncertainty history lost")
	}
	summary, err = store.QQSummary(ctx, pool, "10001")
	if err != nil {
		t.Fatal(err)
	}
	if summary.States["confirmed"] != 7 || summary.States["needs_attention"] != 2 {
		t.Fatalf("ledger summary: %+v", summary.States)
	}
	t.Log("PASS: expired sending quarantined; pending policy/expiry/hash checks; combined text+image mock receipt; audit and summary")
	shutdown()
	raw, _ := json.Marshal(event(100, 31000))
	message, reason := policy.Normalize(raw)
	if reason != "" {
		t.Fatal(reason)
	}
	type acceptedResult struct {
		added bool
		err   error
	}
	results := make(chan acceptedResult, 3)
	for range 3 {
		go func() { added, err := ledger.Accept(ctx, message, policy); results <- acceptedResult{added, err} }()
	}
	added := 0
	for range 3 {
		result := <-results
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.added {
			added++
		}
	}
	if added != 1 || scalar(`SELECT next_seq FROM threads WHERE logical_key='qq:10001:group:31000'`) != 2 {
		t.Fatal("concurrent replay consumed multiple sequences")
	}
	type claimResult struct {
		delivery *store.QQDelivery
		err      error
	}
	claims := make(chan claimResult, 2)
	for _, worker := range []string{"worker-a", "worker-b"} {
		go func() { d, err := ledger.Claim(ctx, worker, policy); claims <- claimResult{d, err} }()
	}
	var only *store.QQDelivery
	for range 2 {
		result := <-claims
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.delivery != nil {
			if only != nil {
				t.Fatal("outbox claimed twice")
			}
			only = result.delivery
		}
	}
	if only == nil {
		t.Fatal("outbox not claimed")
	}
	if err = ledger.Finish(ctx, only.ActionID, only.Fence+1, "confirmed", "receipt", "99100"); err != nil {
		t.Fatal(err)
	}
	if scalar(`SELECT count(*) FROM outbox WHERE action_id=$1 AND status='sending'`, only.ActionID) != 1 {
		t.Fatal("wrong fence changed action")
	}
	if err = ledger.Finish(ctx, only.ActionID, only.Fence, "confirmed", "receipt", "99100"); err != nil {
		t.Fatal(err)
	}
	if err = ledger.Finish(ctx, only.ActionID, only.Fence, "unknown", "late_timeout", ""); err != nil {
		t.Fatal(err)
	}
	if scalar(`SELECT count(*) FROM outbox WHERE action_id=$1 AND status='confirmed'`, only.ActionID) != 1 {
		t.Fatal("timeout overwrote confirmation")
	}
	t.Log("PASS: concurrent ingestion/claim, fence enforcement and monotonic confirmation")
}

func TestA3ChatAndModelConfiguration(t *testing.T) {
	port, err := strconv.Atoi(os.Getenv("LUNARVOW_TEST_DB_PORT"))
	if err != nil {
		t.Skip("run deployment/verify-a2.sh with its disposable database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	db := config.Database{Host: "127.0.0.1", Port: port, Name: "lunarvow", User: "lunarvow", SSLMode: "disable", MaxConnections: 8}
	pass := os.Getenv("LUNARVOW_TEST_DB_PASSWORD")
	if err = store.Migrate(ctx, db, pass, "up", log); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, db, pass)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	started := make(chan struct{}, 1)
	var attempts atomic.Int32
	endpoint := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer provider-test-key" {
			t.Error("incorrect provider request")
			w.WriteHeader(400)
			return
		}
		var in struct {
			Model     string
			MaxTokens int `json:"max_tokens"`
			Messages  []struct{ Role, Content string }
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Messages) == 0 {
			t.Error("missing chat request")
			w.WriteHeader(400)
			return
		}
		current := in.Messages[len(in.Messages)-1].Content
		if strings.HasPrefix(current, "[") {
			if _, body, ok := strings.Cut(current, "]: "); ok {
				current = body
			}
		}
		if _, tail, ok := strings.Cut(current, "<current_user_message "); ok {
			if _, body, ok := strings.Cut(tail, ">"); ok {
				if text, _, ok := strings.Cut(body, "</current_user_message>"); ok {
					current = strings.NewReplacer("&lt;", "<", "&gt;", ">").Replace(text)
				}
			}
		}
		if strings.HasPrefix(current, "[") {
			if _, body, ok := strings.Cut(current, "]: "); ok {
				current = body
			}
		}
		switch current {
		case "hold":
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(10 * time.Second):
				t.Error("cancel did not stop model request")
				return
			}
		case "retry":
			if attempts.Add(1) == 1 {
				w.WriteHeader(503)
				io.WriteString(w, `{"error":{"message":"provider-secret-detail"}}`)
				return
			}
		}
		if current != "Reply with OK." && (in.Messages[0].Role != "system" || in.MaxTokens != 2048) {
			t.Error("chat budget or personality not applied")
		}
		for _, m := range in.Messages {
			if current == "other group" && m.Content == "first thread only" {
				t.Error("history leaked between groups")
			}
		}
		usage := any(nil)
		if in.Model == "model-a" {
			usage = map[string]int{"prompt_tokens": 10, "completion_tokens": 3, "total_tokens": 13}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"id": "test", "model": in.Model, "usage": usage, "choices": []any{map[string]any{"index": 0, "finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": "回复：" + in.Model}}}})
	}))
	defer endpoint.Close()
	catalog := store.Models{Pool: pool}
	gateway := model.New(catalog, model.TRPC{Client: endpoint.Client(), Providers: map[string]model.Provider{"local": {BaseURL: endpoint.URL + "/v1", Key: "provider-test-key"}}}, model.Uniform(model.Target{Provider: "mock", Model: "mock"}), map[string]bool{"mock": true, "local": true})
	settings := transport.NewHTTP(app.StatusService{}, "admin", "test-admin-password", log, transport.Options{Models: &transport.ModelAdmin{Store: catalog, Gateway: gateway, Providers: []string{"mock", "local"}}})
	requestAPI := func(method, path string, value any, token string, auth bool) *httptest.ResponseRecorder {
		var body io.Reader
		if value != nil {
			raw, _ := json.Marshal(value)
			body = strings.NewReader(string(raw))
		}
		req := httptest.NewRequest(method, path, body)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", token)
		if auth {
			req.SetBasicAuth("admin", "test-admin-password")
		}
		w := httptest.NewRecorder()
		settings.ServeHTTP(w, req)
		return w
	}
	if requestAPI("GET", "/api/admin/models", nil, "", false).Code != 401 {
		t.Fatal("model settings not protected")
	}
	if requestAPI("POST", "/api/admin/models", map[string]any{}, "", true).Code != 403 {
		t.Fatal("missing CSRF protection")
	}
	session := requestAPI("GET", "/api/auth/session", nil, "", true)
	var auth struct {
		Token string `json:"csrf_token"`
	}
	if err = json.Unmarshal(session.Body.Bytes(), &auth); err != nil || auth.Token == "" {
		t.Fatal("missing session token", err)
	}
	post := func(op string, id int64, name string, want int) {
		t.Helper()
		path := "/api/admin/models"
		in := map[string]any{}
		if op == "publish" {
			in["operation"] = "activate"
			in["revision"] = id
		} else {
			if op == "probe" {
				path += "/probe"
				rev, e := catalog.Revision(ctx, id)
				if e != nil {
					t.Fatal(e)
				}
				in["bindings"] = rev.Bindings
			} else {
				b := model.Bindings{}
				for _, role := range model.Roles {
					b[role] = model.Target{Provider: "local", Model: name}
				}
				in["bindings"] = b
			}
		}
		w := requestAPI("POST", path, in, auth.Token, true)
		if w.Code != want {
			t.Fatalf("%s: %d %s", op, w.Code, w.Body.String())
		}
	}
	draft := func(name string) int64 {
		t.Helper()
		post("save", 0, name, 200)
		r, e := catalog.Active(ctx)
		if e != nil {
			t.Fatal(e)
		}
		return r.ID
	}
	a := draft("model-a")
	post("publish", a, "", 200)
	post("probe", a, "", 200)

	f := newFake(t)
	wc := diagnostics.NewClient()
	defer wc.CloseIdleConnections()
	wire := napcat.New("ws"+strings.TrimPrefix(f.server.URL, "http"), "test-token", "10001", 200*time.Millisecond, wc)
	runtimeCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		qqruntime.Runtime{Client: wire, Pool: pool, Policy: qq.NewPolicy("10001", nil), AdminID: "20001", Log: log, Chat: gateway}.Run(runtimeCtx)
	}()
	defer func() { stop(); <-done }()
	eventually(t, "A3 OneBot ready", wire.Ready)
	push := func(id, group, actor int64, text string) {
		msg := event(id, group)
		msg["user_id"] = actor
		msg["message"] = []qq.Segment{{Type: "at", Data: map[string]string{"qq": "10001"}}, {Type: "text", Data: map[string]string{"text": text}}}
		f.push(msg)
	}
	replied := func(group, text string) {
		t.Helper()
		eventually(t, "reply to "+group+": "+text, func() bool {
			for _, r := range f.sent() {
				if string(r.Params["group_id"]) == group && strings.Contains(string(r.Params["message"]), text) {
					return true
				}
			}
			return false
		})
	}
	push(7101, 30701, 20001, "first thread only")
	replied("30701", "回复：model-a")
	push(7102, 30701, 20001, "hold")
	select {
	case <-started:
	case <-time.After(6 * time.Second):
		t.Fatal("model did not start")
	}
	push(7103, 30701, 20002, "停止回复")
	// Another member's request cannot cancel the first member's generation.
	f.push(map[string]any{"post_type": "message", "message_type": "private", "sub_type": "friend", "self_id": 10001, "user_id": 20001, "message_id": 7105, "time": time.Now().Unix(), "message": "/bot stop group 30701"})
	replied("30701", "回复：model-a")
	eventually(t, "own cancellation persisted", func() bool {
		var n int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM turns WHERE status='cancelled' AND input_actor='20001'`).Scan(&n)
		return n > 0
	})

	b := draft("model-b")
	post("probe", b, "", 200)
	post("publish", b, "", 200)
	push(7106, 30702, 20001, "other group")
	replied("30702", "回复：model-b")
	post("publish", a, "", 200)
	push(7107, 30703, 20001, "retry")
	replied("30703", "回复：model-a")
	if attempts.Load() != 2 {
		t.Fatal("expected one bounded retry")
	}
	push(7107, 30703, 20001, "retry")
	push(7108, 30704, 20001, "hold")
	select {
	case <-started:
	case <-time.After(6 * time.Second):
		t.Fatal("deadline test model did not start")
	}
	// Advance the persisted deadline instead of sleeping for the full group budget.
	tag, err := pool.Exec(ctx, `UPDATE turns SET deadline_at=clock_timestamp()-interval '1 second'
		WHERE status='running' AND thread_id=(SELECT id FROM threads WHERE logical_key='qq:10001:group:30704')
		AND deadline_at > created_at`)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatal("expected one active turn with an initial group deadline", err)
	}
	eventually(t, "group deadline expires the turn", func() bool {
		var n int
		err := pool.QueryRow(ctx, `SELECT count(*) FROM turns t JOIN threads h ON h.id=t.thread_id
			WHERE h.logical_key='qq:10001:group:30704' AND t.status='expired' AND t.outcome_code='deadline'
			AND NOT EXISTS(SELECT 1 FROM actions WHERE turn_id=t.id)`).Scan(&n)
		return err == nil && n == 1
	})
	if f.destinationCount("30704") != 0 || f.destinationCount("30703") != 1 {
		t.Fatal("late or duplicate reply was sent")
	}
	calls, err := catalog.Calls(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var known, unknown, cancelled, retried bool
	for _, c := range calls {
		if c.Purpose != "chat" {
			continue
		}
		if c.Personality != prompt.DefaultVersion {
			t.Fatal("personality version missing")
		}
		known = known || c.Revision == a && c.Usage != nil && c.Usage.Total == 13
		unknown = unknown || c.Revision == b && c.State == "ok" && c.Usage == nil
		cancelled = cancelled || c.Code == "cancelled"
		retried = retried || c.Code == "provider_unavailable"
	}
	if !known || !unknown || !cancelled || !retried {
		t.Fatalf("usage or outcome missing: %t %t %t %t", known, unknown, cancelled, retried)
	}
	eventually(t, "chat anchor", func() bool {
		var n int
		err := pool.QueryRow(ctx, `SELECT count(*) FROM message_anchors WHERE reply_kind='chat_turn' AND turn_id IS NOT NULL`).Scan(&n)
		return err == nil && n >= 3
	})
	if s := requestAPI("GET", "/api/admin/models", nil, "", true).Body.String(); strings.Contains(s, "provider-test-key") || strings.Contains(s, "provider-secret-detail") || !strings.Contains(s, "Usage") {
		t.Fatal("model page did not protect keys and error bodies or omitted unknown usage")
	}
	t.Log("PASS: tRPC-Agent-Go HTTPS generation, revisions and rollback, role settings/auth, known/unknown usage, bounded retry, cancellation, group deadlines, thread isolation and A2 anchors")
}
