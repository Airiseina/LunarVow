package gateway

import (
	"context"
	"encoding/json"
	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"lunarvow/internal/router"
	"lunarvow/internal/store"
	"lunarvow/internal/task"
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
func TestBilibiliShareMessage(t *testing.T) {
	v := VideoRef{BVID: "BV1234567890"}
	const url = "https://www.bilibili.com/video/BV1234567890"
	for _, tc := range []struct{ title, note, want string }{
		{" 标题 ", " ", "【标题】 " + url},
		{" 标\r\n\t\x00题 ", " 推荐一下！ ", "【标 题】 " + url + "\n推荐一下！"},
		{"", "", url},
	} {
		if got := BilibiliShareMessage(v, tc.title, tc.note); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
	if got := BilibiliShareMessage(VideoRef{}, "标题", "推荐"); got != "" {
		t.Fatal(got)
	}
	if got := videoShare(v, qq.VideoCard{Title: "标题"}, "").Text(); got != "标题\n看看这个～\n"+url {
		t.Fatal(got)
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
	if ok, err := r.ForwardVideo(t.Context(), m); !ok || err != nil || f.action.Operation != "send_dm_video" || strings.Contains(string(f.action.Payload), "allow_replied") || !strings.Contains(string(f.action.Payload), `"aid":"123"`) {
		t.Fatal(err, f.action)
	}
	var payload dmPayload
	if json.Unmarshal(f.action.Payload, &payload) != nil || payload.Text != "" {
		t.Fatal(string(f.action.Payload))
	}
	m.Text = "发我QQ"
	sent := 0
	r.SendQQ = func(ctx context.Context, b store.PlatformBinding, video qq.VideoShare, key string) error {
		text := video.Text()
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
func (f *videoFixture) CanShareQQVideo(context.Context, string, string) bool { return true }
func (f *videoFixture) VideoAnchor(context.Context, store.PlatformBinding) (store.ChannelInboxEvent, string, string, error) {
	now := time.Now()
	return store.ChannelInboxEvent{PlatformMessageID: "key", Seq: "42", PlatformAt: &now}, "event", "thread", nil
}

func TestQQVideoTurn(t *testing.T) {
	r, f, _ := dmTest(t)
	db := &videoFixture{dmFixture: f}
	r.db = db
	r.QQSource = func(context.Context) (string, error) { return "qq", nil }
	r.QQFriend = func(context.Context, string) bool { return true }
	turn := &store.Turn{Message: qq.Message{Kind: "dm", Actor: "12345", Text: "https://www.bilibili.com/video/BV1234567890"}}
	if !strings.Contains(r.ForwardFromQQ(t.Context(), turn, nil, true), "BV1234567890") || turn.VideoShare == nil {
		t.Fatal("unbound")
	}
	db.b = &store.PlatformBinding{Score: 60, QQActorID: "12345", GatewaySourceID: "source", VideoForwardTarget: "qq"}
	if !strings.Contains(r.ForwardFromQQ(t.Context(), turn, nil, true), "BV1234567890") {
		t.Fatal("bound")
	}
	db.b.VideoForwardTarget = "client"
	db.b.ExternalUserID = "peer"
	f.state.LastConsumedSeq = new("42")
	turn.VideoReply = `{"kind":"video_forward","note":" 推荐！ "}`
	got := r.ForwardFromQQ(t.Context(), turn, nil, true)
	var payload dmPayload
	if f.action.Operation != "send_dm_video" || json.Unmarshal(f.action.Payload, &payload) != nil || payload.Text != "推荐！" || !payload.AllowReplied || payload.ReplyTo.Seq != "42" {
		t.Fatal(got, string(f.action.Payload))
	}
	if err := r.send(t.Context(), "source"); err != nil || !f.sent.AllowReplied {
		t.Fatal(err, f.sent)
	}
	db.b.VideoForwardTarget = "qq"
	r.QQFriend = func(context.Context, string) bool { return false }
	if strings.Contains(r.ForwardFromQQ(t.Context(), turn, nil, true), "BV1234567890") {
		t.Fatal("removed friend")
	}
}

type feedFixture struct {
	*videoFixture
	routes, fetches int
}

func (f *feedFixture) HasCapability(c string) bool {
	return c == "video.popular" || f.dmFixture.HasCapability(c)
}
func (f *feedFixture) BrowseFeed(context.Context, BrowseRequest) (BrowseResult, error) {
	f.fetches++
	return BrowseResult{Items: []BrowseItem{
		{ExternalID: "BV1234567890", Title: "旧视频", URL: "https://www.bilibili.com/video/BV1234567890"},
		{ExternalID: "BV1234567891", Title: "新视频", URL: "https://www.bilibili.com/video/BV1234567891"},
	}}, nil
}
func (f *feedFixture) RouteGateway(context.Context, string, string, func(context.Context) bool) (task.Decision, error) {
	f.routes++
	return task.Decision{Kind: "video_feed", Feed: "popular"}, nil
}
func (f *feedFixture) TransitionGatewayTurn(context.Context, store.GatewayTurn, string, string) error {
	return nil
}
func (f *feedFixture) Chat(_ context.Context, _ string, msgs []model.Message, _ func(context.Context) bool) (string, error) {
	for _, m := range msgs {
		f.chatText += m.Text
	}
	return `{"kind":"video_forward","bvid":"BV1234567891","note":"一起看看这个！"}`, nil
}
func TestVideoFeedDiscoveryBothDMs(t *testing.T) {
	_, base, m := dmTest(t)
	f := &feedFixture{videoFixture: &videoFixture{dmFixture: base}}
	h := NewHub(nil)
	r := NewRuntime(h, f, f)
	if h.Reserve(f) != nil || !h.Activate(f) {
		t.Fatal("activation")
	}
	r.QQSource = func(context.Context) (string, error) { return "qq", nil }
	r.QQFriend = func(context.Context, string) bool { return true }
	ctx := t.Context()
	flow, err := router.NewGatewayIngress(ctx, f, f.RouteGateway)
	if err != nil {
		t.Fatal(err)
	}
	turn := &store.Turn{Message: qq.Message{Kind: "dm", Text: "晚上好"}}
	r.ForwardFromQQ(ctx, turn, nil, false)
	if _, err = flow(ctx, router.GatewayMessage{Text: "晚上好"}); err != nil || f.routes != 0 {
		t.Fatal(f.routes, err)
	}
	m.Text = "今天B站有什么热门视频"
	m.Attachments = nil
	turn.Message.Text = m.Text
	r.ForwardFromQQ(ctx, turn, nil, false)
	if !strings.Contains(turn.VideoFeed, "<bilibili_feed") {
		t.Fatal(turn.VideoFeed)
	}
	turn.VideoReply = `{"kind":"video_forward","bvid":"BV1234567891","note":"一起看看这个！"}`
	reply := r.ForwardFromQQ(ctx, turn, []model.Message{{Text: turn.VideoFeed}}, true)
	if !strings.Contains(reply, "新视频") || !strings.Contains(reply, "一起看看这个！") || !strings.Contains(reply, "BV1234567891") {
		t.Fatal(reply)
	}
	w := workers{Runtime: r, flow: flow, chatQ: make(chan *work, 1)}
	j := &work{msg: m}
	if handed, err := w.dispatch(ctx, j); err != nil || !handed {
		t.Fatal(err)
	}
	if _, err = w.reply(ctx, <-w.chatQ); err != nil || !strings.Contains(f.chatText, "<bilibili_feed") || f.routes != 2 || f.fetches != 1 || f.action.Operation != "send_dm_video" || !strings.Contains(string(f.action.Payload), "BV1234567891") || !strings.Contains(string(f.action.Payload), "一起看") {
		t.Fatal(err, f.chatText, f.routes, f.fetches, f.action)
	}
	e := h.feeds[[2]string{"source", "popular"}]
	if time.Until(e.expires) < 4*time.Minute || time.Until(e.expires) > 5*time.Minute {
		t.Fatal(e.expires)
	}
	e.expires = time.Now().Add(-time.Second)
	h.VideoFeedContext(ctx, "source", "popular")
	if f.fetches != 2 {
		t.Fatal(f.fetches)
	}
}

func TestSpecificMemoryVideo(t *testing.T) {
	refs := []qq.VideoCard{{BVID: "BV1234567890"}, {BVID: "BV1234567891"}}
	v, _ := selectedVideo(`{"kind":"video_forward","bvid":"BV1234567891"}`, nil, refs)
	if v == nil || v.BVID != "BV1234567891" {
		t.Fatal(v)
	}
	v, _ = selectedVideo(`{"kind":"video_forward","bvid":"BV1234567892"}`, nil, refs)
	if v == nil || v.BVID != "" {
		t.Fatal("unknown id substituted", v)
	}
}

func TestVideoCacheCommentReportsAndRefresh(t *testing.T) {
	ref := VideoRef{BVID: "BV1234567890"}
	for _, status := range []string{"failed", "timeout", "blocked", "ok", "absent"} {
		first := InspectEvidence{Reports: []StageReport{{Stage: "comments", Status: status}}}
		c := videoCache{inspector: feedInspector{first}, entries: map[VideoRef]*videoEntry{}}
		_, _ = c.InspectVideo(t.Context(), ref)
		c.inspector = feedInspector{InspectEvidence{OfficialSummary: "retry"}}
		got, err := c.InspectVideo(t.Context(), ref)
		if err != nil || (got.OfficialSummary == "retry") != (status != "ok" && status != "absent") {
			t.Fatal(status, got, err)
		}
		c.inspector = feedInspector{InspectEvidence{TopComments: []Comment{{Pictures: []string{"fresh"}}}}}
		got, err = c.InspectVideoFresh(t.Context(), ref)
		if err != nil || strings.Join(CommentImages(got), ",") != "fresh" {
			t.Fatal(status, got, err)
		}
	}
}
