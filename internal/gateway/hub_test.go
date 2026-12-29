package gateway

import (
	"context"
	"slices"
	"testing"
	"time"
)

type fakeSession struct {
	PlatformSession
	installation string
	closed       bool
}

func (f *fakeSession) SourceID() string            { return "source" }
func (f *fakeSession) StoreID() string             { return f.installation }
func (f *fakeSession) Platform() string            { return "bilibili" }
func (f *fakeSession) HasCapability(c string) bool { return c == "content.inspect" }
func (f *fakeSession) Close(string) error          { f.closed = true; return nil }
func (f *fakeSession) InspectVideo(ctx context.Context, r VideoRef, d time.Duration) (InspectEvidence, error) {
	return InspectEvidence{Video: VideoMetadata{DurationMS: d.Milliseconds(), Description: "简介"}}, ctx.Err()
}

type shareSession struct {
	dmFixture
	err error
}

func (s *shareSession) InspectVideo(ctx context.Context, ref VideoRef, timeout time.Duration) (InspectEvidence, error) {
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 3*time.Second || timeout > 3*time.Second || ref.AID != "123" {
		s.t.Fatal(deadline, timeout, ref)
	}
	return InspectEvidence{Video: VideoMetadata{Title: "标题", BVID: "BV1234567890"}}, s.err
}

func TestShareTextFallback(t *testing.T) {
	h := NewHub(nil)
	s := &shareSession{dmFixture: dmFixture{t: t}}
	if h.Reserve(s) != nil || !h.Activate(s) {
		t.Fatal("activation")
	}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, "【标题】 https://www.bilibili.com/video/BV1234567890\n推荐"},
		{context.DeadlineExceeded, "https://www.bilibili.com/video/av123\n推荐"},
	} {
		s.err = tc.err
		_, err := h.SendDM(t.Context(), "source", OutboundRequest{MediaRef: &VideoRef{AID: "123"}, Text: " 推荐 "})
		if err != nil || s.sent.MediaRef != nil || s.sent.Text != tc.want {
			t.Fatal(err, s.sent)
		}
	}
}

func TestRegistry(t *testing.T) {
	if got := IntersectCapabilities([]string{"video.inspect", "admin.reset", "video.inspect"}, []string{"video.inspect", "dm.text"}); !slices.Equal(got, []string{"video.inspect"}) {
		t.Fatal(got)
	}
	h := NewHub(nil)
	s := &fakeSession{installation: "one"}
	if h.Reserve(s) != nil || h.OnlineStatus("source") || !h.Activate(s) {
		t.Fatal("activation")
	}
	if h.Reserve(&fakeSession{installation: "two"}) != ErrConflict {
		t.Fatal("conflict")
	}
	next := &fakeSession{installation: "one"}
	if h.Reserve(next) != nil || !s.closed || h.Release(s) || !h.Activate(next) {
		t.Fatal("replacement")
	}
	for _, d := range []time.Duration{15 * time.Second, time.Second} {
		ctx, cancel := context.WithTimeout(t.Context(), d)
		v, err := h.InspectVideo(ctx, VideoRef{})
		cancel()
		if err != nil || v.Video.DurationMS < min(d, 12*time.Second).Milliseconds()-500 || v.Video.DurationMS > min(d, 12*time.Second).Milliseconds() {
			t.Fatal(v, err)
		}
	}
	h.Disconnect("source", "test")
	if !next.closed || h.OnlineStatus("source") {
		t.Fatal("disconnect")
	}
}

func TestAlertTransition(t *testing.T) {
	h := NewHub(nil)
	n := 0
	h.OnAlert = func(PlatformAlert) { n++ }
	for _, state := range []string{"open", "open", "closed", "open"} {
		h.Alert(PlatformAlert{Scope: "auth", Current: state})
	}
	if n != 3 {
		t.Fatal(n)
	}
}
