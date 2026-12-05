package store

import (
	"testing"
	"time"
)

func TestConfirmedPartWinsOverFinalCallbackRejection(t *testing.T) {
	if !deliveryFinishAllowed("not_sent", "confirmed", "partial_delivery", true) {
		t.Fatal("confirmed earlier part lost to main-echo rejection")
	}
	for _, v := range []struct {
		current, state, code string
		fenced               bool
	}{
		{"not_sent", "confirmed", "partial_delivery", false}, {"not_sent", "confirmed", "receipt", true}, {"confirmed", "not_sent", "platform_rejected", false}, {"confirmed", "confirmed", "partial_delivery", true},
	} {
		if deliveryFinishAllowed(v.current, v.state, v.code, v.fenced) {
			t.Fatal("terminal outcome overwritten", v)
		}
	}
}

func TestChatClockUsesBeijingPeriods(t *testing.T) {
	for _, v := range []struct {
		hour   int
		period string
	}{{0, "凌晨"}, {5, "早上"}, {9, "上午"}, {11, "中午"}, {14, "下午"}, {17, "傍晚"}, {19, "晚上"}, {23, "深夜"}} {
		now := time.Date(2026, 12, 3, v.hour, 30, 0, 0, beijing)
		want := "时间：2026-12-03（周四）" + now.Format("15:04") + "（" + v.period + " · 工作日）"
		if got := chatClock(now.UTC()); got != want {
			t.Fatal(got, want)
		}
	}
}
