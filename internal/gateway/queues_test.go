package gateway

import (
	"context"
	"lunarvow/internal/store"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestGatewayIngressRotation(t *testing.T) {
	q := newIngressQueue()
	for range 200 {
		q.push("a")
	}
	q.push("b")
	if q.pop(t.Context()) != "a" {
		t.Fatal("first")
	}
	q.push("a")
	if q.pop(t.Context()) != "b" || q.pop(t.Context()) != "a" {
		t.Fatal("starvation")
	}
	for i := range 200 {
		q.push(strconv.Itoa(i))
	}
	if len(q.sources) != 128 {
		t.Fatal("buffer size")
	}
}

type isolatedDB struct {
	*dmFixture
	claimed sync.Map
}

func (d *isolatedDB) ClaimGatewayOutbox(ctx context.Context, id string) (*store.GatewayAction, error) {
	if _, loaded := d.claimed.LoadOrStore(id, true); loaded {
		return nil, nil
	}
	return &store.GatewayAction{SourceID: id, PeerID: "peer", Operation: "send_dm_video", Payload: []byte(`{"video":{"aid":"123"},"reply_to":{"peer_id":"peer"}}`)}, nil
}
func (d *isolatedDB) SettleGatewayOutboxConfirmed(context.Context, store.GatewayAction, string, string) error {
	return nil
}
func (d *isolatedDB) SettleGatewayOutboxUnknown(context.Context, store.GatewayAction, string) error {
	return nil
}

type isolatedSession struct {
	*dmFixture
	id      string
	started chan OutboundRequest
	done    chan struct{}
}

func (s *isolatedSession) SourceID() string            { return s.id }
func (s *isolatedSession) HasCapability(c string) bool { return c == "dm.video" || c == "dm.delivery" }
func (s *isolatedSession) SendDM(ctx context.Context, r OutboundRequest) (OutboundResult, error) {
	defer close(s.done)
	s.started <- r
	if s.id == "a" {
		<-ctx.Done()
		return OutboundResult{}, ctx.Err()
	}
	return OutboundResult{Outcome: "confirmed"}, nil
}

func TestSendersIndependent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	h := NewHub(nil)
	d := &isolatedDB{dmFixture: &dmFixture{}}
	r := NewRuntime(h, d, d)
	done := make(chan struct{})
	go func() { defer close(done); r.senders(ctx) }()
	var a *isolatedSession
	for _, id := range []string{"a", "b"} {
		s := &isolatedSession{d.dmFixture, id, make(chan OutboundRequest, 1), make(chan struct{})}
		if h.Reserve(s) != nil || !h.Activate(s) {
			t.Fatal(id)
		}
		if id == "a" {
			a = s
		}
		select {
		case req := <-s.started:
			if req.MediaRef == nil || req.MediaRef.AID != "123" {
				t.Fatal(req)
			}
		case <-ctx.Done():
			t.Fatal("blocked", id)
		}
	}
	h.Release(a)
	select {
	case <-a.done:
	case <-ctx.Done():
		t.Fatal("disconnect did not stop sender")
	}
	cancel()
	<-done
}
