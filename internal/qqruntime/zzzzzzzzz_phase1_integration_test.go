//go:build integration

package qqruntime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"lunarvow/internal/config"
	"lunarvow/internal/qq"
	"lunarvow/internal/redline"
	"lunarvow/internal/store"
)

// Each scenario owns a separate QQ account on the disposable database.
type phaseOne struct {
	t       *testing.T
	ctx     context.Context
	pool    *pgxpool.Pool
	s       *store.QQStore
	p       qq.Policy
	admin   string
	receipt int
	lookup  bool
}

func phaseOneDB(t *testing.T, account string) *phaseOne {
	t.Helper()
	port, err := strconv.Atoi(os.Getenv("LUNARVOW_TEST_DB_PORT"))
	if err != nil {
		t.Skip("requires a disposable integration database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	t.Cleanup(cancel)
	cfg := config.Database{Host: "127.0.0.1", Port: port, Name: "lunarvow", User: "lunarvow", SSLMode: "disable", MaxConnections: 8}
	pass := os.Getenv("LUNARVOW_TEST_DB_PASSWORD")
	if err := store.Migrate(ctx, cfg, pass, "up", slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, cfg, pass)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s, err := store.OpenQQ(ctx, pool, account)
	if err != nil {
		t.Fatal(err)
	}
	p := qq.NewPolicy(account, nil)
	p.AdminID = "24502"
	p.Redline = redline.Terms{Mild: []string{"轻度测试词"}, Severe: []string{"重度测试词"}}
	s.AdminID = p.AdminID
	return &phaseOne{t: t, ctx: ctx, pool: pool, s: s, p: p, admin: p.AdminID}
}

func (f *phaseOne) sql(query string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, query, args...); err != nil {
		f.t.Fatal(err)
	}
}
func (f *phaseOne) n(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}
func (f *phaseOne) set(kind, id string, score int) {
	f.t.Helper()
	r := store.Relations{Pool: f.pool, Account: f.p.Account, QQAdminID: f.admin}
	if err := r.SetScore(f.ctx, kind, id, score, "test"); err != nil {
		f.t.Fatal(err)
	}
}
func (f *phaseOne) receive(id int, actor, group, body string, mention bool, roster qq.GroupRoster, want bool, reply ...string) {
	f.t.Helper()
	parts := []qq.Segment{{Type: "text", Data: map[string]string{"text": body}}}
	if len(reply) > 0 {
		parts = append(parts, qq.Segment{Type: "reply", Data: map[string]string{"id": reply[0]}})
	}
	if mention {
		parts = append(parts, qq.Segment{Type: "at", Data: map[string]string{"qq": f.p.Account}})
	}
	msg := map[string]any{"post_type": "message", "self_id": f.p.Account, "user_id": actor, "message_id": id, "message": parts, "time": time.Now().Unix()}
	if group == "" {
		msg["message_type"], msg["sub_type"] = "private", "friend"
	} else {
		msg["message_type"], msg["sub_type"], msg["group_id"] = "group", "normal", group
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		f.t.Fatal(err)
	}
	m, reason := f.p.Normalize(raw)
	if reason != "" {
		f.t.Fatalf("normalizer rejected fixture %d: %s", id, reason)
	}
	ok, err := f.s.AcceptChat(f.ctx, m, f.p, store.ChatIngress{AdminID: f.admin, Roster: roster, LookupEnabled: f.lookup})
	if err != nil || ok != want {
		f.t.Fatalf("admission of %d from %s in %s: %v, %v", id, actor, group, ok, err)
	}
}
func (f *phaseOne) turn(background, want bool) *store.Turn {
	f.t.Helper()
	x, err := f.s.ClaimTurn(f.ctx, "phase1", background)
	if err != nil || (x != nil) != want {
		f.t.Fatalf("turn background=%v: %+v, %v", background, x, err)
	}
	return x
}
func (f *phaseOne) finish(x *store.Turn, text string) {
	f.t.Helper()
	if err := f.s.FinishTurn(f.ctx, x, text, "", f.p); err != nil {
		f.t.Fatal(err)
	}
}
func (f *phaseOne) confirm() {
	f.t.Helper()
	d, err := f.s.Claim(f.ctx, "phase1", f.p)
	if err != nil || d == nil {
		f.t.Fatal("no delivery", err)
	}
	f.receipt++
	for range 2 {
		if err := f.s.Finish(f.ctx, d.ActionID, d.Fence, "confirmed", "receipt", strconv.Itoa(700000+f.receipt)); err != nil {
			f.t.Fatal(err)
		}
	}
}

func TestPhaseOneQueueAndAffinity(t *testing.T) {
	f := phaseOneDB(t, "24501")
	const friend, outsider, group = "24504", "24505", "24503"
	key := "qq:" + f.p.Account + ":group:" + group
	verified := qq.GroupRoster{SenderIsFriend: true, MemberCount: 2, FriendMembers: []string{friend}}
	groupScore := func() int {
		return f.n(`SELECT g.score FROM qq_group_activity g JOIN threads t ON t.id=g.thread_id WHERE t.logical_key=$1`, key)
	}
	personScore := func() int {
		return f.n(`SELECT score FROM qq_relations WHERE source_id=$1 AND actor_id=$2`, f.s.SourceID, friend)
	}
	f.set("friend", friend, 80)
	f.receive(1, friend, group, "新群安静", false, verified, false)
	if groupScore() != 32 {
		t.Fatal("cold start should be 5 + floor(55 * 1/2)")
	}
	f.set("group", group, 85)
	for i := 0; i < 52; i++ {
		f.receive(i+2, outsider, group, fmt.Sprintf("路过签到 %d", i), false, qq.GroupRoster{}, true)
	}
	f.receive(54, friend, group, "新预告出了", false, verified, true)
	f.receive(55, outsider, group, "今晚的比赛几点？", false, qq.GroupRoster{}, true)
	queueCount := func() int {
		return f.n(`SELECT count(*) FROM qq_group_queue q JOIN threads t ON t.id=q.thread_id WHERE t.logical_key=$1`, key)
	}
	if queueCount() != 50 || f.n(`SELECT count(*) FROM qq_group_queue queue JOIN qq_messages q ON q.event_id=queue.event_id
	    JOIN threads t ON t.id=queue.thread_id WHERE t.logical_key=$1 AND q.platform_message_id IN ('2','3','4','5')`, key) != 0 {
		t.Fatal("FIFO did not discard its oldest entries")
	}
	if f.n(`SELECT count(*) FROM qq_messages q JOIN events e ON e.id=q.event_id WHERE e.source_id=$1
	    AND q.platform_message_id IN ('2','3','4','5') AND q.text_body=''`, f.s.SourceID) != 4 {
		t.Fatal("evicted ordinary messages retained their body")
	}
	f.turn(false, false)
	f.turn(true, false)
	f.sql(`UPDATE events SET received_at=now()-interval '6 minutes' WHERE source_id=$1`, f.s.SourceID)
	schedule := func() {
		t.Helper()
		f.sql(`UPDATE qq_group_activity SET next_check_at=now() WHERE thread_id=(SELECT id FROM threads WHERE logical_key=$1)`, key)
		if err := f.s.ScheduleParticipation(f.ctx, f.p); err != nil {
			t.Fatal(err)
		}
	}
	schedule()
	x := f.turn(true, true)
	history, err := f.s.PrepareContext(f.ctx, x)
	if err != nil || !x.Proactive || x.Message.Actor != friend || len(history) < 2 ||
		history[0].Context == nil || !history[0].Context.ActorFriend || !strings.Contains(contextText(history), "新预告出了") || x.Deadline == nil || !x.Deadline.After(time.Now()) {
		t.Fatalf("wrong candidate, context or processing deadline: %+v %v", x, err)
	}
	f.finish(x, "刚看到，画风挺有意思。")
	f.confirm()
	schedule()
	f.turn(true, false)
	if queueCount() != 0 || personScore() != 81 || groupScore() != 86 {
		t.Fatal("cursor or confirmed interaction was not applied exactly once")
	}
	f.receive(54, friend, group, "新预告出了", false, verified, false)
	f.receive(56, outsider, group, "讨论一下角色设计", true, qq.GroupRoster{}, true)
	f.finish(f.turn(false, true), "我也喜欢这个角色。")
	f.confirm()
	schedule()
	f.turn(true, false)
	if queueCount() != 0 || f.n(`SELECT count(*) FROM qq_relations WHERE source_id=$1 AND actor_id=$2`, f.s.SourceID, outsider) != 0 {
		t.Fatal("direct mention was queued or outsider received personal affinity")
	}
	// Same platform ID in a DM is independent; its cooldown shares the friend's pool.
	f.receive(54, friend, "", "聊聊预告", false, qq.GroupRoster{}, true)
	f.finish(f.turn(false, true), "当然。")
	f.confirm()
	f.receive(57, friend, group, "我也想接着聊", true, verified, true)
	f.finish(f.turn(false, true), "说吧。")
	f.confirm()
	if personScore() != 82 {
		t.Fatal("DM and group cooldown were independent")
	}
	// Drive admission timestamps on a fixed local day without a wall-clock sleep.
	admitAt := func(id int, offsetSeconds int) {
		f.sql(`UPDATE events e SET received_at=date_trunc('day',now(),'Asia/Shanghai')+$3::int*interval '1 second'
		    FROM qq_messages q WHERE q.event_id=e.id AND e.source_id=$1 AND q.platform_message_id=$2`, f.s.SourceID, strconv.Itoa(id), offsetSeconds)
	}
	for i := 0; i < 6; i++ {
		room := ""
		if i%2 == 0 {
			room = group
		}
		f.receive(70+i, friend, room, "继续聊天", room != "", verified, true)
		admitAt(70+i, 36*3600+i*31)
		f.finish(f.turn(false, true), "可以。")
		f.confirm()
	}
	if personScore() != 87 {
		t.Fatalf("shared daily limit yielded score %d", personScore())
	}
	// Two late receipts, delivered newest first, fall within the same 30 seconds
	// across midnight. Only the interaction confirmed first can earn a point.
	for i, offset := range []int{-86400 + 5, -86400 - 5} {
		f.receive(80+i, friend, "", "延迟回执", false, qq.GroupRoster{}, true)
		admitAt(80+i, offset)
		f.finish(f.turn(false, true), "收到了。")
		f.confirm()
	}
	if personScore() != 88 {
		t.Fatalf("out-of-order midnight receipts yielded score %d", personScore())
	}
}

func TestPhaseOneRedlineAndMemoryGate(t *testing.T) {
	f := phaseOneDB(t, "24601")
	const stranger, group = "24604", "24603"
	for range 3 {
		f.receive(1, stranger, "", "重度测试词", false, qq.GroupRoster{}, false)
	}
	if f.n(`SELECT score FROM qq_relations WHERE source_id=$1 AND actor_id=$2`, f.s.SourceID, stranger) != -5 ||
		f.n(`SELECT count(*) FROM affinity_ledger WHERE source_id=$1 AND change_reason='severe'`, f.s.SourceID) != 1 {
		t.Fatal("three replays applied the severe penalty more than once")
	}
	f.receive(2, stranger, group, "今天的天气", true, qq.GroupRoster{SenderIsFriend: true}, false)
	f.receive(3, stranger, "", "你好", false, qq.GroupRoster{}, false)
	f.turn(true, false)
	if f.n(`SELECT count(*) FROM events WHERE source_id=$1`, f.s.SourceID) != 0 {
		t.Fatal("blocked content entered the conversation")
	}
	f.receive(4, f.admin, "", "/bot relation "+stranger+" 恢复", false, qq.GroupRoster{}, true)
	f.confirm()
	f.receive(1, stranger, "", "重度测试词", false, qq.GroupRoster{}, false)
	f.set("group", group, 0)
	for range 3 {
		f.receive(5, "24605", group, "轻度测试词", true, qq.GroupRoster{}, false)
	}
	f.receive(6, "24606", group, "未触发词也应静默", true, qq.GroupRoster{}, false)
	f.receive(7, f.admin, "", "/bot group "+group+" 恢复", false, qq.GroupRoster{}, true)
	f.confirm()
	f.receive(8, "24606", group, "可以继续了", true, qq.GroupRoster{}, true)
	f.finish(f.turn(false, true), "重度测试词")
	if d, err := f.s.Claim(f.ctx, "phase1", f.p); d != nil || err != nil {
		t.Fatal("outgoing redline leaked", err)
	}
	f.set("friend", stranger, 58)
	f.receive(9, stranger, "", "记住：爱好=旧偏好", false, qq.GroupRoster{}, true)
	f.replyNaturally()
	f.confirm()
	f.receive(10, stranger, "", "我喜欢芒果。", false, qq.GroupRoster{}, true)
	f.finish(f.turn(false, true), "")
	f.set("friend", stranger, 60)
	if err := f.s.MaintainMemory(f.ctx); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM memories WHERE source_id=$1`, f.s.SourceID) != 0 {
		t.Fatal("low-score events were promoted after reaching 60")
	}
	f.receive(11, stranger, "", "记住：爱好=新偏好", false, qq.GroupRoster{}, true)
	f.replyNaturally()
	f.confirm()
	f.receive(12, stranger, "", "我喜欢什么？", false, qq.GroupRoster{}, true)
	x := f.turn(false, true)
	history, err := f.s.PrepareContext(f.ctx, x)
	if err != nil || len(history) < 2 || !strings.Contains(contextText(history), "新偏好") {
		t.Fatal("eligible memory missing", err)
	}
	f.set("friend", stranger, 59)
	if f.s.MemoryCurrent(f.ctx, x.Thread, x.Message.Actor, x.MemoryEpoch) {
		t.Fatal("score drop did not revoke the prepared prompt")
	}
	f.finish(x, "新偏好")
	if d, err := f.s.Claim(f.ctx, "phase1", f.p); d != nil || err != nil {
		t.Fatal("answer prepared above threshold escaped after downgrade", err)
	}
}

func TestPhaseOnePrivateTopicReferences(t *testing.T) {
	f := phaseOneDB(t, "24701")
	const friend = "24704"
	f.set("friend", friend, 60)
	f.receive(1, friend, "", "星露谷联机计划", false, qq.GroupRoster{}, true)
	f.receive(2, friend, "", "音乐节车票预订", false, qq.GroupRoster{}, true)
	x := f.turn(false, true)
	prompt := func(turn *store.Turn) string {
		t.Helper()
		messages, err := f.s.PrepareContext(f.ctx, turn)
		if err != nil {
			t.Fatal(err)
		}
		var body strings.Builder
		for _, line := range messages {
			body.WriteString(line.Text + "\n")
		}
		return body.String()
	}
	if body := prompt(x); !strings.Contains(body, "星露谷") || strings.Contains(body, "音乐节") {
		t.Fatalf("mixed pending private topics: %s", body)
	}
	f.finish(x, "周四再联机")
	f.confirm()
	x = f.turn(false, true)
	if body := prompt(x); !strings.Contains(body, "音乐节") || strings.Contains(body, "星露谷") {
		t.Fatalf("wrong private topic: %s", body)
	}
	f.finish(x, "")
	f.sql(`UPDATE events SET received_at=now()-interval '1 hour' WHERE source_id=$1`, f.s.SourceID)
	f.receive(3, friend, "", "上次说的哪天？", false, qq.GroupRoster{}, true, "1")
	x = f.turn(false, true)
	if body := prompt(x); !strings.Contains(body, "星露谷") || strings.Contains(body, "音乐节") {
		t.Fatalf("cold quote did not recover its own topic: %s", body)
	}
	f.finish(x, "")
}
