package bilicat

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"lunarvow/internal/gateway"
	"lunarvow/internal/gateway/bilicat/internal/v1"
)

func (s *Session) InspectVideo(ctx context.Context, r gateway.VideoRef, timeout time.Duration) (gateway.InspectEvidence, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	p := v1.InspectVideoParams{
		Video: v1.VideoRef{BVID: optional(r.BVID),
			AID:  optional(v1.ID(r.AID)),
			URL:  optional(r.URL),
			Page: optional(r.Page)},
		Include: []string{"official"},
	}
	if s.HasCapability("video.comments") {
		p.Include = append(p.Include, "comments")
	}
	if s.HasCapability("video.danmaku") {
		p.Include = append(p.Include, "danmaku")
	}
	out, err := s.inspectRound(ctx, p)
	if err != nil {
		return out, err
	}
	out.SubtitleLines = nil
	for _, report := range out.Reports {
		if report.Stage == "official" && report.Status != "ok" {
			out.OfficialSummary = ""
		}
	}
	if strings.TrimSpace(out.OfficialSummary) != "" {
		return out, nil
	}
	out.OfficialSummary = ""
	if out.Video.BVID != "" {
		p.Video = v1.VideoRef{BVID: optional(out.Video.BVID), Page: p.Video.Page}
		if p.Video.Page == nil {
			p.Video.Page = optional(out.Video.Page)
		}
	}
	p.Include = []string{"subtitle"}
	extra, err := s.inspectRound(ctx, p)
	out.Partial = out.Partial || extra.Partial || err != nil
	out.Reports = append(out.Reports, extra.Reports...)
	if err != nil {
		out.Reports = append(out.Reports, gateway.StageReport{Stage: "subtitle", Status: "failed"})
	}
	out.SubtitleLines = extra.SubtitleLines
	return out, nil
}
func summaryComment(c gateway.Comment) bool {
	if c.SummaryCandidate || strings.Contains(c.Author, "视频小助理") || strings.Contains(strings.ToUpper(c.Author), "AI助手") {
		return true
	}
	for _, word := range []string{"总结", "课代表", "省流"} {
		if strings.Contains(c.Author, word) || strings.Contains(c.Text, word) {
			return true
		}
	}
	return false
}

func (s *Session) inspectRound(ctx context.Context, p v1.InspectVideoParams) (gateway.InspectEvidence, error) {
	b, err := s.readAction(ctx, v1.InspectVideo, p)
	if err != nil {
		return gateway.InspectEvidence{}, err
	}
	// Deliberately project only text and metadata from untrusted platform data.
	var d struct {
		Video    gateway.VideoMetadata
		Official struct {
			Summary string
			Outline []gateway.Outline
		}
		Subtitle struct{ Lines []gateway.SubtitleLine }
		Comments struct{ Items []gateway.Comment }
		Danmaku  struct {
			Items []struct {
				Text     string
				Progress int64 `json:"progress_ms"`
			}
		}
		Stages    []gateway.StageReport
		Truncated bool
	}
	if err = json.Unmarshal(b, &d); err != nil {
		return gateway.InspectEvidence{}, err
	}
	out := gateway.InspectEvidence{
		Video:           d.Video,
		OfficialSummary: d.Official.Summary,
		Outline:         d.Official.Outline,
		SubtitleLines:   d.Subtitle.Lines,
		Reports:         d.Stages,
		Partial:         d.Truncated,
		FetchedAt:       time.Now().UTC(),
	}
	for _, r := range d.Stages {
		if r.Truncated || r.Status != "ok" && r.Status != "absent" {
			out.Partial = true
		}
	}
	if s.HasCapability("video.comments") {
		out.TopComments = d.Comments.Items
		for _, c := range out.TopComments {
			if summaryComment(c) {
				out.SummaryComments = append(out.SummaryComments, c)
			}
		}
	}
	if s.HasCapability("video.danmaku") {
		seen := map[string]int{}
		for _, item := range d.Danmaku.Items {
			if i, ok := seen[item.Text]; ok {
				out.DanmakuClusters[i].Count++
				continue
			}
			seen[item.Text] = len(out.DanmakuClusters)
			out.DanmakuClusters = append(out.DanmakuClusters, gateway.DanmakuCluster{Text: item.Text, ProgressMS: item.Progress, Count: 1})
		}
	}
	return out, nil
}

func (s *Session) ListPopularVideos(ctx context.Context, page, limit int64) (gateway.BrowseResult, error) {
	return s.listVideos(ctx, v1.ListPopularVideos, v1.ListPopularVideosParams{Page: page, Limit: limit})
}
func (s *Session) ListRecommendedVideos(ctx context.Context, limit int64) (gateway.BrowseResult, error) {
	return s.listVideos(ctx, v1.ListRecommendedVideos, v1.ListRecommendedVideosParams{Limit: limit})
}
func (s *Session) BrowseFeed(ctx context.Context, q gateway.BrowseRequest) (gateway.BrowseResult, error) {
	switch q.Feed {
	case "recommend":
		return s.ListRecommendedVideos(ctx, 12)
	case "popular":
		return s.ListPopularVideos(ctx, 1, 20)
	case "":
		if s.HasCapability("video.recommend") {
			return s.ListRecommendedVideos(ctx, 12)
		}
		return s.ListPopularVideos(ctx, 1, 20)
	}
	return gateway.BrowseResult{}, gateway.ErrUnsupported
}
func (s *Session) listVideos(ctx context.Context, a v1.Action, p any) (gateway.BrowseResult, error) {
	var out gateway.BrowseResult
	raw, err := s.readAction(ctx, a, p)
	if err != nil {
		return out, err
	}
	var data struct {
		HasMore bool `json:"has_more"`
		Items   []struct {
			BVID, AID, Title, Author string
			AuthorID                 string    `json:"author_id"`
			Category                 string    `json:"tname"`
			Reason                   string    `json:"rcmd_reason"`
			PublishedAt              time.Time `json:"published_at"`
			Duration                 int64     `json:"duration_ms"`
			Views, Likes             int64
		}
	}
	if err = json.Unmarshal(raw, &data); err != nil {
		return out, err
	}
	out.HasMore = data.HasMore
	for _, x := range data.Items {
		if x.BVID == "" {
			continue
		}
		out.Items = append(out.Items, gateway.BrowseItem{Kind: "video", ExternalID: x.BVID, AID: x.AID, Title: x.Title, Author: x.Author, AuthorID: x.AuthorID, Category: x.Category, Reason: x.Reason, PublishedAt: x.PublishedAt, URL: gateway.VideoURL(gateway.VideoRef{BVID: x.BVID}), Metrics: map[string]int64{"views": x.Views, "likes": x.Likes, "duration_ms": x.Duration}})
	}
	return out, nil
}
