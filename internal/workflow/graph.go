// Package workflow runs LunarVow's local request graphs without a framework session.
package workflow

import (
	"context"
	"errors"

	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/graph"
)

var errExecution = errors.New("local workflow failed")

type callKey struct{}
type result[T any] struct {
	value T
	err   error
}

// Call keeps the request, reply and original Go error out of graph event snapshots.
type Call[I, O any] struct {
	Input I
	reply chan result[O]
}

func Current[I, O any](ctx context.Context) *Call[I, O] {
	return ctx.Value(callKey{}).(*Call[I, O])
}

// Finish is called by a terminal node or by a node that cannot continue.
func (c *Call[I, O]) Finish(value O, err error) (any, error) {
	c.reply <- result[O]{value, err}
	if err != nil {
		return nil, errExecution
	}
	return nil, nil
}

func Compile(ctx context.Context, builder *graph.StateGraph) (*graph.Executor, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g, err := builder.Compile()
	if err != nil {
		return nil, err
	}
	return graph.NewExecutor(g)
}

func Invoke[I, O any](ctx context.Context, executor *graph.Executor, input I) (O, error) {
	var zero O
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	call := &Call[I, O]{Input: input, reply: make(chan result[O], 1)}
	ctx = context.WithValue(ctx, callKey{}, call)
	invocation := agent.NewInvocation(agent.WithInvocationRunOptions(agent.RunOptions{DisableTracing: true}))
	events, err := executor.Execute(ctx, graph.State{}, invocation)
	if err != nil {
		return zero, err
	}
	var completed, failed bool
	for evt := range events {
		if evt != nil && evt.Response != nil && evt.Error != nil {
			failed = true
		}
		if graph.IsGraphCompletionEvent(evt) {
			completed = true
		}
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	select {
	case r := <-call.reply:
		if r.err != nil || (completed && !failed) {
			return r.value, r.err
		}
	default:
	}
	return zero, errExecution
}
