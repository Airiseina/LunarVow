package store

import (
	"fmt"
	"lunarvow/internal/memory"
	"strings"
	"testing"
	"time"
)

func TestMemoryFactDateAndOwner(t *testing.T) {
	f := memory.Fact{Key: "生日", Body: "3月5日", ValidFrom: time.Date(2026, 3, 1, 18, 0, 0, 0, time.UTC), Subject: "22", SubjectName: "小北"}
	if line := memoryFactLine(f, "22"); line != "- [2026-03-02 02:00] 生日：3月5日" {
		t.Fatal(line)
	}
	if line := memoryFactLine(f, "33"); !strings.Contains(line, "[2026-03-02 02:00 · 群友 小北]") {
		t.Fatal(line)
	}
	now := time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC) // 11:00 CST
	recent := memory.Fact{Key: "近况", Body: "刚下早八", ValidFrom: now.Add(-2 * time.Hour), Subject: "22"}
	if line := memoryFactLineAt(recent, "22", now); line != "- [2026-12-08 09:00 · 2小时前] 近况：刚下早八" {
		t.Fatal(line)
	}
	gap := historyTimeGapAnchor(now.Add(-45*time.Minute), now, now)
	if !strings.Contains(gap, "11:00") || !strings.Contains(gap, "45 分钟") {
		t.Fatal(gap)
	}
}

func TestMemoryFactsContextSeparatesOwners(t *testing.T) {
	date := time.Date(2026, 3, 1, 18, 0, 0, 0, time.UTC)
	peer := memory.Fact{ID: 1, Subject: "peer", SubjectName: "小北", Key: "忌口", Body: "不吃芒果", ValidFrom: date}
	own := memory.Fact{ID: 2, Subject: "self", Key: "偏好", Body: "清汤", ValidFrom: date}
	public := memory.Fact{ID: 3, Key: "安排", Body: "周六聚餐"}
	text, included := memoryFactsContext([]memory.Fact{peer, own, public}, "self")
	want := "当前发言者本人记忆：\n- [2026-03-02 02:00] 偏好：清汤\n- 安排：周六聚餐\n" +
		"被提及群友的公开信息（非当前发言者本人，请严格按姓名区分归属）：\n- [2026-03-02 02:00 · 群友 小北] 忌口：不吃芒果\n"
	if text != want || len(included) != 3 || included[0].ID != 2 || included[1].ID != 3 || included[2].ID != 1 {
		t.Fatal(text, included)
	}
	text, included = memoryFactsContext([]memory.Fact{public, own}, "self")
	if text != "- 安排：周六聚餐\n- [2026-03-02 02:00] 偏好：清汤\n" || len(included) != 2 || included[0].ID != 3 {
		t.Fatal("single-owner formatting or rank changed", text, included)
	}
	peer.SubjectName = ""
	if line := memoryFactLine(peer, "self"); !strings.Contains(line, "群友 peer") {
		t.Fatal("missing identifier fallback", line)
	}
	text, _ = memoryFactsContext([]memory.Fact{peer}, "self")
	if strings.Contains(text, "当前发言者本人记忆") || !strings.HasPrefix(text, "被提及群友的公开信息") {
		t.Fatal("empty own section", text)
	}
}

func TestMemoryFactsContextBudgetIncludesHeadings(t *testing.T) {
	var facts []memory.Fact
	for i := range 40 {
		f := memory.Fact{ID: int64(i + 1), Subject: "self", Key: fmt.Sprintf("事实%02d", i), Body: strings.Repeat("记忆", 20)}
		if i >= 10 {
			f.Subject, f.SubjectName = "peer", "小北"
		}
		facts = append(facts, f)
	}
	text, included := memoryFactsContext(facts, "self")
	if len(text) > 3000 || len(included) <= 10 || len(included) >= len(facts) {
		t.Fatal("invalid bounded selection", len(text), len(included))
	}
	for i, f := range facts {
		if got := strings.Contains(text, memoryFactLine(f, "self")+"\n"); got != (i < len(included)) {
			t.Fatalf("fact %d membership differs from dependency selection", i)
		}
	}
	oversized := memory.Fact{Subject: "peer", Body: strings.Repeat("长", 1000)}
	if text, selected := memoryFactsContext([]memory.Fact{oversized}, "self"); text != "" || len(selected) != 0 {
		t.Fatal("empty header consumed the budget", text, selected)
	}
}
func TestRecallTimeWindows(t *testing.T) {
	for q, days := range map[string]int{
		"近三天": 3, "最近几天": 3, "最近一周": 7, "最近一个月": 30,
		"上个月": memoryPreviousMonth, "这周": memoryCurrentWeek, "近半年": 183, "过去一年": 365,
		"我上个月说吃素，这周改吃牛肉了": memoryCurrentWeek,
		"上个月和近半年":         183, "上个月和最近三天": 3,
	} {
		if got := scopeArgs(AccessScope{}, q)[6]; got != days {
			t.Errorf("%s: %v", q, got)
		}
	}
}
func TestSingleValueKeysKeepInterestsMultivalued(t *testing.T) {
	for _, k := range []string{"称呼", "饮食限制", "饮食方式", "居住地", "居住城市", "所在地", "住址", "忌口", "昵称", "生日", "当前通勤终点", "常住城市", "作息时间", "目前职业", "城市", "工作"} {
		if !memory.SingleValueKey(k) {
			t.Fatal(k)
		}
	}
	for _, k := range []string{"偏好", "爱好", "兴趣", "经历", "约定", "近况", "饮食偏好", "职业兴趣", "居住经历", "通勤近况", "生日约定", "常住城市偏好", "合作工作经历", "城市漫游", "工作计划"} {
		if memory.SingleValueKey(k) {
			t.Fatal(k)
		}
	}
}
