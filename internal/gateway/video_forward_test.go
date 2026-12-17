package gateway

import (
	"context"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type countInspections struct{ n atomic.Int32 }

func (c *countInspections) InspectVideo(context.Context, VideoRef) (InspectEvidence, error) {
	c.n.Add(1)
	return InspectEvidence{Video: VideoMetadata{BVID: "BV1234567890", AID: "42"}}, nil
}
func TestVideoSingleflight(t *testing.T) {
	i := &countInspections{}
	c := videoCache{inspector: i, entries: map[VideoRef]*videoEntry{}}
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() { _, _ = c.InspectVideo(t.Context(), VideoRef{AID: "42"}) })
	}
	wg.Wait()
	_, _ = c.InspectVideo(t.Context(), VideoRef{BVID: "BV1234567890", Platform: "bilibili", Page: 1})
	if i.n.Load() != 1 {
		t.Fatal(i.n.Load())
	}
	for _, e := range c.entries {
		e.until = time.Now().Add(-time.Minute)
	}
	_, _ = c.InspectVideo(t.Context(), VideoRef{AID: "42"})
	if i.n.Load() != 2 {
		t.Fatal("expired")
	}
}
func TestVideoTarget(t *testing.T) {
	for _, c := range [][5]string{{"发我QQ", "client", "auto", "client", "qq"}, {"QQ发我", "client", "auto", "client", "qq"}, {"就在B站发", "qq", "qq", "qq", "client"}, {"", "qq", "client", "client", "qq"}, {"", "inherit", "qq", "client", "qq"}, {"", "auto", "qq", "client", "client"}, {"", "inherit", "auto", "qq", "qq"}} {
		if videoTarget(c[0], c[1], c[2], c[3]) != c[4] {
			t.Fatal(c)
		}
	}
}

type videoFixture struct {
	*dmFixture
	b *store.PlatformBinding
}

func (f *videoFixture) ApprovedGatewayBinding(context.Context, string, string) (*store.PlatformBinding, error) {
	return f.b, nil
}
func TestForwardVideoPaths(t *testing.T) {
	r, f, m := dmTest(t)
	db := &videoFixture{dmFixture: f}
	r.db = db
	if ok, err := r.ForwardVideo(t.Context(), m); !ok || err != nil || f.action.Operation != "send_dm_video" || !strings.Contains(string(f.action.Payload), `"aid":"123"`) {
		t.Fatal(err, f.action)
	}
	m.Text = "发我QQ"
	sent := 0
	r.SendQQ = func(ctx context.Context, b store.PlatformBinding, text, key string) error {
		if !strings.Contains(text, "https://www.bilibili.com/video/av123") {
			t.Fatal(text)
		}
		sent++
		return nil
	}
	for _, b := range []*store.PlatformBinding{nil, {Score: 59}, {Score: 60, QQActorID: "77777"}} {
		db.b = b
		if _, err := r.ForwardVideo(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	if sent != 1 {
		t.Fatal(sent)
	}
}

func (f *videoFixture) VideoBinding(context.Context, string, string, string) (*store.PlatformBinding, error) {
	return f.b, nil
}
func TestQQVideoTurn(t *testing.T) {
	r, f, _ := dmTest(t)
	db := &videoFixture{dmFixture: f}
	r.db = db
	r.QQSource = func(context.Context) (string, error) { return "qq", nil }
	r.QQFriend = func(context.Context, string) bool { return true }
	turn := &store.Turn{Message: qq.Message{Kind: "dm", Actor: "12345", Text: "https://www.bilibili.com/video/BV1234567890"}}
	if r.ForwardFromQQ(t.Context(), turn, nil, true) != bindingNotice {
		t.Fatal("unbound")
	}
	db.b = &store.PlatformBinding{Score: 60, QQActorID: "12345", GatewaySourceID: "source", VideoForwardTarget: "qq"}
	if !strings.Contains(r.ForwardFromQQ(t.Context(), turn, nil, true), "BV1234567890") {
		t.Fatal("bound")
	}
	r.QQFriend = func(context.Context, string) bool { return false }
	if r.ForwardFromQQ(t.Context(), turn, nil, true) != bindingNotice {
		t.Fatal("removed friend")
	}
}
