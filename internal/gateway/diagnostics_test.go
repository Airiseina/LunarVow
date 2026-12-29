package gateway

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"lunarvow/internal/model"
)

type presenceStore struct {
	Store
	health string
}

func (p *presenceStore) UpdateGatewayPresence(_ context.Context, id string, online bool, b json.RawMessage) error {
	if id == "source" && online {
		p.health = string(b)
	}
	return context.Canceled
}

type snapshotSession struct{ fakeSession }

func (*snapshotSession) GetHealth(context.Context) (HealthSnapshot, error) {
	return HealthSnapshot{State: "ok"}, nil
}

type probeSession struct {
	snapshotSession
	granted bool
}

func (p *probeSession) HasCapability(c string) bool { return p.granted && c != "content.inspect" }
func (*probeSession) GetHealthRaw(context.Context) (json.RawMessage, error) {
	return json.RawMessage(`{"unknown_writes":2}`), nil
}
func (*probeSession) GetSelfInfo(context.Context) (json.RawMessage, error) {
	return json.RawMessage(`{"uid":1}`), nil
}
func (*probeSession) GetRelation(_ context.Context, id string) (json.RawMessage, error) {
	return json.Marshal(id)
}
func (*probeSession) VerifyDMReplied(_ context.Context, t ReplyTarget) (json.RawMessage, error) {
	return json.Marshal(t.MsgKey)
}
func (*probeSession) GetVideoComments(_ context.Context, a, c string) (json.RawMessage, error) {
	return json.Marshal(a + c)
}
func (*probeSession) GetVideoDanmaku(_ context.Context, a, c string) (json.RawMessage, error) {
	return json.Marshal(a + c)
}

func TestSourceDiagnostics(t *testing.T) {
	db := &presenceStore{}
	h := NewHub(db)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	s := &probeSession{}
	check := func(want error) {
		t.Helper()
		ev, err := h.InspectVideoBySource(ctx, "source", VideoRef{})
		if err != want || want == nil && (ev.Video.DurationMS <= 0 || ev.Video.DurationMS > 1000) {
			t.Fatal(ev, err)
		}
		verify := func(b json.RawMessage, err error) {
			t.Helper()
			if err != want || err == nil && string(b) != `"12"` {
				t.Fatal(string(b), err)
			}
		}
		verify(h.GetRelation(ctx, "source", "12"))
		verify(h.VerifyDMReplied(ctx, "source", ReplyTarget{MsgKey: "12"}))
		verify(h.GetVideoComments(ctx, "source", "1", "2"))
		verify(h.GetVideoDanmaku(ctx, "source", "1", "2"))
	}
	check(ErrOffline)
	for _, fn := range []func(context.Context, string) (json.RawMessage, error){h.GetHealth, h.GetSelfInfo} {
		if _, err := fn(ctx, "source"); err != ErrOffline {
			t.Fatal(err)
		}
	}
	activate := func(session PlatformSession) {
		if h.Reserve(session) != nil || !h.Activate(session) {
			t.Fatal("activate")
		}
	}
	activate(s)
	check(ErrUnsupported)
	s.granted = true
	check(nil)
	if b, err := h.GetSelfInfo(ctx, "source"); err != nil || string(b) != `{"uid":1}` {
		t.Fatal(string(b), err)
	}
	if b, err := h.GetHealth(ctx, "source"); err != nil || string(b) != db.health || db.health != `{"unknown_writes":2}` {
		t.Fatal(db.health, err)
	}
	activate(&snapshotSession{})
	if _, err := h.GetHealth(ctx, "source"); err != nil || !strings.Contains(db.health, `"state":"ok"`) {
		t.Fatal(err, db.health)
	}
	activate(&fakeSession{})
	if _, err := h.InspectVideoBySource(ctx, "source", VideoRef{}); err != nil {
		t.Fatal(err)
	}
	for _, fn := range []func(context.Context, string) (json.RawMessage, error){h.GetHealth, h.GetSelfInfo} {
		if _, err := fn(ctx, "source"); err != ErrUnsupported {
			t.Fatal(err)
		}
	}
}

type summaryStub struct {
	text string
	err  error
}

func (s summaryStub) SummarizeVideo(ctx context.Context, ev model.VideoEvidence) (string, error) {
	if d, ok := ctx.Deadline(); !ok || time.Until(d) < 15*time.Second || time.Until(d) > 20*time.Second || ev.Title != "title" || ev.BVID != "BV" || len(ev.Comments) != 1 || len(ev.Danmaku) != 1 {
		return "", context.Canceled
	}
	return s.text, s.err
}
func TestSummarizeInspectEvidence(t *testing.T) {
	for _, tc := range []struct {
		models   VideoSummarizer
		fallback bool
		err      error
	}{
		{nil, true, nil}, {summaryStub{" ", nil}, true, nil}, {summaryStub{"", context.DeadlineExceeded}, true, context.DeadlineExceeded}, {summaryStub{"digest", nil}, false, nil},
	} {
		summary, fallback, err := SummarizeInspectEvidence(t.Context(), tc.models, VideoRef{BVID: "BV"}, InspectEvidence{Video: VideoMetadata{Title: "title"}, TopComments: []Comment{{Text: "reply"}}, DanmakuClusters: []DanmakuCluster{{Text: "wow", Count: 8}}})
		if err != tc.err || fallback != tc.fallback || !strings.Contains(summary, "title") || !strings.Contains(summary, "reply") || !strings.Contains(summary, "wow") || !fallback && !strings.Contains(summary, "digest") {
			t.Fatal(summary, fallback, err)
		}
	}
}
