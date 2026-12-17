//go:build integration

package qqruntime_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"lunarvow/internal/app"
	"lunarvow/internal/config"
	"lunarvow/internal/model"
	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
	"lunarvow/internal/qqruntime"
	"lunarvow/internal/store"
	"lunarvow/internal/transport"
)

const movieQuestion = "周末有什么电影推荐"
const movieReply = "喜欢动画的话，周末可以看千与千寻。"

type participationModel struct{ calls, judgments atomic.Int32 }

func (m *participationModel) Generate(_ context.Context, _ model.Target, messages []model.Message, _ int) (model.Result, error) {
	if strings.Contains(messages[0].Text, "target_msg_index") {
		m.judgments.Add(1)
		if !strings.Contains(messages[len(messages)-1].Text, movieQuestion) {
			return model.Result{}, model.Failure{Code: "missing_candidate"}
		}
		return model.Result{Text: `{"inner_thought":"有推荐","scene_type":"求推荐","willingness":92,"action":"chime_in_group","target_msg_index":1,"reply_angle":"动画电影","sticker_intent":"","next_watch_note":"等反馈"}`}, nil
	}
	m.calls.Add(1)
	last := messages[len(messages)-1]
	if last.Kind == "group_transcript" && strings.Contains(last.Text, movieQuestion) && !strings.Contains(last.Text, "哈哈") {
		return model.Result{Text: movieReply}, nil
	}
	return model.Result{Text: "保持沉默"}, nil
}

func TestA6ProactiveGroupReplyOverOneBot(t *testing.T) {
	port, err := strconv.Atoi(os.Getenv("LUNARVOW_TEST_DB_PORT"))
	if err != nil {
		t.Skip("use disposable integration database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	db := config.Database{Host: "127.0.0.1", Port: port, Name: "lunarvow", User: "lunarvow", SSLMode: "disable", MaxConnections: 8}
	password := os.Getenv("LUNARVOW_TEST_DB_PASSWORD")
	if err = store.Migrate(ctx, db, password, "up", log); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, db, password)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const account, group = "23601", "23602"
	ledger, err := store.OpenQQ(ctx, pool, account)
	if err != nil {
		t.Fatal(err)
	}
	relations := store.Relations{Pool: pool, Account: account}
	if err = relations.SetScore(ctx, "group", group, 85, "test"); err != nil {
		t.Fatal(err)
	}
	if err = relations.SetScore(ctx, "group", "23607", -1, "test"); err != nil {
		t.Fatal(err)
	}
	if err = relations.SetScore(ctx, "friend", "23608", -1, "test"); err != nil {
		t.Fatal(err)
	}
	catalog := store.Models{Pool: pool}
	if err = catalog.Activate(ctx, 0, "test"); err != nil {
		t.Fatal(err)
	}
	generator := new(participationModel)
	gateway := model.New(catalog, generator, model.Uniform(model.Target{Provider: "test", Model: "chat"}), map[string]bool{"test": true})
	policy := qq.NewPolicy(account, nil)
	// The default policy observes every eligible group.
	fake := &fakeOneBot{t: t}
	wire := napcat.NewReverse("test-token", account, 2*time.Second)
	server := httptest.NewServer(transport.NewHTTP(app.StatusService{}, "admin", "test-panel-password", log, transport.Options{OneBot: wire}))
	defer server.Close()
	run, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		qqruntime.Runtime{Client: wire, Pool: pool, Policy: policy, Log: log, Chat: gateway}.Run(run)
	}()
	defer func() { stop(); <-done }()
	peer, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/onebot/v11/ws", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer test-token"}, "X-Self-Id": {account}, "X-Client-Role": {"Universal"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	peerDone := make(chan struct{})
	go func() { defer close(peerDone); fake.serve(run, peer, 23601) }()
	defer func() { peer.CloseNow(); <-peerDone }()
	eventually(t, "verified OneBot connection", wire.Ready)

	push := func(id int, room, member, body string, mention bool) {
		parts := []qq.Segment{{Type: "text", Data: map[string]string{"text": body}}}
		if mention {
			parts = append(parts, qq.Segment{Type: "at", Data: map[string]string{"qq": account}})
		}
		fake.push(map[string]any{"post_type": "message", "message_type": "group", "sub_type": "normal",
			"self_id": account, "group_id": room, "user_id": member, "message_id": id, "time": time.Now().Unix(),
			"message": parts})
	}
	push(3, "23607", "23603", "负分群里的实时查询", true)
	push(4, group, "23608", "负分联系人在群里直接提问", true)
	push(5, "23609", "23603", "低分群普通消息", false)
	fake.push(map[string]any{"post_type": "message", "message_type": "private", "sub_type": "friend",
		"self_id": account, "user_id": "23608", "message_id": 6, "time": time.Now().Unix(), "message": "负分联系人私聊查询天气"})
	push(1, group, "23603", movieQuestion, false)
	push(2, group, "23604", "哈哈", false)
	eventually(t, "both ordinary messages persisted", func() bool {
		var count int
		return pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE source_id=$1 AND qq_observed`, ledger.SourceID).Scan(&count) == nil && count == 2
	})
	if _, err := pool.Exec(ctx, `UPDATE events SET received_at=now()-interval '10 seconds' WHERE source_id=$1 AND qq_observed`, ledger.SourceID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE qq_group_activity SET next_check_at=now() WHERE thread_id IN(SELECT id FROM threads WHERE group_id=$1)`, group); err != nil {
		t.Fatal(err)
	}
	eventuallyWithin(t, 16*time.Second, "confirmed proactive reply to the unmentioned question", func() bool {
		var confirmed bool
		return pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM actions a JOIN outbox o ON o.action_id=a.id
          JOIN qq_messages q ON q.event_id=a.event_id
          WHERE a.source_id=$1 AND a.qq_proactive='group' AND q.platform_message_id='1'
          AND o.status='confirmed' AND o.platform_message_id IS NOT NULL)`, ledger.SourceID).Scan(&confirmed) == nil && confirmed
	})
	sent := fake.sent()
	if generator.judgments.Load() != 1 {
		t.Fatalf("expected one director call, got %d", generator.judgments.Load())
	}
	if generator.calls.Load() != 1 {
		t.Fatalf("expected one group chat call, got %d after negative/low-score events", generator.calls.Load())
	}
	if len(sent) != 1 || sent[0].Action != "send_group_msg" || string(sent[0].Params["group_id"]) != group ||
		strings.Contains(string(sent[0].Params["message"]), `"reply"`) || !strings.Contains(string(sent[0].Params["message"]), strings.TrimSuffix(movieReply, "。")) {
		t.Fatalf("unexpected outbound actions: %#v", sent)
	}
}
