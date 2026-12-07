//go:build integration

package qqruntime_test

import (
	"encoding/json"
	"lunarvow/internal/memory"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"strings"
	"sync"
	"testing"
	"time"
)

func scheduleFixture(f *phaseOne, kind, targetKind, target, creator string) int64 {
	f.t.Helper()
	id, err := f.s.AddSchedule(f.ctx, store.BotSchedule{Kind: kind, TargetKind: targetKind, TargetID: target, Creator: creator, FireAt: time.Now().Add(2 * time.Minute), Summary: "明早七点起床"})
	if err != nil {
		f.t.Fatal(err)
	}
	f.sql(`UPDATE bot_schedules SET fire_at=now()-interval '1 second' WHERE id=$1`, id)
	return id
}
func TestScheduledDMRemindersBypassFatigueAndStayIdempotent(t *testing.T) {
	f := phaseOneDB(t, "93701")
	const actor = "93702"
	f.set("friend", actor, 85)
	f.p.ProactiveDM = true
	if err := f.s.ConfigurePrivateChat(f.ctx, f.p); err != nil {
		t.Fatal(err)
	}
	f.sql(`UPDATE proactive_dm_config SET enabled=true`)
	for i := 0; i < 2; i++ {
		id, reason, err := f.s.SchedulePrivateChat(f.ctx, f.p, []string{actor}, time.Now(), true)
		if err != nil || id != actor {
			t.Fatal(id, reason, err)
		}
		turn := f.turn(true, true)
		if turn.EventKind != "qq_dm_open" {
			t.Fatal(turn)
		}
		f.finish(turn, "在干嘛呀")
		f.confirm()
		f.sql(`UPDATE events SET received_at=now()-interval '3 minutes' WHERE source_id=$1 AND kind='qq_dm_open'`, f.s.SourceID)
	}
	if f.n(`SELECT unanswered_proactive_count FROM qq_relations WHERE source_id=$1 AND actor_id=$2`, f.s.SourceID, actor) != 2 {
		t.Fatal("DM fatigue changed")
	}
	if id, _, err := f.s.SchedulePrivateChat(f.ctx, f.p, []string{actor}, time.Now(), true); err != nil || id != "" {
		t.Fatal("suspended friend reopened", id, err)
	}
	id := scheduleFixture(f, "reminder", "dm", actor, actor)
	f.set("friend", actor, 5)
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for range 3 {
		wg.Go(func() { _, e := f.s.FireDueSchedule(f.ctx, f.p, []string{actor}, time.Now()); errs <- e })
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	f.turn(false, false)
	turn := f.turn(true, true)
	if turn.ScheduleKind != "reminder" {
		t.Fatal(turn)
	}
	input, err := f.s.PrepareContext(f.ctx, turn)
	if err != nil || len(input) == 0 {
		t.Fatal(input, err)
	}
	f.finish(turn, "该起床啦")
	f.confirm()
	if f.n(`SELECT count(*) FROM bot_schedules WHERE id=$1 AND state='fired'`, id) != 1 || f.n(`SELECT count(*) FROM events WHERE schedule_id=$1`, id) != 1 {
		t.Fatal("schedule duplicated or not confirmed")
	}
	if f.n(`SELECT unanswered_proactive_count FROM qq_relations WHERE source_id=$1 AND actor_id=$2`, f.s.SourceID, actor) != 2 {
		t.Fatal("reminder added fatigue")
	}
}
func TestGroupReminderMentionAndOpenDoNotChangePatrolWatermark(t *testing.T) {
	f := phaseOneDB(t, "93711")
	const actor, group = "93712", "93713"
	f.set("friend", actor, 85)
	f.set("group", group, 85)
	f.receive(1, actor, group, "明早七点叫我", true, qq.GroupRoster{SenderIsFriend: true}, true)
	original := f.turn(false, true)
	f.finish(original, "好，记下啦")
	f.confirm()
	id := scheduleFixture(f, "reminder", "group", group, actor)
	f.sql(`UPDATE qq_relations SET proactive_suspended=true WHERE source_id=$1 AND actor_id=$2`, f.s.SourceID, actor)
	if _, err := f.s.FireDueSchedule(f.ctx, f.p, []string{actor}, time.Now()); err != nil {
		t.Fatal(err)
	}
	turn := f.turn(true, true)
	f.finish(turn, "七点啦，起来吧")
	d, err := f.s.Claim(f.ctx, "schedule", f.p)
	if err != nil || d == nil {
		t.Fatal(d, err)
	}
	var payload struct{ Message []qq.Segment }
	if err = json.Unmarshal(d.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Message) < 2 || payload.Message[0].Type != "at" || payload.Message[0].Data["qq"] != actor {
		t.Fatal(string(d.Payload))
	}
	if err = f.s.Finish(f.ctx, d.ActionID, d.Fence, "confirmed", "", "937991"); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM bot_schedules WHERE id=$1 AND state='fired'`, id) != 1 {
		t.Fatal("not fired")
	}
	var watermark int64
	if err = f.pool.QueryRow(f.ctx, `SELECT checked_through FROM qq_group_activity WHERE thread_id=$1`, turn.Thread).Scan(&watermark); err != nil {
		t.Fatal(err)
	}
	f.sql(`UPDATE proactive_group_config SET enabled=true`)
	t.Cleanup(func() { f.sql(`UPDATE proactive_group_config SET enabled=false`) })
	for range 3 {
		target, reason, e := f.s.ScheduleGroupOpen(f.ctx, f.p, time.Now(), true, group)
		if e != nil || target != group {
			t.Fatal(target, reason, e)
		}
		open := f.turn(true, true)
		if open.EventKind != "qq_group_open" {
			t.Fatal(open)
		}
		input, e := f.s.PrepareContext(f.ctx, open)
		if e != nil || len(input) == 0 {
			t.Fatal(e)
		}
		f.finish(open, "最近有个好玩的游戏")
		f.confirm()
		f.sql(`UPDATE events SET received_at=now()-interval '3 minutes' WHERE source_id=$1 AND kind='qq_group_open'`, f.s.SourceID)
	}
	if f.n(`SELECT count(*) FROM qq_group_activity WHERE thread_id=$1 AND checked_through=$2 AND next_check_at>now()+interval '1 minute'`, turn.Thread, watermark) != 1 {
		t.Fatal("opening changed patrol watermark")
	}
	if f.n(`SELECT count(*) FROM qq_group_queue WHERE event_id IN(SELECT id FROM events WHERE source_id=$1 AND kind IN ('qq_schedule_fire','qq_group_open'))`, f.s.SourceID) != 0 {
		t.Fatal("synthetic event queued")
	}
}
func TestExtractSchedulesAndCalendarIdempotency(t *testing.T) {
	f := phaseOneDB(t, "93721")
	const actor = "93722"
	f.set("friend", actor, 85)
	f.s.Memory.ClassifyConversations = true
	f.receive(1, actor, "", "明早七点叫我，我生日是阳历12月25日", false, qq.GroupRoster{}, true)
	turn := f.turn(false, true)
	x, err := f.s.ClaimTurnExtraction(f.ctx, "schedule-extract", turn)
	if err != nil || x == nil {
		t.Fatal(x, err)
	}
	x.Decision = memory.Decision{Action: "none", Schedules: []memory.Schedule{{Kind: "reminder", Target: "dm", FireAt: time.Now().Add(2 * time.Hour), Summary: "七点起床"}, {Kind: "reminder", Target: "group", FireAt: time.Now().Add(2 * time.Hour), Summary: "不能串群"}}, Anniversaries: []memory.Anniversary{{Kind: "birthday", Calendar: "solar", Month: 12, Day: 25}}}
	if err = f.s.CompleteExtraction(f.ctx, x, true, nil); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM bot_schedules WHERE source_id=$1`, f.s.SourceID) != 1 || f.n(`SELECT count(*) FROM memory_anniversaries WHERE source_id=$1`, f.s.SourceID) != 1 {
		t.Fatal("extraction missing or cross-target")
	}
	f.finish(turn, "好呀")
	f.confirm()
	date := time.Date(2026, 12, 25, 0, 5, 0, 0, time.FixedZone("BJ", 8*3600))
	for range 2 {
		if err = f.s.ScanCalendar(f.ctx, f.p, []string{actor}, date); err != nil {
			t.Fatal(err)
		}
	}
	if f.n(`SELECT count(*) FROM bot_schedules WHERE source_id=$1 AND kind='birthday' AND target_kind='dm'`, f.s.SourceID) != 1 || f.n(`SELECT count(*) FROM bot_schedules WHERE source_id=$1 AND kind='festival'`, f.s.SourceID) != 1 {
		t.Fatal("calendar duplicate")
	}
	f.sql(`UPDATE qq_relations SET proactive_suspended=true WHERE source_id=$1 AND actor_id=$2`, f.s.SourceID, actor)
	id := scheduleFixture(f, "external_event", "dm", actor, actor)
	if _, err = f.s.FireDueSchedule(f.ctx, f.p, []string{actor}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM bot_schedules WHERE id=$1 AND state='skipped'`, id) != 1 {
		t.Fatal("external wake bypassed suspension")
	}
}
func TestScheduledContextDoesNotReadPrivateMemory(t *testing.T) {
	f := phaseOneDB(t, "93731")
	const actor, group = "93732", "93733"
	f.set("friend", actor, 85)
	f.set("group", group, 85)
	repairFact(f, 1, actor, "", "秘密", "PRIVATE_MARKER_937", false)
	scheduleFixture(f, "self_timer", "group", group, actor)
	if _, err := f.s.FireDueSchedule(f.ctx, f.p, []string{actor}, time.Now()); err != nil {
		t.Fatal(err)
	}
	turn := f.turn(true, true)
	input, err := f.s.PrepareContext(f.ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(input)
	if strings.Contains(string(raw), "PRIVATE_MARKER") {
		t.Fatal("private memory leaked")
	}
	f.finish(turn, "")
}

func TestLifeFeedExternalWakeupsOnlyMatchShareableMemory(t *testing.T) {
	f := phaseOneDB(t, "93751")
	for i, actor := range []string{"93752", "93753", "93754"} {
		f.set("friend", actor, 85)
		key := "兴趣"
		if i == 2 {
			key = "PRIVATE_SURF_KEY"
		}
		repairFact(f, i+1, actor, "", key, "星河音乐祭", i != 2)
	}
	repo := store.ExternalPlugins{Pool: f.pool, SourceID: f.s.SourceID}
	for range 2 {
		var id int64
		if err := f.pool.QueryRow(f.ctx, `INSERT INTO bot_life_feeds(source_id,origin,kind,trigger_event,state,attempts,lease_until) VALUES($1,'surf','event',true,'summarizing',1,now()+interval '3 minutes') RETURNING id`, f.s.SourceID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if err := repo.FinishLifeFeed(f.ctx, store.LifeFeed{ID: id, Attempts: 1, TriggerEvent: true}, store.LifeFeedResult{InterestScore: 9, Summary: "星河音乐祭公布了新演出", Tags: []string{"星河音乐祭"}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if f.n(`SELECT count(*) FROM bot_schedules WHERE source_id=$1 AND kind='external_event'`, f.s.SourceID) != 2 {
		t.Fatal("daily per-target dedup or BM25 failed")
	}
	if f.n(`SELECT count(*) FROM bot_schedules WHERE source_id=$1 AND target_id='93754'`, f.s.SourceID) != 0 {
		t.Fatal("private-only memory matched external sharing")
	}
	cfg, err := f.s.ScheduleConfig(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.SurfEnabled = false
	if err = f.s.SaveScheduleConfig(f.ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, ok, e := f.s.ClaimSurf(f.ctx, time.Now()); e != nil || ok {
		t.Fatal(ok, e)
	}
	if f.n(`SELECT count(*) FROM bot_surf_runs WHERE source_id=$1`, f.s.SourceID) != 0 {
		t.Fatal("disabled surf created slots")
	}
	cfg.SurfEnabled = true
	cfg.SurfWindowStart = 0
	cfg.SurfWindowEnd = 24
	if err = f.s.SaveScheduleConfig(f.ctx, cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cfg.SurfEnabled = false
		cfg.SurfWindowStart = 10
		cfg.SurfWindowEnd = 22
		_ = f.s.SaveScheduleConfig(f.ctx, cfg)
	})
	if _, _, e := f.s.ClaimSurf(f.ctx, time.Now()); e != nil {
		t.Fatal(e)
	}
	f.sql(`UPDATE bot_surf_runs SET fire_at=now()-interval '1 minute' WHERE source_id=$1 AND state='pending'`, f.s.SourceID)
	slot, ok, e := f.s.ClaimSurf(f.ctx, time.Now())
	if e != nil || !ok {
		t.Fatal(slot, ok, e)
	}
	tags, e := f.s.SurfTags(f.ctx)
	if e != nil || strings.Contains(strings.Join(append(tags.Interests, tags.RecentTags...), " "), "PRIVATE_SURF_KEY") {
		t.Fatal(tags, e)
	}
}

func TestSchedulePendingLimitCancellationAndMemoryWithdrawal(t *testing.T) {
	f := phaseOneDB(t, "93761")
	const actor, other = "93762", "93763"
	f.set("friend", actor, 85)
	f.set("friend", other, 85)
	f.s.Memory.ClassifyConversations = true
	cfg, err := f.s.ScheduleConfig(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ReminderPendingLimit = 2
	if err = f.s.SaveScheduleConfig(f.ctx, cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cfg.ReminderPendingLimit = 5; _ = f.s.SaveScheduleConfig(f.ctx, cfg) })
	f.receive(1, actor, "", "我生日是12月25日，明早七点叫我", false, qq.GroupRoster{}, true)
	turn := f.turn(false, true)
	x, err := f.s.ClaimTurnExtraction(f.ctx, "reminder-test", turn)
	if err != nil || x == nil {
		t.Fatal(err)
	}
	x.Decision = memory.Decision{Action: "upsert", Key: "生日", Value: "本人的阳历生日是12月25日", Visibility: "private_only", Anniversaries: []memory.Anniversary{{Kind: "birthday", Calendar: "solar", Month: 12, Day: 25}}}
	for i := 1; i <= 3; i++ {
		x.Decision.Schedules = append(x.Decision.Schedules, memory.Schedule{Kind: "reminder", Target: "dm", FireAt: time.Now().Add(time.Duration(i) * time.Hour), Summary: "起床提醒"})
	}
	if err = f.s.CompleteExtraction(f.ctx, x, true, nil); err != nil {
		t.Fatal(err)
	}
	f.finish(turn, "好呀")
	f.confirm()
	if f.n(`SELECT count(*) FROM bot_schedules WHERE source_id=$1 AND state='pending'`, f.s.SourceID) != 2 || f.n(`SELECT count(*) FROM bot_schedules WHERE source_id=$1 AND skip_reason='pending_limit'`, f.s.SourceID) != 1 {
		t.Fatal("pending limit")
	}
	var own int64
	if err = f.pool.QueryRow(f.ctx, `SELECT id FROM bot_schedules WHERE source_id=$1 AND state='pending' ORDER BY fire_at LIMIT 1`, f.s.SourceID).Scan(&own); err != nil {
		t.Fatal(err)
	}
	otherID, err := f.s.AddSchedule(f.ctx, store.BotSchedule{Kind: "reminder", TargetKind: "dm", TargetID: other, Creator: other, FireAt: time.Now().Add(time.Hour), Summary: "别人的提醒"})
	if err != nil {
		t.Fatal(err)
	}
	f.receive(2, actor, "", "第一个提醒不用了", false, qq.GroupRoster{}, true)
	turn = f.turn(false, true)
	x, err = f.s.ClaimTurnExtraction(f.ctx, "reminder-test", turn)
	if err != nil || x == nil {
		t.Fatal(err)
	}
	x.Decision = memory.Decision{Action: "none", CancelScheduleIDs: []int64{own, otherID}}
	if err = f.s.CompleteExtraction(f.ctx, x, true, nil); err != nil {
		t.Fatal(err)
	}
	f.finish(turn, "好")
	f.confirm()
	if f.n(`SELECT count(*) FROM bot_schedules WHERE id=$1 AND state='cancelled'`, own) != 1 || f.n(`SELECT count(*) FROM bot_schedules WHERE id=$1 AND state='pending'`, otherID) != 1 {
		t.Fatal("cancellation scope")
	}
	f.receive(3, actor, "", "忘记我的生日吧", false, qq.GroupRoster{}, true)
	turn = f.turn(false, true)
	x, err = f.s.ClaimTurnExtraction(f.ctx, "reminder-test", turn)
	if err != nil || x == nil {
		t.Fatal(err)
	}
	x.Decision = memory.Decision{Action: "forget", Key: "生日"}
	if err = f.s.CompleteExtraction(f.ctx, x, true, nil); err != nil {
		t.Fatal(err)
	}
	f.finish(turn, "")
	if f.n(`SELECT count(*) FROM memory_anniversaries WHERE source_id=$1`, f.s.SourceID) != 0 || f.n(`SELECT count(*) FROM bot_schedules WHERE source_id=$1 AND creator_actor_id=$2 AND state='pending'`, f.s.SourceID, actor) != 0 {
		t.Fatal("forget did not cancel related schedules/anniversary")
	}
}

func TestFestivalHotToggleAndLateReminderReceipt(t *testing.T) {
	f := phaseOneDB(t, "93771")
	const actor = "93772"
	f.set("friend", actor, 85)
	date := time.Date(2026, 12, 25, 0, 5, 0, 0, time.FixedZone("BJ", 8*3600))
	if err := f.s.ScanCalendar(f.ctx, f.p, []string{actor}, date); err != nil {
		t.Fatal(err)
	}
	cfg, err := f.s.ScheduleConfig(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	original := cfg
	cfg.Festivals = append([]store.FestivalConfig(nil), cfg.Festivals...)
	for i := range cfg.Festivals {
		if cfg.Festivals[i].ID == "christmas" {
			cfg.Festivals[i].Enabled = false
		}
	}
	if err = f.s.SaveScheduleConfig(f.ctx, cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.s.SaveScheduleConfig(f.ctx, original) })
	f.sql(`UPDATE bot_schedules SET fire_at=now()-interval '1 second',expires_at=now()+interval '1 hour' WHERE source_id=$1`, f.s.SourceID)
	if _, err = f.s.FireDueSchedule(f.ctx, f.p, []string{actor}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM bot_schedules WHERE source_id=$1 AND kind='festival' AND state='skipped'`, f.s.SourceID) != 1 {
		t.Fatal("festival switch did not affect pending greeting")
	}
	id := scheduleFixture(f, "reminder", "dm", actor, actor)
	if _, err = f.s.FireDueSchedule(f.ctx, f.p, []string{actor}, time.Now()); err != nil {
		t.Fatal(err)
	}
	turn := f.turn(true, true)
	f.finish(turn, "该起来啦")
	d, err := f.s.Claim(f.ctx, "late-reminder", f.p)
	if err != nil || d == nil {
		t.Fatal(d, err)
	}
	if err = f.s.ScheduleAction(f.ctx, id, "cancel"); err != nil {
		t.Fatal(err)
	}
	if err = f.s.Finish(f.ctx, d.ActionID, d.Fence, "confirmed", "", "937999"); err != nil {
		t.Fatal(err)
	}
	if f.n(`SELECT count(*) FROM bot_schedules WHERE id=$1 AND state='fired'`, id) != 1 {
		t.Fatal("actual confirmed delivery must be visible")
	}
}

func TestConfigurableLifeFeedItemLimits(t *testing.T) {
	f := phaseOneDB(t, "93781")
	const group = "93782"
	f.set("group", group, 85)
	repo := store.ExternalPlugins{Pool: f.pool, SourceID: f.s.SourceID}
	origLife, err := repo.LifeConfig(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	origSched, err := f.s.ScheduleConfig(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = repo.SaveLifeConfig(f.ctx, origLife)
		_ = f.s.SaveScheduleConfig(f.ctx, origSched)
	})
	sched := origSched
	sched.SurfItemsPerRun = 4
	if err = f.s.SaveScheduleConfig(f.ctx, sched); err != nil {
		t.Fatal(err)
	}
	if loaded, err := f.s.ScheduleConfig(f.ctx); err != nil || loaded.SurfItemsPerRun != 4 {
		t.Fatalf("surf_items_per_run not persisted: %+v err=%v", loaded, err)
	}
	for i := range 5 {
		f.sql(`INSERT INTO bot_life_feeds(source_id,origin,kind,state,interest_score,summary,impression,summarized_at)
		       VALUES($1,'surf','article','ready',9,$2,$3,now()-($4::int)*interval '1 minute')`,
			f.s.SourceID, "公开见闻摘要"+string(rune('A'+i)), "公开见闻感受", i)
	}
	life := origLife
	life.ChatContextLimit = 2
	life.ProfileContextLimit = 3
	life.ExternalEventDailyLimit = 1
	if err = repo.SaveLifeConfig(f.ctx, life); err != nil {
		t.Fatal(err)
	}
	material, err := f.s.ProfileMaterial(f.ctx, "")
	if err != nil || len(material.Self) != 3 {
		t.Fatalf("expected 3 profile life feeds, got %d err=%v", len(material.Self), err)
	}
	id := scheduleFixture(f, "self_timer", "group", group, "93783")
	if _, err = f.s.FireDueSchedule(f.ctx, f.p, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	turn := f.turn(true, true)
	input, err := f.s.PrepareContext(f.ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	feedBlocks := 0
	for _, m := range input {
		if strings.Contains(m.Text, `source="bot_public"`) {
			feedBlocks++
		}
	}
	if feedBlocks != 2 {
		t.Fatalf("expected 2 chat life feed blocks, got %d (schedule %d)", feedBlocks, id)
	}
	f.finish(turn, "")
	for i, actor := range []string{"93784", "93785"} {
		f.set("friend", actor, 85)
		repairFact(f, i+1, actor, "", "音乐偏好", "星夜交响乐", true)
	}
	var feedID int64
	if err = f.pool.QueryRow(f.ctx, `INSERT INTO bot_life_feeds(source_id,origin,kind,trigger_event,state,attempts,lease_until) VALUES($1,'plugin','event',true,'summarizing',1,now()+interval '3 minutes') RETURNING id`, f.s.SourceID).Scan(&feedID); err != nil {
		t.Fatal(err)
	}
	if err = repo.FinishLifeFeed(f.ctx, store.LifeFeed{ID: feedID, Attempts: 1, TriggerEvent: true}, store.LifeFeedResult{InterestScore: 9, Summary: "星夜交响乐限时巡演", Tags: []string{"星夜交响乐"}}, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.n(`SELECT count(*) FROM bot_schedules WHERE source_id=$1 AND kind='external_event'`, f.s.SourceID); got != 1 {
		t.Fatalf("expected external_event_daily_limit=1 to cap schedules at 1, got %d", got)
	}
}
