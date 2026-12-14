// Package search isolates the public web lookup from conversation history.
package search

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"reflect"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"lunarvow/internal/telemetry"
	"trpc.group/trpc-go/trpc-agent-go/graph"

	"lunarvow/internal/task"
	"lunarvow/internal/workflow"
)

type Brave struct {
	Client  *http.Client
	Key     string
	BaseURL string
}

func (b Brave) Search(ctx context.Context, query string) (result []task.Hit, searchErr error) {
	ctx, span := telemetry.Start(ctx, "search.brave", attribute.String("engine", "brave"))
	defer func() {
		span.SetAttributes(attribute.Int("hits", len(result)))
		if searchErr != nil {
			telemetry.Fail(span, "brave_failed", searchErr.Error())
		}
		span.End()
	}()
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	base := b.BaseURL
	if base == "" {
		base = "https://api.search.brave.com/res/v1/web/search"
	}
	u, err := searchURL(base, "/res/v1/web/search")
	if err != nil {
		return nil, err
	}
	params := u.Query()
	params.Set("q", query)
	params.Set("count", "5")
	params.Set("text_decorations", "false")
	u.RawQuery = params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("Brave 请求无效")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", b.Key)
	res, err := httpClient(b.Client).Do(req)
	if err != nil {
		return nil, requestError(ctx, "Brave", err)
	}
	defer res.Body.Close()
	span.SetAttributes(attribute.Int("http.status_code", res.StatusCode))
	if res.StatusCode != http.StatusOK {
		return nil, statusError("Brave", res.StatusCode)
	}
	const limit = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, requestError(ctx, "Brave", err)
	}
	var response struct {
		Web struct {
			Results []struct{ Title, URL, Description string }
		}
	}
	if len(raw) > limit || json.Unmarshal(raw, &response) != nil {
		return nil, errors.New("invalid web search response")
	}
	var hits []task.Hit
	for _, row := range response.Web.Results {
		hits = append(hits, task.Hit{Title: html.UnescapeString(row.Title), URL: row.URL, Snippet: html.UnescapeString(row.Description), Engine: "brave"})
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
		var engines []string
		seen := map[string]bool{}
		for _, hit := range task.ValidHits(hits) {
			if hit.Engine != "" && !seen[hit.Engine] {
				seen[hit.Engine] = true
				engines = append(engines, hit.Engine)
			}
		}
		return graph.State{"evidence": task.SearchEvidence{Excerpts: excerpts, Links: links, Engines: engines, Hits: len(task.ValidHits(hits))}}, nil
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
