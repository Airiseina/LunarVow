package store

import (
	"lunarvow/internal/memory"
	"strings"
	"testing"
	"time"
)

func TestMemoryFactDateAndOwner(t *testing.T) {
	f := memory.Fact{Key: "生日", Body: "3月5日", ValidFrom: time.Date(2026, 3, 1, 18, 0, 0, 0, time.UTC), Subject: "22", SubjectName: "小北"}
	if line := memoryFactLine(f, "22"); line != "- [2026-03-02] 生日：3月5日" {
		t.Fatal(line)
	}
	if line := memoryFactLine(f, "33"); !strings.Contains(line, "[2026-03-02 · 关于小北]") {
		t.Fatal(line)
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
