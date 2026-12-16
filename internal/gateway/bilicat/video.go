package bilicat

import (
	"context"
	"encoding/json"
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
		Include: []string{"official", "subtitle"},
	}
	for _, stage := range []string{"comments", "danmaku"} {
		if s.HasCapability("video." + stage) {
			p.Include = append(p.Include, stage)
		}
	}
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
			if c.SummaryCandidate {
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
