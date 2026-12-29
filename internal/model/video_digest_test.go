package model

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type videoLedger struct {
	independentCriticLedger
	call Call
}

func (l *videoLedger) StartCall(_ context.Context, c Call) (int64, error) { l.call = c; return 1, nil }

func TestGatewayDMUsesEventWithoutQQStyle(t *testing.T) {
	l := &videoLedger{}
	g := New(l, rsiAdapter(func(context.Context, Target, []Message, int) (Result, error) { return Result{Text: "你好"}, nil }), Uniform(Target{Provider: "fixture", Model: "test"}), map[string]bool{"fixture": true})
	g.Styles = styleSourceFunc(func(context.Context) (Style, error) { t.Fatal("read QQ style"); return Style{}, nil })
	input := []Message{{Context: &ChatContext{EventKind: "gateway_dm", EventID: "event"}}, {Role: "user", Text: "你好"}}
	_, err := g.Chat(t.Context(), "event", input, func(context.Context) bool { return true })
	if err != nil || l.call.TurnID != "" || l.call.EventID != "event" || l.call.Role != "chat" {
		t.Fatal(err, l.call)
	}
}

func TestVideoDigestTargetAndBudget(t *testing.T) {
	for _, name := range []string{"digest", "summary"} {
		l := &videoLedger{}
		b := Uniform(Target{Provider: "fixture", Model: "summary"})
		b["digest"] = Target{Provider: "fixture", Model: "digest"}
		if name == "summary" {
			delete(b, "digest")
		}
		g := New(l, rsiAdapter(func(ctx context.Context, target Target, in []Message, _ int) (Result, error) {
			d, ok := ctx.Deadline()
			if !ok || time.Until(d) < 15*time.Second || time.Until(d) > 20*time.Second || target.Model != name {
				t.Error(target, d)
			}
			for _, m := range in {
				if len(m.Images) > 0 || m.ImageData != "" {
					t.Error("unexpected image")
				}
			}
			return Result{Text: "  视频摘要  "}, nil
		}), b, map[string]bool{"fixture": true})
		got, e := g.SummarizeVideo(t.Context(), VideoEvidence{Title: "例子", Description: "内容简介"})
		if e != nil || got != "视频摘要" || l.call.Role != "digest" || l.call.Operation != "video.summarize" || l.call.Purpose != "memory" {
			t.Fatal(got, e, l.call)
		}
	}
}

func TestVideoBudgetIncludesQueue(t *testing.T) {
	g, err := NewWithOptions(&videoLedger{}, nil, Uniform(Target{Provider: "mock", Model: "mock"}), nil, Options{RoleConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	ev := VideoEvidence{Title: "  标题 ", Author: "作者", OfficialSummary: "官方\n摘要"}
	if s, e := g.SummarizeVideo(t.Context(), ev); e != nil || s != "标题：标题 UP主：作者 官方摘要：官方 摘要" {
		t.Fatal(s, e)
	}
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	go g.SubmitDigest(t.Context(), func(context.Context) (string, error) { close(started); <-release; return "", nil })
	<-started
	for _, timeout := range []time.Duration{30 * time.Millisecond, 6 * time.Second} {
		ctx, cancel := context.WithTimeout(t.Context(), timeout)
		start := time.Now()
		s, e := g.SummarizeVideo(ctx, ev)
		cancel()
		if !errors.Is(e, context.DeadlineExceeded) || s != "" || time.Since(start) > timeout+500*time.Millisecond || time.Since(start) < timeout {
			t.Fatal(s, e, time.Since(start))
		}
	}
	if strings.Contains(FallbackVideoSummary(ev), "\n") {
		t.Fatal("unclean fallback")
	}
}

func TestVideoSelectionAndLifeFeedTextOnly(t *testing.T) {
	l := &videoLedger{}
	calls := 0
	g := New(l, rsiAdapter(func(ctx context.Context, target Target, in []Message, budget int) (Result, error) {
		calls++
		if l.call.Operation == "video.select" {
			if budget != 1024 {
				t.Error(budget)
			}
			if d, ok := ctx.Deadline(); !ok || time.Until(d) < 15*time.Second || time.Until(d) > 20*time.Second {
				t.Error("selection deadline", d)
			}
		}
		if l.call.Role != "digest" {
			t.Errorf("unexpected role %s", l.call.Role)
		}
		for _, m := range in {
			if len(m.Images) != 0 || m.ImageData != "" {
				t.Error("unexpected image")
			}
		}
		return Result{Text: `{"selected":["BV1xx411c7mD"]}`}, nil
	}), Uniform(Target{Provider: "fixture", Model: "test"}), map[string]bool{"fixture": true})
	ids, err := g.SelectBilibiliVideos(t.Context(), `[{"bvid":"BV1xx411c7mD"}]`)
	if err != nil || len(ids) != 1 || ids[0] != "BV1xx411c7mD" {
		t.Fatal(ids, err)
	}
	_, err = g.SummarizeLifeFeed(t.Context(), `{"kind":"video","title":"demo"}`, []string{"cover"})
	if err != nil || calls != 2 {
		t.Fatal(calls, err)
	}
}

func TestFallbackVideoIncludesAttributedEvidence(t *testing.T) {
	ev := VideoEvidence{Title: "标题", Author: "作者", SubtitleExcerpt: "字幕", Comments: []string{"热评"}, Danmaku: []string{"弹幕"}}
	if got := FallbackVideoSummary(ev); got != "标题：标题 UP主：作者 字幕：字幕 评论：热评 弹幕：弹幕" {
		t.Fatal(got)
	}
}

func TestVideoJSONWrappers(t *testing.T) {
	wrap := func(body string) string { return "<think>分析</think>\n```json\n" + body + "\n```" }
	action := wrap(`{"kind":"video_forward","bvid":"BV1234567890"}`)
	if intent, ok := ParseVideoIntent(action); !ok || intent.BVID != "BV1234567890" || VideoShareIntent("示例："+action) {
		t.Fatal(intent)
	}
	if ids, err := videoSelection(wrap("[]")); err != nil || len(ids) != 0 {
		t.Fatal(ids, err)
	}
	if ids, err := videoSelection(wrap(`{"selected":["BV1234567890"]}`)); err != nil || len(ids) != 1 || ids[0] != "BV1234567890" {
		t.Fatal(ids, err)
	}
}
