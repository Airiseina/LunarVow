package router

import (
	"context"
	"lunarvow/internal/store"
	"lunarvow/internal/task"
	"testing"
)

type gatewayLedger struct {
	binding *store.PlatformBinding
	jobs    int
}

func (l *gatewayLedger) ApprovedGatewayBinding(context.Context, string, string) (*store.PlatformBinding, error) {
	return l.binding, nil
}
func (l *gatewayLedger) EnqueueGatewayExtraction(context.Context, store.PlatformBinding, string) error {
	l.jobs++
	return nil
}

func TestGatewayGraph(t *testing.T) {
	db := &gatewayLedger{}
	calls := 0
	flow, err := NewGatewayIngress(t.Context(), db, func(context.Context, string, string, func(context.Context) bool) (task.Decision, error) {
		calls++
		return task.Decision{Kind: "lookup", Query: "天气"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		text  string
		video bool
		want  string
	}{{"你好呀", false, "chat"}, {"申请绑定 QQ 123456", false, "binding"}, {"看这个", true, "video"}, {"帮我查一下天气", false, "lookup"}} {
		d, err := flow(t.Context(), GatewayMessage{Text: tc.text, Video: tc.video})
		if err != nil || d.Kind != tc.want || d.Kind == "binding" && d.QQ != "123456" {
			t.Fatal(d, err)
		}
	}
	if calls != 1 || db.jobs != 0 {
		t.Fatal(calls, db.jobs)
	}
	for _, score := range []int{59, 60} {
		db.binding = &store.PlatformBinding{Score: score}
		if _, err = flow(t.Context(), GatewayMessage{Text: "你好"}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 || db.jobs != 1 {
		t.Fatal(calls, db.jobs)
	}
}
