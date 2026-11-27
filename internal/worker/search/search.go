// Package search isolates the public web lookup from conversation history.
package search

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"reflect"

	"trpc.group/trpc-go/trpc-agent-go/graph"

	"lunarvow/internal/task"
	"lunarvow/internal/workflow"
)

type Brave struct {
	Client *http.Client
	Key    string
}

func (b Brave) Search(ctx context.Context, query string) ([]task.Hit, error) {
	params := url.Values{"q": {query}, "count": {"3"}, "text_decorations": {"false"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.search.brave.com/res/v1/web/search?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", b.Key)
	res, err := b.Client.Do(req)
	if err != nil {
		return nil, errors.New("web search unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("web search rejected")
	}
	const limit = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	var response struct {
		Web struct {
			Results []struct{ Title, URL, Description string }
		}
	}
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &response) != nil {
		return nil, errors.New("invalid web search response")
	}
	var hits []task.Hit
	for _, row := range response.Web.Results {
		hits = append(hits, task.Hit{Title: html.UnescapeString(row.Title), URL: row.URL, Snippet: html.UnescapeString(row.Description)})
	}
	return hits, nil
}

type Request struct {
	Query  string
	Active func(context.Context) bool
}

type Flow struct{ executor *graph.Executor }

func (f *Flow) Invoke(ctx context.Context, req Request) (task.SearchEvidence, error) {
	return workflow.Invoke[Request, task.SearchEvidence](ctx, f.executor, req)
}

func NewFlow(ctx context.Context, lookup task.Lookup) (*Flow, error) {
	fetch := func(ctx context.Context, _ graph.State) (any, error) {
		call := workflow.Current[Request, task.SearchEvidence](ctx)
		if call.Input.Active == nil || !call.Input.Active(ctx) {
			return call.Finish(task.SearchEvidence{}, context.Canceled)
		}
		hits, err := lookup.Search(ctx, call.Input.Query)
		if err != nil {
			return call.Finish(task.SearchEvidence{}, err)
		}
		excerpts, links := task.Evidence(hits)
		return graph.State{"evidence": task.SearchEvidence{Excerpts: excerpts, Links: links}}, nil
	}
	deliver := func(ctx context.Context, state graph.State) (any, error) {
		call := workflow.Current[Request, task.SearchEvidence](ctx)
		if !call.Input.Active(ctx) {
			return call.Finish(task.SearchEvidence{}, context.Canceled)
		}
		return call.Finish(state["evidence"].(task.SearchEvidence), nil)
	}
	g := graph.NewStateGraph(graph.NewStateSchema().AddField("evidence", graph.StateField{Type: reflect.TypeFor[task.SearchEvidence]()}))
	g.AddNode("fetch", fetch).AddNode("deliver", deliver)
	g.SetEntryPoint("fetch").AddEdge("fetch", "deliver").SetFinishPoint("deliver")
	executor, err := workflow.Compile(ctx, g)
	if err != nil {
		return nil, err
	}
	return &Flow{executor: executor}, nil
}
