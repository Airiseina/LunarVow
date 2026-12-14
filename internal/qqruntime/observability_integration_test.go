//go:build integration

package qqruntime_test

import (
	"encoding/json"
	"testing"
	"time"

	"lunarvow/internal/router"
	"lunarvow/internal/telemetry"
)

func TestIngressClaimAndDeliveryIDs(t *testing.T) {
	f := phaseOneDB(t, "68121")
	rt, err := telemetry.Setup(f.ctx, telemetry.Config{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(f.ctx)
	ingress, err := router.NewIngress(f.ctx, f.s, nil, f.p, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ingress.Invoke(f.ctx, json.RawMessage(`{"post_type":"meta_event","meta_event_type":"heartbeat"}`)); err != nil {
		t.Fatal(err)
	}
	if len(rt.Projector.List(telemetry.Filter{})) != 0 {
		t.Fatal("heartbeat traced")
	}
	for i, body := range []string{"星露谷联机计划", "音乐节车票预订"} {
		msg, err := json.Marshal(map[string]any{"post_type": "message", "message_type": "private", "sub_type": "friend", "self_id": f.p.Account, "user_id": "68123", "message_id": i + 1, "time": time.Now().Unix(), "message": []any{map[string]any{"type": "text", "data": map[string]string{"text": body}}}})
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := ingress.Invoke(f.ctx, msg); err != nil || !ok {
			t.Fatal("ingress", ok, err)
		}
	}
	x := f.turn(false, true)
	if len(x.EventIDs) != 2 || x.EventIDs[0] != x.Event {
		t.Fatalf("unexpected coalesced events %v", x.EventIDs)
	}
	for _, id := range x.EventIDs {
		rows := rt.Projector.List(telemetry.Filter{EventID: id, ThreadID: x.Thread})
		if len(rows) != 1 || rows[0].Name != "qq.ingress" {
			t.Fatal("missing ingress mapping", rows)
		}
		d, _ := rt.Projector.Get(rows[0].TraceID)
		if d.Spans[0].Attributes["outcome"] != "direct" {
			t.Fatal("wrong ingress outcome")
		}
	}
	f.finish(x, "周四再联机")
	d, err := f.s.Claim(f.ctx, "trace-test", f.p)
	if err != nil || d == nil || d.TurnID != x.ID || d.ThreadID != x.Thread || d.EventID != x.Event {
		t.Fatal("missing delivery mapping", err)
	}
	if err = f.s.Finish(f.ctx, d.ActionID, d.Fence, "confirmed", "receipt", "71111"); err != nil {
		t.Fatal(err)
	}
}
