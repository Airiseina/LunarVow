package gateway

import (
	"context"
	"fmt"
	"lunarvow/internal/model"
	"lunarvow/internal/qq"
	"strings"
	"testing"
)

type feedInspector struct{ InspectEvidence }

func (f feedInspector) InspectVideo(context.Context, VideoRef) (InspectEvidence, error) {
	return f.InspectEvidence, nil
}
func TestBuildVideoLifeFeed(t *testing.T) {
	e := InspectEvidence{OfficialSummary: strings.Repeat("摘要", 180), Outline: []Outline{{Title: "章节"}}, SummaryComments: []Comment{{Author: "课代表", Text: "总结"}}}
	for i := 1; i <= 12; i++ {
		pic := fmt.Sprintf("pic%d", i)
		e.TopComments = append(e.TopComments, Comment{Likes: int64(i), Text: fmt.Sprintf("热评%d!", i), Pictures: []string{pic, pic}})
		e.DanmakuClusters = append(e.DanmakuClusters, DanmakuCluster{Text: fmt.Sprintf("弹幕%d!", i), Count: i})
	}
	text, images, _ := BuildVideoLifeFeed(t.Context(), feedInspector{e}, nil, qq.VideoCard{BVID: "BV1234567890", Title: "标题", Author: "作者"})
	for _, want := range []string{"标题", "作者", "章节", "课代表", "热评4!", "弹幕5!", e.OfficialSummary} {
		if !strings.Contains(text, want) {
			t.Fatal(text)
		}
	}
	if strings.Count(text, "赞）") != 10 || strings.Count(text, "次）") != 8 || strings.Index(text, "弹幕12!") > strings.Index(text, "弹幕5!") || strings.Join(images, ",") != "pic12,pic11,pic10,pic9,pic8,pic7" {
		t.Fatal(text, images)
	}
}

type captureVideoEvidence struct {
	calls int
	ev    model.VideoEvidence
}

func (c *captureVideoEvidence) SummarizeVideo(_ context.Context, ev model.VideoEvidence) (string, error) {
	c.calls++
	c.ev = ev
	return "digest", nil
}

func TestVideoSubtitleExcerpt(t *testing.T) {
	e := InspectEvidence{
		OfficialSummary: "  ", Video: VideoMetadata{Description: "简介"},
		SubtitleLines:   []SubtitleLine{{Content: " 开头 \n\t "}, {Content: " "}, {Content: strings.Repeat("界", 1100)}},
		TopComments:     []Comment{{Text: "热评", Pictures: []string{"pic"}}},
		DanmakuClusters: []DanmakuCluster{{Text: "精彩", Count: 3}},
	}
	want := "开头 " + strings.Repeat("界", 997)
	c := &captureVideoEvidence{}
	text, images, _ := BuildVideoLifeFeed(t.Context(), feedInspector{e}, c, qq.VideoCard{})
	_, block, _ := strings.Cut(text, "\n\n视频字幕\n")
	sub, rest, ok := strings.Cut(block, "\n\n评论区总结 Bot / 精选热评")
	if !ok || sub != want || !strings.Contains(rest, "热评\n\n热门弹幕\n- 精彩（3次）") || strings.Join(images, ",") != "pic" || c.calls != 0 {
		t.Fatal(text, images, c.calls)
	}
	_, _, err := SummarizeInspectEvidence(t.Context(), c, VideoRef{}, e)
	if err != nil || c.calls != 1 || c.ev.SubtitleExcerpt != want {
		t.Fatal(err, c.ev)
	}
	e.SubtitleLines = nil
	text, _, _ = BuildVideoLifeFeed(t.Context(), feedInspector{e}, c, qq.VideoCard{})
	if !strings.Contains(text, "\n\n视频简介\n简介\n\n评论区") {
		t.Fatal(text)
	}
}

func TestHotComments(t *testing.T) {
	e := InspectEvidence{SummaryComments: []Comment{{Text: "总结"}}, TopComments: []Comment{{Text: "总结", Likes: 99}, {Text: "课代表", SummaryCandidate: true, Likes: 80}, {Text: "https://example.org", Likes: 90}, {Text: "加群领券", Likes: 75}, {Text: "  ", Likes: 70}, {Text: strings.Repeat("哈", 200), Likes: 60}, {Text: "重复", Likes: 50}, {Text: "重复", Likes: 40}}}
	for i := range 20 {
		e.TopComments = append(e.TopComments, Comment{Text: fmt.Sprint(i), Likes: int64(i)})
	}
	got := hotComments(e)
	if len(got) != 12 || len([]rune(got[0].Text)) != 140 || got[1].Likes != 50 || got[2].Likes != 19 {
		t.Fatal(got)
	}
}
func TestVideoReadStatus(t *testing.T) {
	refs := []qq.VideoCard{{BVID: "BV1234567890", Title: "标题"}}
	e := InspectEvidence{Video: VideoMetadata{Title: "标题"}}
	if s, a, ok := VideoContextWithStatus(t.Context(), feedInspector{e}, nil, refs); !a || ok || s != "" {
		t.Fatal(s, a, ok)
	}
	e.Partial = true
	e.Video.Description = "简介"
	if s, a, ok := VideoContextWithStatus(t.Context(), feedInspector{e}, nil, refs); !a || !ok || !strings.Contains(s, "简介") {
		t.Fatal(s, a, ok)
	}
}
