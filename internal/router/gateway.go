package router

import (
	"context"
	"regexp"
	"strings"

	"lunarvow/internal/store"
	"lunarvow/internal/task"
	"lunarvow/internal/workflow"
	"trpc.group/trpc-go/trpc-agent-go/graph"
)

type GatewayLedger interface {
	ApprovedGatewayBinding(context.Context, string, string) (*store.PlatformBinding, error)
	EnqueueGatewayExtraction(context.Context, store.PlatformBinding, string) error
}
type GatewayMessage struct {
	Source, Peer, Event, Text string
	Video                     bool
}
type GatewayDecision struct{ Kind, QQ, Query, Feed string }
type GatewayFlow func(context.Context, GatewayMessage) (GatewayDecision, error)
type Classify func(context.Context, string, string, func(context.Context) bool) (task.Decision, error)

var bindQQ = regexp.MustCompile(`(?i)^\s*(?:请|麻烦|帮我|我要|我想|申请|/)*(?:绑定|bind)\s*(?:我的)?\s*qq(?:号|号码)?[\s:：为]*([1-9][0-9]{4,11})[。！!\s]*$`)

func MayNeedVideoFeed(text string) bool { return task.MayNeedVideoFeed(text) }
func MayForwardVideo(text string) bool  { return forwardCue.MatchString(text) }

var forwardCue = regexp.MustCompile(`(?i)(?:把|将)?(?:那个|这个|刚才的)?视频(?:分享|发|转|推荐)|(?:就在|直接在)(?:b站|qq)发|(转发|发给|分享给|发到|发我|传到|转到|forward|send).*(视频|b站|qq|video)|(视频|b站|qq|video).*(转发|发给|分享给|发到|发我|传到|转到|forward|send)`)

// NewGatewayIngress shares the local graph executor and role with QQ.
// Identity checks and job creation never depend on model output.
func NewGatewayIngress(ctx context.Context, db GatewayLedger, classify Classify) (GatewayFlow, error) {
	g := graph.NewStateGraph(graph.NewStateSchema())
	g.AddNode("identity", func(ctx context.Context, _ graph.State) (any, error) {
		c := workflow.Current[GatewayMessage, GatewayDecision](ctx)
		m := c.Input
		b, err := db.ApprovedGatewayBinding(ctx, m.Source, m.Peer)
		if err == nil && b != nil && b.Score >= 60 && !bindQQ.MatchString(m.Text) {
			err = db.EnqueueGatewayExtraction(ctx, *b, m.Event)
		}
		if err != nil {
			return c.Finish(GatewayDecision{}, err)
		}
		return graph.State{}, nil
	})
	g.AddNode("dispatch", func(ctx context.Context, _ graph.State) (any, error) {
		c := workflow.Current[GatewayMessage, GatewayDecision](ctx)
		m := c.Input
		d := GatewayDecision{Kind: "chat"}
		if match := bindQQ.FindStringSubmatch(strings.TrimSpace(m.Text)); match != nil {
			d.Kind, d.QQ = "binding", match[1]
		} else if m.Video && !MayForwardVideo(m.Text) {
			d.Kind = "video"
		} else if MayNeedVideoFeed(m.Text) || task.MayNeedLookup(m.Text) || forwardCue.MatchString(m.Text) {
			if m.Video {
				d.Kind = "video"
			}
			result, err := classify(ctx, m.Event, m.Text, func(c context.Context) bool { return c.Err() == nil })
			if err == nil && (result.Kind == "video_feed" || result.Kind == "lookup" || result.Kind == "video_forward") {
				d.Kind, d.Query, d.Feed = result.Kind, result.Query, result.Feed
			}
		}
		return c.Finish(d, nil)
	})
	g.SetEntryPoint("identity").AddEdge("identity", "dispatch").SetFinishPoint("dispatch")
	exec, err := workflow.Compile(ctx, g)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, m GatewayMessage) (GatewayDecision, error) {
		return workflow.Invoke[GatewayMessage, GatewayDecision](ctx, exec, m)
	}, nil
}
