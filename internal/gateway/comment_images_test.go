package gateway

import (
	"context"
	"fmt"
	"lunarvow/internal/worker/sticker"
	"testing"
	"time"
)

type commentInspector struct{}

func (commentInspector) InspectVideo(context.Context, VideoRef) (InspectEvidence, error) {
	return InspectEvidence{Video: VideoMetadata{BVID: "BV1"}, TopComments: []Comment{{Pictures: []string{"pic"}}}}, nil
}

func TestCommentImageInspectionHook(t *testing.T) {
	c := NewCommentImageCollector(nil)
	v := videoCache{comments: c, inspector: commentInspector{}, entries: map[VideoRef]*videoEntry{}}
	for _, platform := range []string{"tieba", "bilibili"} {
		if _, err := v.InspectVideo(t.Context(), VideoRef{Platform: platform, BVID: "BV1"}); err != nil {
			t.Fatal(err)
		}
		if (len(c.queue) == 1) != (platform == "bilibili") {
			t.Fatal(platform, len(c.queue))
		}
	}
}

func TestCommentImageQueue(t *testing.T) {
	c := NewCommentImageCollector(nil)
	v := videoCache{comments: c, inspector: &countInspections{}, entries: map[VideoRef]*videoEntry{}}
	if _, err := v.InspectVideo(t.Context(), VideoRef{AID: "42"}); err != nil || len(c.queue) != 0 {
		t.Fatal(err, "metadata must not enqueue")
	}
	comments := []Comment{{Likes: 1, Pictures: []string{"last"}}, {Likes: 9, Pictures: []string{"a", "b", "a"}}, {Likes: 5, Pictures: []string{"b", "c"}}}
	for range 2 {
		c.Submit("BV1", comments)
	}
	if len(c.queue) != 3 {
		t.Fatal(len(c.queue))
	}
	for _, want := range []string{"a", "b", "c"} {
		if got := <-c.queue; got.url != want {
			t.Fatal(got)
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 100 {
			c.Submit("BV1", []Comment{{Pictures: []string{fmt.Sprint(i)}}})
		}
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("blocked")
	}
	if len(c.queue) != cap(c.queue) {
		t.Fatal(len(c.queue))
	}
}

func TestCommentImageWorker(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	c := NewCommentImageCollector(func(ctx context.Context, raw []byte, source string) error {
		if string(raw) != "fixture" || source != "https://www.bilibili.com/video/BV1" {
			t.Error(source)
		}
		cancel()
		return nil
	})
	c.fetch = func(ctx context.Context, url, referer string, limit int64) ([]byte, error) {
		if _, ok := ctx.Deadline(); !ok || limit != sticker.MaxBytes || url != "pic" {
			t.Error(url, limit)
		}
		return []byte("fixture"), nil
	}
	go func() { defer close(done); c.Run(ctx) }()
	c.Submit("BV1", []Comment{{Pictures: []string{"pic"}}})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker timeout")
	}
}
