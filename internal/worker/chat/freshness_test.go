package chat

import (
	"context"
	"lunarvow/internal/store"
	"testing"
)

type freshnessStub struct {
	recent string
	marked bool
}

func (s *freshnessStub) NewGroupMessages(context.Context, *store.Turn) (string, error) {
	return s.recent, nil
}
func (s *freshnessStub) MarkGroupStale(context.Context, *store.Turn) error {
	s.marked = true
	return nil
}
func TestGroupDraftFreshness(t *testing.T) {
	s := &freshnessStub{}
	n := 0
	check := func(context.Context, string, string, string) (bool, error) { n++; return true, nil }
	if staleDraft(t.Context(), s, &store.Turn{}, "草稿", check) || n != 0 {
		t.Fatal("no new messages")
	}
	s.recent = "已有答案"
	if !staleDraft(t.Context(), s, &store.Turn{}, "草稿", check) || !s.marked || n != 1 {
		t.Fatal("stale draft sent")
	}
	if staleDraft(t.Context(), s, &store.Turn{}, "草稿", func(context.Context, string, string, string) (bool, error) { return true, context.DeadlineExceeded }) {
		t.Fatal("timeout suppressed draft")
	}
}
