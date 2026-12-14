// Package router owns the QQ event path. Scheduled work enters through its own workers.
package router

import (
	"context"
	"encoding/json"
	"reflect"
	"time"

	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"
	"trpc.group/trpc-go/trpc-agent-go/graph"

	"lunarvow/internal/napcat"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"lunarvow/internal/telemetry"
	"lunarvow/internal/workflow"
)

type envelope struct {
	Message qq.Message `json:"-"`
	Filter  string
}

type Ingress struct{ executor *graph.Executor }

func (i *Ingress) Invoke(ctx context.Context, raw json.RawMessage) (accepted bool, err error) {
	var header struct {
		PostType   string `json:"post_type"`
		NoticeType string `json:"notice_type"`
		SubType    string `json:"sub_type"`
	}
	if json.Unmarshal(raw, &header) == nil && (header.PostType == "message" || header.PostType == "notice" && header.NoticeType == "notify" && header.SubType == "poke") {
		var span oteltrace.Span
		ctx, span = telemetry.Root(ctx, "qq.ingress", "chat")
		defer func() { telemetry.End(span, err, "ingress_failed") }()
	}
	return workflow.Invoke[json.RawMessage, bool](ctx, i.executor, raw)
}

// NewIngress compiles the local routing graph once for a connected account.
// The store chooses direct, queued or silent under the same lock as the score.
func NewIngress(ctx context.Context, ledger *store.QQStore, client *napcat.Client, policy qq.Policy, chat, lookup bool) (*Ingress, error) {
	normalize := func(ctx context.Context, _ graph.State) (any, error) {
		m, reason := policy.Normalize(workflow.Current[json.RawMessage, bool](ctx).Input)
		return graph.State{"envelope": envelope{Message: m, Filter: reason}}, nil
	}
	branch := graph.ConditionalFunc(func(_ context.Context, state graph.State) (string, error) {
		if state["envelope"].(envelope).Filter != "" {
			return "filtered", nil
		}
		return "conversation", nil
	})
	filtered := func(ctx context.Context, state graph.State) (any, error) {
		oteltrace.SpanFromContext(ctx).SetAttributes(attribute.String("outcome", "filtered"), attribute.String("filter_reason", state["envelope"].(envelope).Filter))
		err := ledger.Filter(ctx, state["envelope"].(envelope).Filter)
		return workflow.Current[json.RawMessage, bool](ctx).Finish(false, err)
	}
	conversation := func(ctx context.Context, state graph.State) (any, error) {
		call := workflow.Current[json.RawMessage, bool](ctx)
		m := state["envelope"].(envelope).Message
		in := store.ChatIngress{LookupEnabled: lookup, AdminID: policy.AdminID}
		if m.ReplyID != "" {
			read, stop := context.WithTimeout(ctx, time.Second)
			found, isBot, err := ledger.ResolveReplyTarget(read, m.ThreadKey, m.ReplyID)
			if err == nil && !found && client != nil {
				if msg, e := client.GetMsg(read, m.ReplyID); e == nil {
					for i := range m.Segments {
						seg := &m.Segments[i]
						if seg.Type != "reply" {
							continue
						}
						if seg.Data == nil {
							seg.Data = map[string]string{}
						}
						seg.Data["quoted_sender_id"] = msg.SenderID
						seg.Data["quoted_sender_name"] = msg.SenderName
						seg.Data["quoted_text"] = msg.Text
						if msg.IsBot {
							seg.Data["quoted_bot"] = "1"
						}
						break
					}
					isBot = msg.IsBot
				}
			}
			stop()
			if m.Kind == "group" && !m.Anonymous && !m.Mentioned && isBot {
				m.Mentioned, m.Observed = true, false
			}
		}
		if m.Kind == "group" && !m.Anonymous {
			allowed, seed, err := ledger.GroupRosterRequest(ctx, m)
			if err != nil {
				return call.Finish(false, err)
			}
			if allowed && client != nil {
				read, stop := context.WithTimeout(ctx, time.Second)
				in.Roster = client.GroupRoster(read, m.Group, m.Actor, seed)
				if m.DisplayName == "" {
					m.DisplayName = client.GroupNames(read, m.Group)[m.Actor]
				}
				if m.Observed {
					in.BotName = client.GroupNames(read, m.Group)[policy.Account]
				}
				stop()
			}
		}
		if m.Kind == "group" && !m.Anonymous && m.DisplayName == "" && client != nil {
			read, stop := context.WithTimeout(ctx, time.Second)
			m.DisplayName = client.GroupNames(read, m.Group)[m.Actor]
			stop()
		}
		if !chat {
			return call.Finish(ledger.AcceptWithRoster(ctx, m, policy, in.Roster))
		}
		return call.Finish(ledger.AcceptChat(ctx, m, policy, in))
	}
	schema := graph.NewStateSchema().AddField("envelope", graph.StateField{Type: reflect.TypeFor[envelope]()})
	g := graph.NewStateGraph(schema)
	g.AddNode("normalize", normalize).AddNode("filtered", filtered).AddNode("conversation", conversation)
	g.SetEntryPoint("normalize")
	g.AddConditionalEdges("normalize", branch, map[string]string{"filtered": "filtered", "conversation": "conversation"})
	g.SetFinishPoint("filtered").SetFinishPoint("conversation")
	executor, err := workflow.Compile(ctx, g)
	if err != nil {
		return nil, err
	}
	return &Ingress{executor: executor}, nil
}
