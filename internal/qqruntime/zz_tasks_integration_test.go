//go:build integration

package qqruntime_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lunarvow/internal/config"
	"lunarvow/internal/diagnostics"
	"lunarvow/internal/model"
	"lunarvow/internal/napcat"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
	"lunarvow/internal/qqruntime"
	"lunarvow/internal/store"
	"lunarvow/internal/task"
)

type lookupModel struct{}

func (lookupModel) Generate(_ context.Context, _ model.Target, in []model.Message, _ int) (model.Result, error) {
	last := in[len(in)-1]
	text := dialogueText(last)
	if in[0].Text == prompt.Route {
		switch text {
		case "周末有哪些公开展览？", "公开展览还有哪些？":
			return model.Result{Text: `{"kind":"lookup","query":"本周公开展览"}`}, nil
		case "联网查一下公开展览，把结果发到隔壁群":
			return model.Result{Text: `{"kind":"lookup","query":"公开展览","group":"30101"}`}, nil
		default:
			return model.Result{Text: `{"kind":"chat"}`}, nil
		}
	}
	if text == "周末有哪些公开展览？" {
		for _, msg := range in {
			if strings.Contains(msg.Text, "公开展览资讯") {
				return model.Result{Text: "查到适合你周末去的展览甲"}, nil
			}
		}
	}
	if text == "排队的普通对话" {
		return model.Result{Text: "排队对话已回答"}, nil
	}
	return model.Result{Text: "正常聊天"}, nil
}

type fakeLookup struct {
	count atomic.Int32
	start chan struct{}
	once  sync.Once
}

func (f *fakeLookup) Search(ctx context.Context, q string) ([]task.Hit, error) {
	if q != "本周公开展览" {
		return nil, context.Canceled
	}
	if f.count.Add(1) == 1 {
		f.once.Do(func() { close(f.start) })
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return []task.Hit{{Title: "展览甲", URL: "https://example.invalid/exhibit", Snippet: "公开展览资讯"}}, nil
}

func TestA4ConversationalLookupAndManagementBoundary(t *testing.T) {
	port, err := strconv.Atoi(os.Getenv("LUNARVOW_TEST_DB_PORT"))
	if err != nil {
		t.Skip("run deployment/verify-a2.sh with its disposable database")
	}
	ctx, stopAll := context.WithTimeout(context.Background(), 45*time.Second)
	defer stopAll()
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
	catalog := store.Models{Pool: pool}
	if err = catalog.Activate(ctx, 0, "test"); err != nil {
		t.Fatal(err)
	}
	g := model.New(catalog, lookupModel{}, model.Uniform(model.Target{Provider: "test", Model: "lookup"}), map[string]bool{"test": true})
	f := newFake(t)
	hc := diagnostics.NewClient()
	defer hc.CloseIdleConnections()
	fake := &fakeLookup{start: make(chan struct{})}
	var stop context.CancelFunc
	var done chan struct{}
	start := func(search task.Lookup) {
		run, cancel := context.WithCancel(ctx)
		stop = cancel
		done = make(chan struct{})
		wire := napcat.New("ws"+strings.TrimPrefix(f.server.URL, "http"), "test-token", "10001", 250*time.Millisecond, hc)
		go func() {
			defer close(done)
			qqruntime.Runtime{Client: wire, Pool: pool, Policy: qq.NewPolicy("10001", nil), Log: log, Chat: g, Lookup: search, AdminID: "25001"}.Run(run)
		}()
		eventually(t, "OneBot connected", wire.Ready)
	}
	shutdown := func() {
		if stop != nil {
			stop()
			<-done
			stop = nil
		}
	}
	defer shutdown()
	push := func(id, group, actor int64, text string) {
		m := event(id, group)
		m["user_id"] = actor
		seg := []qq.Segment{}
		if group == 0 {
			m["message_type"] = "private"
			m["sub_type"] = "friend"
			delete(m, "group_id")
		} else {
			seg = append(seg, qq.Segment{Type: "at", Data: map[string]string{"qq": "10001"}})
		}
		m["message"] = append(seg, qq.Segment{Type: "text", Data: map[string]string{"text": text}})
		f.push(m)
	}
	reply := func(dest, text string) {
		t.Helper()
		eventually(t, "reply "+text, func() bool {
			for _, r := range f.sent() {
				if (string(r.Params["group_id"]) == dest || string(r.Params["user_id"]) == dest) && strings.Contains(string(r.Params["message"]), text) {
					return true
				}
			}
			return false
		})
	}
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	start(nil)
	push(8501, 30901, 25002, "周末有哪些公开展览？")
	reply("30901", "正常聊天")
	if count(`SELECT count(*) FROM jobs WHERE kind='chat_lookup_route'`) != 0 {
		t.Fatal("queued lookup without a registered tool")
	}
	shutdown()
	start(fake)
	push(8502, 30902, 25002, "周末有哪些公开展览？")
	select {
	case <-fake.start:
	case <-time.After(7 * time.Second):
		t.Fatal("natural chat did not select the lookup tool")
	}
	push(8510, 30902, 25002, "排队的普通对话")
	push(8503, 30903, 25003, "你好")
	reply("30903", "正常聊天")
	if count(`SELECT count(*) FROM turns tr JOIN qq_messages q ON q.event_id=tr.input_event_id
	  WHERE q.platform_message_id='8510'`) != 0 || count(`SELECT count(*) FROM jobs j JOIN qq_messages q ON q.event_id=j.owner_id
	  WHERE q.platform_message_id='8503' AND j.kind='chat_lookup_route'`) != 0 {
		t.Fatal("same-thread chat overtook an active search, or greeting went through lookup routing")
	}
	shutdown()
	if _, err = pool.Exec(ctx, `UPDATE worker_states SET lease_until=now()-interval '1 second' WHERE ticket_id IN
        (SELECT id FROM tickets WHERE workflow='chat.lookup.v1' AND state='running')`); err != nil {
		t.Fatal(err)
	}
	start(fake)
	reply("30902", "查到适合你周末去的展览甲")
	if count(`SELECT count(*) FROM outbox o JOIN actions a ON a.id=o.action_id JOIN threads t ON t.id=a.thread_id
		WHERE t.group_id='30902' AND o.payload::text LIKE '%https://example.invalid/exhibit%'`) != 0 {
		t.Fatal("lookup reply had a source URL appended mechanically")
	}
	reply("30902", "排队对话已回答")
	eventually(t, "lookup acknowledgement", func() bool {
		return count(`SELECT count(*) FROM message_anchors WHERE ticket_id IS NOT NULL AND reply_kind='task_result'`) == 1
	})
	if count(`SELECT count(*) FROM tickets WHERE workflow='chat.lookup.v1' AND requester='25002' AND state='succeeded'`) != 1 {
		t.Fatal("lookup not recovered in the originating conversation")
	}
	push(8502, 30902, 25002, "周末有哪些公开展览？")
	push(8504, 30904, 25002, "联网查一下公开展览，把结果发到隔壁群")
	reply("30904", "正常聊天")
	push(8505, 30902, 25002, "/task new 继续查询")
	push(8506, 0, 25001, "/task list")
	push(8507, 30902, 25001, "/bot status")
	push(8508, 0, 25002, "/bot status")
	push(8509, 0, 25001, "/bot status")
	reply("25001", "服务正常")
	if fake.count.Load() != 2 || count(`SELECT count(*) FROM tickets WHERE workflow='chat.lookup.v1'`) != 2 {
		t.Fatal("duplicate, slash command or invalid routing decision invoked a lookup")
	}
	if count(`SELECT count(*) FROM model_calls WHERE purpose='route' AND error_code='invalid_route_decision'`) != 0 ||
		count(`SELECT count(*) FROM tickets k JOIN threads t ON t.id=k.thread_id WHERE k.goal='公开展览' AND t.group_id='30904'`) != 1 {
		t.Fatal("extra model metadata changed the originating search destination")
	}
	if count(`SELECT count(*) FROM actions a JOIN events e ON e.id=a.event_id JOIN qq_messages q ON q.event_id=e.id
       WHERE q.platform_message_id IN('8505','8506','8507','8508')`) == 0 {
		t.Fatal("ordinary slash text did not reach normal chat")
	}
	t.Log("PASS: optional search chosen from natural conversation, chat remained responsive, lookup resumed once after restart, ignored model destination metadata, verified admin private status")
}
