package scheduler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"lunarvow/internal/calendar"
	"lunarvow/internal/gateway"
	"lunarvow/internal/store"
)

func TestNextGatewayBrowse(t *testing.T) {
	for _, tc := range []struct{ start, end, interval, runs, hour, day, want, minute int }{
		{9, 23, 60, 0, 22, 2, 9, 0}, {9, 23, 0, 4, 9, 1, 12, 30}, {0, 24, 0, 3, 18, 2, 2, 0}, {22, 2, 0, 4, 23, 2, 0, 0}, {22, 2, 60, 0, 1, 1, 22, 0}, {22, 2, 0, 2, 22, 2, 0, 0},
	} {
		c := store.GatewayPlatformSettings{WindowStartHour: tc.start, WindowEndHour: tc.end, BrowseRunsPerDay: tc.runs, BrowseIntervalMinutes: tc.interval}
		now := time.Date(2026, 1, 1, tc.hour, 0, 0, 0, calendar.Beijing)
		want := time.Date(2026, 1, tc.day, tc.want, tc.minute, 0, 0, calendar.Beijing)
		if got := nextGatewayBrowse(now.UTC(), c); !got.Equal(want) {
			t.Fatal(tc, got, want)
		}
	}
}

type browseSession struct {
	gateway.PlatformSession
	denied bool
}
type browseFake struct {
	p                          store.GatewayPlatform
	offline, denied, duplicate bool
	feeds                      []store.LifeFeed
	next                       time.Time
	status                     string
	calls, wakes               int
}

func (f *browseFake) Session(string) gateway.PlatformSession {
	if f.offline {
		return nil
	}
	return &browseSession{denied: f.denied}
}
func (f *browseSession) HasCapability(c string) bool { return !f.denied && c == "content.browse" }
func (f *browseFake) ListDueGatewayBrowses(context.Context) ([]store.GatewayPlatform, error) {
	return []store.GatewayPlatform{f.p}, nil
}
func (f *browseFake) GetGatewayPlatformByID(context.Context, string) (store.GatewayPlatform, error) {
	return f.p, nil
}
func (f *browseFake) RecordGatewayBrowseRun(_ context.Context, _ string, status string, next time.Time) error {
	f.next, f.status = next, status
	return nil
}
func (f *browseFake) EnqueueGatewayLifeFeed(_ context.Context, id string, feed store.LifeFeed) (int64, bool, error) {
	if id != "bot" {
		panic("wrong consumer")
	}
	f.feeds = append(f.feeds, feed)
	return 1, f.duplicate, nil
}
func (f *browseFake) BrowseFeed(ctx context.Context, id string, q gateway.BrowseRequest) (gateway.BrowseResult, error) {
	if _, ok := ctx.Deadline(); !ok || id != "producer" || q.Limit != 2 || string(q.Options) != "{}" {
		panic("wrong browse request")
	}
	f.calls++
	return gateway.BrowseResult{Items: []gateway.BrowseItem{{ExternalID: "one", Title: "title", Kind: "post", URL: "https://example.com", Author: "friend", PublishedAt: time.Now(), Text: strings.Repeat("文", 6000), Tags: []string{"tag"}, Metrics: map[string]int64{"views": 3}}, {ExternalID: "two", Kind: "video", URL: "https://www.bilibili.com/video/av42"}}}, nil
}
func browseRunner(platform string) (*GatewayBrowseRunner, *browseFake) {
	f := &browseFake{p: store.GatewayPlatform{Platform: platform, Enabled: true, SourceID: "producer", AccountID: "acct", Settings: store.GatewayPlatformSettings{BrowseEnabled: true, BrowseIntervalMinutes: 30, WindowStartHour: 9, WindowEndHour: 23, BrowseItemsPerRun: 2, BrowseOptions: json.RawMessage("{}")}}}
	return &GatewayBrowseRunner{Hub: f, Store: f, LifeFeedSourceID: "bot", WakeLifeFeed: func() { f.wakes++ }}, f
}
func TestGatewayFeed(t *testing.T) {
	for _, name := range []string{"douyin", "tieba"} {
		r, f := browseRunner(name)
		now := time.Date(2026, 1, 1, 10, 0, 0, 0, calendar.Beijing)
		out, err := r.run(t.Context(), f.p, now, false)
		if err != nil || out.Added != 2 || out.Fetched != 2 || f.wakes != 1 || f.status != "ok" || !f.next.Equal(now.Add(30*time.Minute)) {
			t.Fatal(out, err)
		}
		a := f.feeds[0]
		if a.SourceID != "bot" || a.Origin != "gateway" || a.PluginID != nil || a.Images != nil || a.IdempotencyKey != "gateway:"+name+":one" || a.Kind != "article" || f.feeds[1].Kind != "video" || a.OccurredAt == nil || len(a.Text) > 16384 || !utf8.ValidString(a.Text) {
			t.Fatal("wrong feed")
		}
		var meta map[string]any
		if json.Unmarshal(a.Meta, &meta) != nil || meta["gateway_source_id"] != "producer" || meta["platform"] != name || meta["author"] != "friend" || meta["account_id"] != "acct" || meta["metrics"].(map[string]any)["views"] != float64(3) || meta["tags"].([]any)[0] != "tag" {
			t.Fatal(meta)
		}
		f.duplicate = true
		out, err = r.run(t.Context(), f.p, now, false)
		if err != nil || out.Added != 0 || f.wakes != 1 {
			t.Fatal(out, err)
		}
	}
}
func TestGatewayBrowseSkipsAndManual(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, calendar.Beijing)
	for _, status := range []string{"skipped_offline", "skipped_ungranted", "skipped_circuit", "outside_window"} {
		r, f := browseRunner("tieba")
		switch status {
		case "skipped_offline":
			f.offline = true
		case "skipped_ungranted":
			f.denied = true
		case "skipped_circuit":
			f.p.HealthJSON = json.RawMessage(`{"circuits":[{"bucket":"content.browse","state":"open"}]}`)
		case "outside_window":
			f.p.Settings.WindowStartHour = 22
			f.p.Settings.WindowEndHour = 2
		}
		out, err := r.run(t.Context(), f.p, now, false)
		if err != nil || out.Status != status || f.status != status || !f.next.After(now) || f.calls != 0 || f.wakes != 0 || status == "outside_window" && f.next.Hour() != 22 {
			t.Fatal(status, out, err, f.next)
		}
	}
	r, f := browseRunner("douyin")
	f.p.Settings.WindowStartHour = (time.Now().In(calendar.Beijing).Hour() + 2) % 24
	f.p.Settings.WindowEndHour = f.p.Settings.WindowStartHour + 1
	future := now.AddDate(20, 0, 0)
	f.p.Settings.NextBrowseAt = &future
	out, err := r.BrowseNow(t.Context(), "id")
	if err != nil || out.Added != 2 || out.Status != "ok" {
		t.Fatal(out, err)
	}
	f.offline = true
	if out, err = r.BrowseNow(t.Context(), "id"); err != nil || out.Status != "skipped_offline" || f.calls != 1 {
		t.Fatal(out, err)
	}
}

func (f *browseFake) InspectVideo(ctx context.Context, v gateway.VideoRef) (gateway.InspectEvidence, error) {
	if v.AID != "42" {
		panic("wrong selector")
	}
	return gateway.InspectEvidence{Video: gateway.VideoMetadata{PicURL: "//cdn.example/image"}, OfficialSummary: "story", TopComments: []gateway.Comment{{Text: "hot", Likes: 42, Pictures: []string{"pic"}}}, DanmakuClusters: []gateway.DanmakuCluster{{Text: "wow", Count: 8}}}, nil
}
func TestGatewayVideoCommentImages(t *testing.T) {
	r, f := browseRunner("bilibili")
	r.Inspector = f
	if _, err := r.BrowseNow(t.Context(), "id"); err != nil {
		t.Fatal(err)
	}
	video := f.feeds[1]
	var meta struct {
		Pic      string               `json:"pic_url"`
		Comments []gateway.HotComment `json:"hot_comments"`
	}
	if json.Unmarshal(video.Meta, &meta) != nil || meta.Pic != "https://cdn.example/image" || len(meta.Comments) != 1 || meta.Comments[0].Likes != 42 || meta.Comments[0].Text != "hot" {
		t.Fatal(string(video.Meta))
	}

	if len(video.Images) != 1 || video.Images[0] != "pic" || !strings.Contains(video.Text, "wow") || !strings.Contains(video.Text, "story") || !strings.Contains(video.Text, "hot") {
		t.Fatal(video)
	}
}

func (f *browseFake) SeenVideos(context.Context, string, []string, []string) (map[string]bool, error) {
	return map[string]bool{}, nil
}

type videoBrowseFixture struct {
	*browseFake
	inspected  []string
	candidates string
}

type nativeBrowseSession struct{ gateway.PlatformSession }

func (f *videoBrowseFixture) Session(string) gateway.PlatformSession { return nativeBrowseSession{} }
func (nativeBrowseSession) HasCapability(c string) bool              { return c == "video.popular" }
func (f *videoBrowseFixture) BrowseFeed(context.Context, string, gateway.BrowseRequest) (gateway.BrowseResult, error) {
	var result gateway.BrowseResult
	for _, id := range []string{"BV1234567890", "BV1234567891", "BV1234567892", "BV1234567893"} {
		result.Items = append(result.Items, gateway.BrowseItem{ExternalID: id, Kind: "video", Title: "精选", AID: "42", URL: "https://www.bilibili.com/video/" + id})
	}
	return result, nil
}
func (f *videoBrowseFixture) SeenVideos(context.Context, string, []string, []string) (map[string]bool, error) {
	return map[string]bool{"BV1234567890": true}, nil
}
func (f *videoBrowseFixture) SelectBilibiliVideos(_ context.Context, raw string) ([]string, error) {
	f.candidates = raw
	return []string{"BV1234567892", "BV1234567892", "BV1234567893", "BV1234567891"}, nil
}
func (f *videoBrowseFixture) InspectVideo(_ context.Context, v gateway.VideoRef) (gateway.InspectEvidence, error) {
	f.inspected = append(f.inspected, v.BVID)
	return gateway.InspectEvidence{OfficialSummary: "摘要"}, nil
}
func TestGatewayVideoSelection(t *testing.T) {
	r, base := browseRunner("bilibili")
	f := &videoBrowseFixture{browseFake: base}
	f.p.Protocol = "bilicat.v1"
	r.Hub, r.Store, r.Selector, r.Inspector = f, f, f, f
	out, err := r.BrowseNow(t.Context(), "id")
	if err != nil || out.Added != 2 || strings.Contains(f.candidates, "BV1234567890") || strings.Join(f.inspected, ",") != "BV1234567892,BV1234567893" || f.wakes != 1 {
		t.Fatal(out, f.inspected, err)
	}
	for i, v := range f.feeds {
		if !v.TriggerEvent || v.VideoBVID != f.inspected[i] || v.VideoAID != "42" || v.Images != nil || !strings.Contains(v.Text, "摘要") {
			t.Fatal(v)
		}
	}
}

type failedInspector struct{}

func (failedInspector) InspectVideo(context.Context, gateway.VideoRef) (gateway.InspectEvidence, error) {
	return gateway.InspectEvidence{}, gateway.ActionError("RISK")
}
func TestBrowsePartialVideo(t *testing.T) {
	r, f := browseRunner("bilibili")
	r.Inspector = failedInspector{}
	out, err := r.BrowseNow(t.Context(), "id")
	if err != nil || out.Status != "partial" || out.Reason != "RISK" || f.status != "partial:RISK" || out.Added != 2 {
		t.Fatal(out, f.status, err)
	}
}
func TestBrowseCircuitIsolation(t *testing.T) {
	raw := json.RawMessage(`{"circuits":[{"bucket":"video.recommend","state":"open"},{"bucket":"video.view","state":"open"}]}`)
	if browseBlocked(raw, time.Now(), "video.popular") || !browseBlocked(raw, time.Now(), "video.recommend") {
		t.Fatal("wrong feed blocked")
	}
}
