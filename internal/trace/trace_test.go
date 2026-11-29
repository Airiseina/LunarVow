package trace

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestReadableMemoryKeysAndPrivateBodiesShareSanitizedSinks(t *testing.T) {
	var console bytes.Buffer
	ring := NewRing()
	log := New(&console, "info", "text", ring, "test-api-secret")
	log.Info("记忆保存", "fact_key", "周末爱好", "id", 42, "format", "simple_note", "memory_type", "semantic", "visibility", "private_only", "body", "PRIVATE_SENTINEL")
	log.Info("记忆保存", "fact_key", "公开兴趣", "visibility", "chat_shareable", "body", "周末喜欢打羽毛球")
	log.Info("凭据检查", "api_key", "test-api-secret", "fact_key", "手机号13800138000", "body", "密码：p4ss-word")
	if s := console.String(); !strings.Contains(s, "周末爱好") || !strings.Contains(s, "公开兴趣") || !strings.Contains(s, "打羽毛球") || !strings.Contains(s, "私密正文已隐藏") || strings.Contains(s, "PRIVATE_SENTINEL") || strings.Contains(s, "test-api-secret") || strings.Contains(s, "13800138000") || strings.Contains(s, "p4ss-word") {
		t.Fatal("console sanitization or readability", s)
	}
	for _, event := range ring.Snapshot() {
		if s := fmt.Sprint(event); strings.Contains(s, "PRIVATE_SENTINEL") || strings.Contains(s, "test-api-secret") || strings.Contains(s, "13800138000") || strings.Contains(s, "p4ss-word") {
			t.Fatal("unsanitized trace", s)
		}
	}
}
func TestRingBoundedAndSlowSubscriberDoesNotBlock(t *testing.T) {
	ring := NewRing()
	_, stop := ring.Subscribe()
	defer stop()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 100 {
				ring.add(Event{Message: "并发事件"})
			}
		})
	}
	wg.Wait()
	events := ring.Snapshot()
	if len(events) != 200 || events[0].ID != 201 || events[199].ID != 400 {
		t.Fatal("bounded ordering", len(events))
	}
}
