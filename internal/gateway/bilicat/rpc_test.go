package bilicat

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"lunarvow/internal/gateway"
	"lunarvow/internal/gateway/bilicat/internal/v1"
)

func (c *client) request() request {
	c.Helper()
	b, err := json.Marshal(c.read())
	if err != nil {
		c.Fatal(err)
	}
	var f struct{ Data request }
	if err = json.Unmarshal(b, &f); err != nil || f.Data.TimeoutMS <= 0 || f.Data.TimeoutMS > 12000 || f.Data.Echo == "" {
		c.Fatal(f, err)
	}
	return f.Data
}

func TestVideoRPC(t *testing.T) {
	for _, note := range []string{"", " 推荐一下！ "} {
		t.Run(note, func(t *testing.T) { testVideoRPC(t, note) })
	}
}

func testVideoRPC(t *testing.T, note string) {
	c := setup(t, "resume")
	c.db.p.GrantedCapabilities = append(c.db.p.GrantedCapabilities, "dm.video")
	c.connect("resume")
	results := make(chan gateway.OutboundResult, 1)
	go func() {
		out, _ := c.hub.SendDM(c.ctx, "source", gateway.OutboundRequest{PeerID: "2", ActionID: other, IdempotencyKey: "card", AllowReplied: true, Text: note, MediaRef: &gateway.VideoRef{AID: "123"}, ReplyTo: gateway.ReplyTarget{MsgKey: "3", Seq: "4", OccurredAt: time.Now()}, ExpiresAt: time.Now().Add(time.Minute)})
		results <- out
	}()
	q := c.request()
	if q.Action != v1.SendDMVideo || q.Key != "card" || q.Params.(map[string]any)["allow_replied"] != true {
		t.Fatal(q)
	}
	if got, ok := q.Params.(map[string]any)["note"]; ok != (note != "") || ok && got != "推荐一下！" {
		t.Fatal(q.Params)
	}
	receipt := v1.Receipt{ActionID: other, PeerID: "2", MsgKey: "5", MsgType: 7, Format: "video_card", Evidence: "platform_ack", ConfirmedAt: utc(time.Now())}
	c.send("action.response", v1.WriteActionResponse{Action: q.Action, Echo: q.Echo, ActionID: other, Outcome: "confirmed", Status: "ok", Result: receipt})
	if out := <-results; out.Outcome != "confirmed" || out.DeliveryReceipt() == nil || out.DeliveryReceipt().MsgType != 7 || out.DeliveryReceipt().Format != "video_card" {
		t.Fatal(out)
	}
}

func TestRPC(t *testing.T) {
	c := setup(t, "resume")
	c.db.p.GrantedCapabilities = append(c.db.p.GrantedCapabilities, "video.comments", "video.danmaku")
	c.connect("resume")
	r := gateway.OutboundRequest{
		PeerID:         "2",
		Text:           "hello",
		ActionID:       other,
		IdempotencyKey: "key",
		ReplyTo: gateway.ReplyTarget{MsgKey: "3",
			Seq:        "4",
			OccurredAt: time.Now()},
		ExpiresAt: time.Now().Add(time.Minute),
	}
	receipt := v1.Receipt{ActionID: other, PeerID: "2", MsgKey: "5", MsgType: 1, Format: "text", Evidence: "platform_ack", ConfirmedAt: utc(time.Now())}
	results := make(chan gateway.OutboundResult, 1)
	send := func() { out, _ := c.hub.SendDM(c.ctx, "source", r); results <- out }
	for _, outcome := range []string{"confirmed", "not_sent", "unknown"} {
		r.AllowReplied = outcome == "confirmed"
		go send()
		q := c.request()
		if q.Action != v1.SendDMText || q.ActionID != other || q.Key != "key" {
			t.Fatal(q)
		}
		allow, present := q.Params.(map[string]any)["allow_replied"]
		if present != r.AllowReplied || present && allow != true {
			t.Fatal(q.Params)
		}
		switch outcome {
		case "confirmed":
			c.send("action.response", v1.WriteActionResponse{Action: q.Action, Echo: q.Echo, ActionID: other, Outcome: outcome, Status: "ok", Result: receipt})
		case "not_sent":
			c.send("action.response", v1.WriteActionFailure{Action: q.Action, Echo: q.Echo, ActionID: other, Outcome: outcome, Status: "failed", Code: "BUSY", Retryable: true, RetryAfterMS: new(int64(1000))})
		case "unknown":
			c.send("action.response", v1.WriteActionUnknown{Action: q.Action, Echo: q.Echo, ActionID: other, Outcome: outcome, Status: "unconfirmed", Code: "UNCONFIRMED"})
		}
		if out := <-results; out.Outcome != outcome || out.Retryable != (outcome == "not_sent") || outcome == "confirmed" && out.PlatformMessageID != "5" {
			t.Fatal(out)
		}
	}
	go func() { out, _ := c.hub.GetDelivery(c.ctx, "source", other, "key"); results <- out }()
	q := c.request()
	if q.Action != v1.GetDelivery {
		t.Fatal(q)
	}
	c.send("action.response", v1.ReadOrAdminResponse[any]{Echo: q.Echo, Action: q.Action, Status: "ok", Result: v1.ConfirmedDelivery{State: "confirmed", Receipt: receipt}})
	if out := <-results; out.Outcome != "confirmed" || out.PlatformMessageID != "5" {
		t.Fatal(out)
	}
	video := make(chan gateway.InspectEvidence, 1)
	go func() { v, _ := c.hub.InspectVideo(c.ctx, gateway.VideoRef{AID: "7"}); video <- v }()
	q = c.request()
	if q.Action != v1.InspectVideo || !reflect.DeepEqual(q.Params.(map[string]any)["include"], []any{"official", "comments", "danmaku"}) {
		t.Fatal(q)
	}
	c.send("action.response", v1.ReadOrAdminResponse[any]{Echo: q.Echo, Action: q.Action, Status: "ok", Result: json.RawMessage(`{"video":{"title":"clip"},"official":{"summary":"story"},"comments":{"items":[{"author":"视频小助理","text":"test","pictures":["pic"]}]},"danmaku":{"items":[{"text":"wow"}]},"stages":[{"stage":"subtitle","status":"timeout"}]}`)})
	if v := <-video; len(v.TopComments) != 1 || v.TopComments[0].Pictures[0] != "pic" || len(v.SummaryComments) != 1 || len(v.DanmakuClusters) != 1 || v.Video.Title != "clip" || v.OfficialSummary != "story" || !v.Partial {
		t.Fatal(v)
	}
	done := make(chan error, 1)
	go func() { done <- c.hub.ResetCircuit(c.ctx, "source", "dm.write", 3) }()
	q = c.request()
	if q.Action != v1.ResetCircuit {
		t.Fatal(q)
	}
	c.send("action.response", v1.ReadOrAdminResponse[any]{Echo: q.Echo, Action: q.Action, Status: "ok", Result: struct{}{}})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := c.hub.BrowseFeed(c.ctx, "source", gateway.BrowseRequest{}); err != gateway.ErrUnsupported {
		t.Fatal(err)
	}
	go send()
	c.request()
	c.conn.CloseNow()
	if out := <-results; out.Outcome != "unknown" || out.Retryable {
		t.Fatal(out)
	}
}

func TestVideoFallbackStages(t *testing.T) {
	for _, status := range []string{"absent", "pending", "failed", "ok"} {
		t.Run(status, func(t *testing.T) {
			c := setup(t, "resume")
			c.db.p.GrantedCapabilities = append(c.db.p.GrantedCapabilities, "video.comments", "video.danmaku")
			c.connect("resume")
			result := make(chan gateway.InspectEvidence, 1)
			go func() { v, _ := c.hub.InspectVideo(c.ctx, gateway.VideoRef{AID: "7"}); result <- v }()
			for i, stages := range [][]any{{"official", "comments", "danmaku"}, {"subtitle"}} {
				q := c.request()
				if !reflect.DeepEqual(q.Params.(map[string]any)["include"], stages) {
					t.Fatal(q)
				}
				raw := `{"video":{"bvid":"BV1xx411c7mD","page":3,"pic":"https://img.example/pic"},"danmaku":{"items":[{"text":"wow"}]},"comments":{"items":[{"text":"hot"}]},"stages":[{"stage":"official","status":"` + status + `"}]}`
				if i == 1 {
					ref := q.Params.(map[string]any)["video"].(map[string]any)
					if ref["bvid"] != "BV1xx411c7mD" || ref["page"] != float64(3) || len(ref) != 2 {
						t.Fatal(ref)
					}
					raw = `{"subtitle":{"lines":[{"content":"story"}]}}`
				}
				c.send("action.response", v1.ReadOrAdminResponse[any]{Echo: q.Echo, Action: q.Action, Status: "ok", Result: json.RawMessage(raw)})
			}
			v := <-result
			if v.Video.PicURL != "https://img.example/pic" || len(v.TopComments) != 1 || len(v.SubtitleLines) != 1 || len(v.DanmakuClusters) != 1 {
				t.Fatal(v)
			}
		})
	}
}

func TestNativeVideoFeeds(t *testing.T) {
	c := setup(t, "resume")
	c.db.p.GrantedCapabilities = append(c.db.p.GrantedCapabilities, "video.popular", "video.recommend")
	c.connect("resume")
	for _, tc := range []struct {
		kind   string
		action v1.Action
		params string
	}{{"popular", v1.ListPopularVideos, `{"limit":20,"page":1}`}, {"recommend", v1.ListRecommendedVideos, `{"limit":12}`}} {
		results := make(chan gateway.BrowseResult, 12)
		for range 12 {
			go func() { v, _ := c.hub.VideoFeed(c.ctx, "source", tc.kind); results <- v }()
		}
		q := c.request()
		raw, _ := json.Marshal(q.Params)
		if q.Action != tc.action || string(raw) != tc.params {
			t.Fatal(q)
		}
		c.send("action.response", v1.ReadOrAdminResponse[any]{Echo: q.Echo, Action: q.Action, Status: "ok", Result: json.RawMessage(`{"items":[{"aid":"123","bvid":"BV1xx411c7mD","title":"demo","views":100,"cover":"ignored"}],"has_more":true}`)})
		for range 12 {
			if v := <-results; len(v.Items) != 1 || v.Items[0].Metrics["views"] != 100 || !v.HasMore {
				t.Fatal(v)
			}
		}
	}
}
