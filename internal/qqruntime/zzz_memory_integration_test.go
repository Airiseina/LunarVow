//go:build integration

package qqruntime_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/config"
	"lunarvow/internal/memory"
	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

func TestA5MemoryScopesRevocationAndSummary(t *testing.T) {
	port, err := strconv.Atoi(os.Getenv("LUNARVOW_TEST_DB_PORT"))
	if err != nil {
		t.Skip("use disposable integration database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 42*time.Second)
	defer cancel()
	cfg := config.Database{Host: "127.0.0.1", Port: port, Name: "lunarvow", User: "lunarvow", SSLMode: "disable", MaxConnections: 8}
	pass := os.Getenv("LUNARVOW_TEST_DB_PASSWORD")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err = store.Migrate(ctx, cfg, pass, "up", log); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, cfg, pass)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ledger, err := store.OpenQQ(ctx, pool, "19201")
	if err != nil {
		t.Fatal(err)
	}
	p := qq.NewPolicy("19201", nil)
	seq := 0
	put := func(actor, group, text string) {
		t.Helper()
		seq++
		kind, thread := "dm", "qq:19201:dm:"+actor
		if group != "" {
			kind, thread = "group", "qq:19201:group:"+group
		}
		m := qq.Message{Kind: kind, ThreadKey: thread, Group: group, Actor: actor, MessageID: strconv.Itoa(seq), DedupKey: strconv.Itoa(seq), Text: text, OccurredAt: time.Now(), Segments: []qq.Segment{}}
		m.Mentioned = kind == "group"
		if ok, err := ledger.AcceptChat(ctx, m, p, store.ChatIngress{Roster: qq.GroupRoster{SenderIsFriend: true}}); !ok || err != nil {
			t.Fatalf("accept %q: %v", text, err)
		}
	}
	intQuery := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	turn := func() (*store.Turn, []model.Message) {
		t.Helper()
		x, err := ledger.ClaimTurn(ctx, "a5")
		if err != nil || x == nil {
			t.Fatal("missing turn", err)
		}
		m, err := ledger.PrepareContext(ctx, x)
		if err != nil {
			t.Fatal("prepare context", err)
		}
		return x, m
	}
	finish := func(x *store.Turn, text string) {
		t.Helper()
		if err := ledger.FinishTurn(ctx, x, text, "", p); err != nil {
			t.Fatal(err)
		}
	}
	drain := func() {
		t.Helper()
		var pending int
		for i := 0; i < 90; i++ {
			d, err := ledger.Claim(ctx, "test-sender", p)
			if err != nil {
				t.Fatal(err)
			}
			if d == nil {
				pending = intQuery(`SELECT count(*) FROM outbox o JOIN actions a ON a.id=o.action_id WHERE a.source_id=$1 AND o.status='pending'`, ledger.SourceID)
				if pending == 0 {
					return
				}
				continue
			}
			if err = ledger.Finish(ctx, d.ActionID, d.Fence, "confirmed", "", strconv.Itoa(70000+seq*100+i)); err != nil {
				t.Fatal(err)
			}
		}
		t.Fatal("pending outbox did not drain", pending)
	}
	contextCheck := func(m []model.Message, want, reject string) {
		t.Helper()
		var all string
		for _, x := range m {
			all += x.Text + "\n"
		}
		if want != "" && !strings.Contains(all, want) {
			t.Fatal("missing permitted context", want, all)
		}
		if reject != "" && strings.Contains(all, reject) {
			t.Fatal("out-of-scope context", reject)
		}
	}
	actor, other := "29401", "29402"
	scores := store.Relations{Pool: pool, Account: p.Account}
	for _, familiar := range []string{actor, other, "29409", "29407", "29404"} {
		if err := scores.SetScore(ctx, "friend", familiar, 60, "fixture"); err != nil {
			t.Fatal(err)
		}
	}
	put(actor, "", "记住：偏好=火锅旧事实")
	put(actor, "", "仅本地记住：LOCAL_ONLY_NAME")
	put(actor, "", "我喜欢什么？")
	x, msg := turn()
	contextCheck(msg, "火锅旧事实", "LOCAL_ONLY_NAME")
	finish(x, "PRIVATE_OLD_REPLY")
	drain()
	put(other, "", "有哪些偏好？")
	x, msg = turn()
	contextCheck(msg, "", "火锅旧事实")
	finish(x, "另一个私聊")
	drain()
	put(actor, "39401", "我喜欢什么？")
	x, msg = turn()
	contextCheck(msg, "", "火锅旧事实")
	finish(x, "未共享")
	drain()

	// The friend can make an ordinary personal fact shareable in their own DM.
	put(actor, "", "可以在群里提我的偏好")
	x, _ = turn()
	finish(x, "可以在聊到这件事时提起。")
	drain()
	put(actor, "39401", "我喜欢什么？")
	x, msg = turn()
	contextCheck(msg, "火锅旧事实", "LOCAL_ONLY_NAME")
	finish(x, "")
	put(actor, "", "别在群里提我的偏好")
	x, _ = turn()
	finish(x, "只在我们私聊提。")
	drain()
	put(actor, "39401", "查看记忆：偏好")
	if intQuery(`SELECT count(*) FROM outbox o JOIN actions a ON a.id=o.action_id JOIN threads t ON t.id=a.thread_id
	    WHERE a.source_id=$1 AND t.group_id='39401' AND o.payload::text LIKE '%火锅旧事实%'`, ledger.SourceID) != 0 {
		t.Fatal("direct memory read bypassed private_only in a group")
	}
	put(actor, "", "更正记忆：偏好=玩星露谷物语")
	put(actor, "", "可以在群里提我的偏好")
	x, _ = turn()
	finish(x, "这件事可以聊。")
	drain()
	put(actor, "39401", "我喜欢什么？")
	x, msg = turn()
	contextCheck(msg, "星露谷物语", "LOCAL_ONLY_NAME")
	// A different scope mutation must invalidate an already constructed prompt and result.
	put(actor, "", "别在群里提我的偏好")
	privateTurn, _ := turn()
	finish(privateTurn, "")
	finish(x, "WITHDRAWN_LATE")
	if intQuery(`SELECT count(*) FROM turns WHERE id=$1 AND outcome_code='memory_scope_changed'`, x.ID) != 1 {
		t.Fatal("in-flight generation was not invalidated")
	}
	put(actor, "39401", "我喜欢什么？")
	x, msg = turn()
	contextCheck(msg, "", "星露谷物语")
	finish(x, "撤回后群内")
	drain()
	put(actor, "", "我喜欢什么？")
	x, msg = turn()
	contextCheck(msg, "星露谷物语", "LOCAL_ONLY_NAME")
	finish(x, "待发的旧答案")
	put(actor, "", "忘记：偏好")
	drain()
	if intQuery(`SELECT count(*) FROM outbox o JOIN actions a ON a.id=o.action_id WHERE a.turn_id=$1 AND o.outcome_code='memory_scope_changed'`, x.ID) != 1 {
		t.Fatal("revoked outbox payload was sent")
	}
	put(actor, "", "记住：偏好=清淡新事实")
	put(actor, "", "我喜欢什么？")
	x, msg = turn()
	contextCheck(msg, "清淡新事实", "火锅旧事实")
	contextCheck(msg, "", "PRIVATE_OLD_REPLY")
	finish(x, "当前偏好")
	drain()

	put(actor, "", "临时资料：私有.md=LOCAL_ARTIFACT_BODY")
	var artifact int64
	if err = pool.QueryRow(ctx, `SELECT d.id FROM memory_artifacts d JOIN memory_collections c ON c.id=d.collection_id WHERE c.source_id=$1 AND d.name='私有.md'`, ledger.SourceID).Scan(&artifact); err != nil {
		t.Fatal(err)
	}
	put(other, "", "查看资料："+strconv.FormatInt(artifact, 10))
	if intQuery(`SELECT count(*) FROM outbox o JOIN actions a ON a.id=o.action_id JOIN events e ON e.id=a.event_id WHERE e.actor_id=$1 AND o.payload::text LIKE '%LOCAL_ARTIFACT_BODY%'`, other) != 0 {
		t.Fatal("file ID bypassed owner access")
	}
	put(actor, "", "查看资料："+strconv.FormatInt(artifact, 10))
	if intQuery(`SELECT count(*) FROM outbox o JOIN actions a ON a.id=o.action_id WHERE a.source_id=$1 AND o.payload::text LIKE '%LOCAL_ARTIFACT_BODY%'`, ledger.SourceID) != 1 {
		t.Fatal("owner could not read temporary artifact")
	}
	drain()

	library := store.Library{Pool: pool, Account: "19201"}
	if _, err = library.ImportTemporary(ctx, actor, "个人临时.md", "ATTACHMENT_ONLY"); err != nil {
		t.Fatal(err)
	}
	if _, err = library.Import(ctx, "公开展览.md", "公开展览：OUTSIDE_KNOWLEDGE", true); err != nil {
		t.Fatal(err)
	}
	put(other, "", "公开展览有哪些？")
	x, msg = turn()
	contextCheck(msg, "OUTSIDE_KNOWLEDGE", "LOCAL_ARTIFACT_BODY")
	finish(x, "公开资料回复")
	drain()
	if err = library.PublicFact(ctx, "活动地点", "BOT_PUBLIC_SITE", true); err != nil {
		t.Fatal(err)
	}
	put(other, "", "活动地点在哪？")
	x, msg = turn()
	contextCheck(msg, "BOT_PUBLIC_SITE", "ATTACHMENT_ONLY")
	finish(x, "公开地点")
	drain()

	extractor := "29409"
	put(extractor, "", "我喜欢芒果。")
	x, _ = turn()
	finish(x, "已了解")
	drain()
	if err = ledger.MaintainMemory(ctx); err != nil {
		t.Fatal(err)
	}
	if intQuery(`SELECT count(*) FROM memories WHERE source_id=$1 AND subject=$2 AND fact_key='偏好' AND body='芒果' AND active AND external_allowed`, ledger.SourceID, extractor) != 1 {
		t.Fatal("incremental extraction did not run")
	}
	put(extractor, "", "忘记：偏好")
	put(extractor, "", "我喜欢芒果。")
	x, _ = turn()
	finish(x, "知道了")
	drain()
	if err = ledger.MaintainMemory(ctx); err != nil {
		t.Fatal(err)
	}
	if intQuery(`SELECT count(*) FROM memories WHERE source_id=$1 AND subject=$2 AND fact_key='偏好' AND active`, ledger.SourceID, extractor) != 0 {
		t.Fatal("forgotten memory returned from maintenance")
	}
	ledger.Memory.ClassifyConversations = true
	put("29407", "", "我喜欢章鱼烧。")
	natural, _ := turn()
	finish(natural, "")
	drain()
	job, err := ledger.ClaimExtraction(ctx, "extractor")
	if err != nil || job == nil || job.Text != "我喜欢章鱼烧。" {
		t.Fatal("failed to claim a named proposal", err)
	}
	job.Note = memory.Describe("偏好", "章鱼烧", job.Event)
	put("29407", "", "忘记：偏好")
	if err = ledger.CompleteExtraction(ctx, job, true, nil); err != nil {
		t.Fatal(err)
	}
	if intQuery(`SELECT count(*) FROM memories WHERE source_id=$1 AND subject='29407' AND active`, ledger.SourceID) != 0 {
		t.Fatal("late extraction recreated a forgotten fact")
	}
	drain()

	for i := 0; i < 19; i++ {
		put("29404", "", fmt.Sprintf("长会话第 %d 条", i))
		x, msg = turn()
		finish(x, "简短回答")
		drain()
	}
	contextCheck(msg, "较早的同会话摘要", "LOCAL_ONLY_NAME")
	if intQuery(`SELECT count(*) FROM memory_summaries m JOIN threads t ON t.id=m.thread_id WHERE t.logical_key='qq:19201:dm:29404' AND covered_seq>0`) != 1 {
		t.Fatal("missing persisted summary")
	}
	if intQuery(`SELECT count(*) FROM events e JOIN threads t ON t.id=e.thread_id WHERE t.logical_key='qq:19201:dm:29404'`) != 19 {
		t.Fatal("compression removed original events")
	}
	t.Log("PASS: private and group scopes, explicit sharing, in-flight and outbox revocation, protected artifacts, public imports, extraction suppression and durable bounded summaries")
}
