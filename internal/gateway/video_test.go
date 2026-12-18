package gateway

import (
	"context"
	"fmt"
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
	text, images := BuildVideoLifeFeed(t.Context(), feedInspector{e}, nil, qq.VideoCard{BVID: "BV1234567890", Title: "标题", Author: "作者"})
	for _, want := range []string{"标题", "作者", "章节", "课代表", "热评4!", "弹幕5!", e.OfficialSummary} {
		if !strings.Contains(text, want) {
			t.Fatal(text)
		}
	}
	if strings.Count(text, "赞）") != 10 || strings.Count(text, "次）") != 8 || strings.Index(text, "弹幕12!") > strings.Index(text, "弹幕5!") || strings.Join(images, ",") != "pic12,pic11,pic10,pic9,pic8,pic7" {
		t.Fatal(text, images)
	}
}
