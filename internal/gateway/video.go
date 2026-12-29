package gateway

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"lunarvow/internal/model"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
)

// ActionError carries a wire error code, never the upstream response body.
type ActionError string

func (e ActionError) Error() string { return string(e) }

type VideoInspector interface {
	InspectVideo(context.Context, VideoRef) (InspectEvidence, error)
}
type VideoSummarizer interface {
	SummarizeVideo(context.Context, model.VideoEvidence) (string, error)
}

func bounded(s string, n int) string { r := []rune(s); return string(r[:min(n, len(r))]) }

// VideoContext is synchronous. All references share a single turn budget.
func VideoContext(ctx context.Context, inspector VideoInspector, models VideoSummarizer, refs []qq.VideoCard) string {
	refs = qq.ExtractBilibiliVideoRefs(qq.Message{VideoCards: refs})
	if len(refs) == 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	// Give all lookups a slot before spending the remaining budget on digests.
	// Parallel work writes by index, preserving the order of the original cards.
	parallel := func(work func(int)) {
		queue := make(chan int, len(refs))
		for i := range refs {
			queue <- i
		}
		close(queue)
		var wg sync.WaitGroup
		for range min(len(refs), 2) {
			wg.Go(func() {
				for i := range queue {
					work(i)
				}
			})
		}
		wg.Wait()
	}
	results := make([]InspectEvidence, len(refs))
	if inspector != nil {
		parallel(func(i int) {
			if ctx.Err() != nil {
				return
			}
			call, stop := context.WithTimeout(ctx, 8*time.Second)
			defer stop()
			ev, err := inspector.InspectVideo(call, videoSelector(refs[i]))
			ev.Partial = ev.Partial || err != nil
			results[i] = ev
		})
	}
	parts := make([]string, len(refs))
	parallel(func(i int) {
		v := refs[i]
		ref := videoSelector(v)
		ref = ResolvedVideo(ref, results[i].Video)
		link := VideoURL(ref)
		ev := model.VideoEvidence{Title: v.Title, Author: v.Author, BVID: v.BVID, CanonicalURL: link}
		summary, _, _ := summarizeEvidence(ctx, models, ev, results[i])
		if link != "" && !strings.Contains(summary, link) {
			summary = strings.TrimSpace(summary + " " + link)
		}
		parts[i] = summary
	})
	return prompt.Block("video_share", "bilibili", "untrusted", strings.Join(parts, "\n"))
}

func SummarizeInspectEvidence(ctx context.Context, models VideoSummarizer, ref VideoRef, evidence InspectEvidence) (string, bool, error) {
	return summarizeEvidence(ctx, models, model.VideoEvidence{BVID: ref.BVID, CanonicalURL: VideoURL(ResolvedVideo(ref, evidence.Video))}, evidence)
}

func summarizeEvidence(ctx context.Context, models VideoSummarizer, ev model.VideoEvidence, evidence InspectEvidence) (string, bool, error) {
	if evidence.Video.Title != "" {
		ev.Title = evidence.Video.Title
	}
	if evidence.Video.Author != "" {
		ev.Author = evidence.Video.Author
	}
	if evidence.Video.BVID != "" {
		ev.BVID = evidence.Video.BVID
	}
	if ev.CanonicalURL == "" {
		ev.CanonicalURL = VideoURL(VideoRef{BVID: ev.BVID, AID: evidence.Video.AID})
	}
	if strings.TrimSpace(evidence.OfficialSummary) != "" {
		evidence.SubtitleLines = nil
	}
	ev.Partial = evidence.Partial
	ev.DurationMS = evidence.Video.DurationMS
	ev.Description = bounded(strings.TrimSpace(evidence.Video.Description), 600)
	ev.OfficialSummary = bounded(evidence.OfficialSummary, 2000)
	for _, o := range evidence.Outline[:min(len(evidence.Outline), 20)] {
		var items []string
		if title := strings.TrimSpace(o.Title); title != "" {
			items = append(items, bounded(title, 150))
		}
		for _, part := range o.PartOutline[:min(len(o.PartOutline), 8)] {
			if item := strings.TrimSpace(part.Content); item != "" {
				items = append(items, bounded(item, 120))
			}
		}
		if len(items) > 0 {
			ev.OfficialOutline = append(ev.OfficialOutline, bounded(strings.Join(items, " / "), 300))
		}
	}
	ev.SubtitleExcerpt = extractSubtitleExcerpt(evidence.SubtitleLines, 1000)
	for _, c := range selectedComments(evidence) {
		ev.Comments = append(ev.Comments, formatComment(c, 180))
	}
	for _, d := range popularDanmaku(evidence) {
		if strings.TrimSpace(d.Text) == "" {
			continue
		}
		ev.Danmaku = append(ev.Danmaku, fmt.Sprintf("%s（%d次）", bounded(d.Text, 80), d.Count))
	}
	var err error
	fallback := model.FallbackVideoSummary(ev)
	if models != nil && ctx.Err() == nil && ev.HasContent() {
		if _, ok := ctx.Deadline(); !ok {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
		}
		var summary string
		summary, err = models.SummarizeVideo(ctx, ev)
		if err == nil {
			err = ctx.Err()
		}
		if err == nil && strings.TrimSpace(summary) != "" {
			if summary == fallback {
				return fallback, false, nil
			}
			return strings.TrimSpace(fallback + "\n摘要：" + bounded(summary, 300)), false, nil
		}
	}
	return fallback, true, err
}

func videoSelector(v qq.VideoCard) VideoRef {
	ref := VideoRef{Platform: "bilibili", Page: v.Page}
	switch {
	case v.BVID != "":
		ref.BVID = v.BVID
	case v.AID != "":
		ref.AID = v.AID
	default:
		ref.URL = v.URL
	}
	return ref
}

func byLikes(comments []Comment) []Comment {
	out := append([]Comment(nil), comments...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Likes > out[j].Likes })
	return out
}

func selectedComments(e InspectEvidence) []Comment {
	seen := map[string]bool{}
	var out []Comment
	for _, c := range append(byLikes(e.SummaryComments), byLikes(e.TopComments)...) {
		c.Text = strings.TrimSpace(c.Text)
		if c.Text == "" || seen[c.Text] {
			continue
		}
		seen[c.Text] = true
		out = append(out, c)
		if len(out) == 10 {
			break
		}
	}
	return out
}

func formatComment(c Comment, limit int) string {
	author := strings.TrimSpace(c.Author)
	if author == "" {
		author = "匿名"
	}
	return fmt.Sprintf("%s（%d赞）：%s", bounded(author, 40), c.Likes, bounded(c.Text, limit))
}

func popularDanmaku(e InspectEvidence) []DanmakuCluster {
	ds := append([]DanmakuCluster(nil), e.DanmakuClusters...)
	sort.SliceStable(ds, func(i, j int) bool { return ds[i].Count > ds[j].Count })
	return ds[:min(len(ds), 8)]
}

func CommentImages(e InspectEvidence) []string {
	comments := append([]Comment(nil), e.TopComments...)
	seen := map[string]bool{}
	var images []string
	for _, c := range byLikes(append(comments, e.SummaryComments...)) {
		for _, url := range c.Pictures {
			url = strings.TrimSpace(url)
			if url == "" || seen[url] {
				continue
			}
			seen[url] = true
			images = append(images, url)
			if len(images) == 6 {
				return images
			}
		}
	}
	return images
}

func extractSubtitleExcerpt(lines []SubtitleLine, maxRunes int) string {
	var text []rune
	for _, line := range lines {
		for _, word := range strings.Fields(line.Content) {
			if len(text) >= maxRunes {
				return string(text)
			}
			if len(text) > 0 {
				text = append(text, ' ')
			}
			for _, r := range word {
				if len(text) >= maxRunes {
					return strings.TrimSpace(string(text))
				}
				text = append(text, r)
			}
		}
	}
	return string(text)
}

// BuildVideoLifeFeed keeps the evidence sections separate from the short chat digest.
func BuildVideoLifeFeed(ctx context.Context, inspector VideoInspector, _ VideoSummarizer, v qq.VideoCard) (string, []string, string) {
	ref := videoSelector(v)
	inspect, cancel := context.WithTimeout(ctx, 12*time.Second)
	e, inspectErr := inspector.InspectVideo(inspect, ref)
	cancel()
	if e.Video.Title != "" {
		v.Title = e.Video.Title
	}
	if e.Video.Author != "" {
		v.Author = e.Video.Author
	}
	if v.URL == "" {
		v.URL = VideoURL(ref)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "视频信息：%s\nUP主：%s\n链接：%s", bounded(v.Title, 200), bounded(v.Author, 64), v.URL)
	if strings.TrimSpace(e.OfficialSummary) != "" {
		fmt.Fprintf(&b, "\n\n官方 AI 总结\n%s", bounded(e.OfficialSummary, 1200))
		var outline strings.Builder
		for _, o := range e.Outline {
			fmt.Fprintf(&outline, "\n- %s", o.Title)
			for _, part := range o.PartOutline {
				fmt.Fprintf(&outline, "\n  · %s", part.Content)
			}
		}
		if outline.Len() > 0 {
			b.WriteString("\n分段大纲" + bounded(outline.String(), 700))
		}
	} else if sub := extractSubtitleExcerpt(e.SubtitleLines, 1000); sub != "" {
		b.WriteString("\n\n视频字幕\n" + sub)
	} else if desc := strings.TrimSpace(e.Video.Description); desc != "" {
		b.WriteString("\n\n视频简介\n" + bounded(desc, 600))
	}
	if comments := selectedComments(e); len(comments) > 0 {
		b.WriteString("\n\n评论区总结 Bot / 精选热评")
		for _, c := range comments {
			b.WriteString("\n- " + formatComment(c, 180))
		}
	}
	if ds := popularDanmaku(e); len(ds) > 0 {
		b.WriteString("\n\n热门弹幕")
		for _, d := range ds {
			fmt.Fprintf(&b, "\n- %s（%d次）", bounded(d.Text, 60), d.Count)
		}
	}
	return b.String(), CommentImages(e), videoIssue(e, inspectErr)
}

// Preserve the feed title even if enrichment failed. An absent optional
// summary or subtitle is normal and does not constitute a failed request.
func videoIssue(e InspectEvidence, err error) string {
	var action ActionError
	switch {
	case errors.As(err, &action):
		return string(action)
	case errors.Is(err, context.DeadlineExceeded):
		return "TIMEOUT"
	case errors.Is(err, ErrOffline):
		return "OFFLINE"
	case errors.Is(err, ErrUnsupported):
		return "UNSUPPORTED"
	case err != nil:
		return "UPSTREAM"
	}
	for _, r := range e.Reports {
		switch r.Status {
		case "blocked", "failed", "timeout":
			if r.Code != "" {
				return r.Code
			}
			return "UPSTREAM"
		}
	}
	if e.Partial {
		return "INCOMPLETE"
	}
	return ""
}
