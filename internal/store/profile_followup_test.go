package store

import (
	"lunarvow/internal/worker/profile"
	"testing"
	"time"
)

func TestQzoneFollowupsRequireFreshPublicNonSensitiveTopic(t *testing.T) {
	now := time.Now()
	a := profile.Action{TargetUin: "60", RefTID: "post", FeedTime: now.Add(-time.Hour).Unix(), DMFollowup: &profile.DMFollowup{Trigger: true, Topic: "通关", Summary: "对方刚打通了共同喜欢的游戏"}}
	if !validQzoneFollowup(a, now) {
		t.Fatal(a)
	}
	for _, timestamp := range []int64{0, now.Add(-25 * time.Hour).Unix(), now.Add(time.Hour).Unix()} {
		copy := a
		copy.FeedTime = timestamp
		if validQzoneFollowup(copy, now) {
			t.Fatal(timestamp)
		}
	}
	a.DMFollowup = &profile.DMFollowup{Trigger: true, Topic: "", Summary: "游戏"}
	if validQzoneFollowup(a, now) {
		t.Fatal("empty topic")
	}
}
