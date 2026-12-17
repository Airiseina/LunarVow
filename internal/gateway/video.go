package gateway

import (
	"context"
	"sort"
	"strings"
	"time"

	"lunarvow/internal/model"
	"lunarvow/internal/prompt"
	"lunarvow/internal/qq"
)

type VideoInspector interface {
	InspectVideo(context.Context, VideoRef) (InspectEvidence, error)
}
type VideoSummarizer interface {
	SummarizeVideo(context.Context, model.VideoEvidence) (string, error)
}

func bounded(s string, n int) string { r := []rune(s); return string(r[:min(n, len(r))]) }

// VideoContext is synchronous. All references share a single turn budget.
func VideoContext(ctx context.Context, inspector VideoInspector, models VideoSummarizer, refs []qq.VideoCard) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var parts []string
	for i, v := range refs {
		if v.URL == "" {
			v.URL = VideoURL(VideoRef{AID: v.AID, BVID: v.BVID})
		}
		ev := model.VideoEvidence{Title: v.Title, Author: v.Author, BVID: v.BVID, CanonicalURL: v.URL}
		summary := model.FallbackVideoSummary(ev)
		// Inspect the first share only. Other shares retain their canonical metadata.
		if i == 0 && inspector != nil && ctx.Err() == nil {
			inspect, stop := context.WithTimeout(ctx, 6*time.Second)
			// bilicat.v1 requires exactly one selector, even when a card
			// includes a canonical URL alongside its video ID.
			ref := VideoRef{Platform: "bilibili", Page: v.Page}
			switch {
			case v.BVID != "":
				ref.BVID = v.BVID
			case v.AID != "":
				ref.AID = v.AID
			default:
				ref.URL = v.URL
			}
			evidence, err := inspector.InspectVideo(inspect, ref)
			stop()
			if err == nil || evidence.OfficialSummary != "" || evidence.Video.Title != "" {
				summarizer := models
				if err != nil {
					evidence.Partial = true
					summarizer = nil
				}
				summary, _, _ = summarizeEvidence(ctx, summarizer, ev, evidence)
			}
		}
		if summary != v.URL {
			summary = strings.TrimSpace(summary + " " + v.URL)
		}
		parts = append(parts, summary)
	}
	if len(parts) == 0 {
		return ""
	}
	return prompt.Block("video_share", "bilibili", "untrusted", strings.Join(parts, "\n"))
}

func SummarizeInspectEvidence(ctx context.Context, models VideoSummarizer, ref VideoRef, evidence InspectEvidence) (string, bool, error) {
	return summarizeEvidence(ctx, models, model.VideoEvidence{BVID: ref.BVID, CanonicalURL: ref.URL}, evidence)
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
		evidence.DanmakuClusters = nil
	}
	ev.Partial = evidence.Partial
	ev.DurationMS = evidence.Video.DurationMS
	ev.OfficialSummary = bounded(evidence.OfficialSummary, 2000)
	for _, o := range evidence.Outline[:min(len(evidence.Outline), 20)] {
		ev.OfficialOutline = append(ev.OfficialOutline, bounded(o.Title, 150))
	}
	var subtitles strings.Builder
	for _, line := range evidence.SubtitleLines {
		if subtitles.Len() > 12000 {
			break
		}
		subtitles.WriteString(bounded(line.Content, 500) + " ")
	}
	ev.SubtitleExcerpt = bounded(subtitles.String(), 5000)
	comments := append([]Comment(nil), evidence.TopComments...)
	sort.SliceStable(comments, func(i, j int) bool { return comments[i].Likes > comments[j].Likes })
	seen := map[string]bool{}
	for _, list := range [][]Comment{evidence.SummaryComments, comments} {
		for _, c := range list {
			text := strings.TrimSpace(c.Text)
			if len(ev.Comments) == 6 {
				break
			}
			if text != "" && !seen[text] {
				seen[text] = true
				ev.Comments = append(ev.Comments, bounded(text, 150))
			}
		}
	}
	for _, d := range evidence.DanmakuClusters[:min(len(evidence.DanmakuClusters), 12)] {
		ev.Danmaku = append(ev.Danmaku, bounded(d.Text, 80))
	}

	var err error
	if models != nil {
		digest, done := context.WithTimeout(ctx, 4*time.Second)
		defer done()
		var summary string
		summary, err = models.SummarizeVideo(digest, ev)
		if err == nil {
			err = digest.Err()
		}
		if err == nil && strings.TrimSpace(summary) != "" {
			return bounded(summary, 300), false, nil
		}
	}
	return model.FallbackVideoSummary(ev), true, err
}
