package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"lunarvow/internal/model"
	"lunarvow/internal/store"
	"lunarvow/internal/telemetry"
	"lunarvow/internal/trace"
)

type errorCalls func(context.Context, store.ErrorCallFilter) ([]model.Record, error)

func executionLimit(c *gin.Context, fallback, maximum int) int {
	n, err := strconv.Atoi(c.Query("limit"))
	if err != nil || n <= 0 {
		return fallback
	}
	return min(n, maximum)
}

func registerExecutionAPI(admin *gin.RouterGroup, projector *telemetry.TraceProjector, history errorCalls) {
	admin.GET("/executions", func(c *gin.Context) {
		status := c.Query("status")
		if status == "all" {
			status = ""
		}
		onlyLLM, _ := strconv.ParseBool(c.Query("only_llm"))
		c.JSON(200, projector.List(telemetry.Filter{
			Status: status, Category: c.Query("category"), Role: c.Query("role"),
			Provider: c.Query("provider"), Model: c.Query("model"), EventID: c.Query("event_id"),
			TurnID: c.Query("turn_id"), ThreadID: c.Query("thread_id"), ActionID: c.Query("action_id"),
			Query: c.Query("q"), OnlyLLM: onlyLLM, Limit: executionLimit(c, 200, 400),
		}))
	})
	admin.GET("/executions/stream", func(c *gin.Context) {
		prepareStream(c)
		events, stop := projector.Subscribe()
		defer stop()
		streamEvents(c, events, func(d telemetry.Delta) error {
			raw, err := json.Marshal(d)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(c.Writer, "event: delta\ndata: %s\n\n", raw); err != nil {
				return err
			}
			c.Writer.Flush()
			return nil
		})
	})
	admin.GET("/executions/history", func(c *gin.Context) {
		if history == nil {
			c.JSON(503, gin.H{"error": "模型调用记录不可用"})
			return
		}
		before, err := strconv.ParseInt(c.DefaultQuery("before_id", "0"), 10, 64)
		if err != nil || before < 0 {
			c.JSON(400, gin.H{"error": "无效的分页游标"})
			return
		}
		limit := executionLimit(c, 50, 100)
		records, err := history(c.Request.Context(), store.ErrorCallFilter{
			BeforeID: before, Limit: limit + 1, Role: c.Query("role"),
			Operation: c.Query("operation"), Provider: c.Query("provider"), Q: c.Query("q"),
		})
		if err != nil {
			apiResult(c, nil, err)
			return
		}
		page := errorPage{Items: make([]errorItem, 0, min(len(records), limit))}
		if len(records) > limit {
			page.NextBeforeID = records[limit-1].ID
			records = records[:limit]
		}
		for _, r := range records {
			page.Items = append(page.Items, errorDTO(r))
		}
		c.JSON(200, page)
	})
	admin.GET("/executions/:trace_id", func(c *gin.Context) {
		detail, ok := projector.Get(c.Param("trace_id"))
		if !ok {
			c.JSON(404, gin.H{"error": "该执行线已不在当前进程缓存中"})
			return
		}
		c.JSON(200, detail)
	})
}

type errorPage struct {
	Items        []errorItem `json:"items"`
	NextBeforeID int64       `json:"next_before_id"`
}

// Never serialize the embedded model.Call: it includes the entire provider target.
type errorItem struct {
	ID           int64      `json:"id"`
	StartedAt    time.Time  `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at"`
	DurationMS   int64      `json:"duration_ms"`
	Role         string     `json:"role"`
	Provider     string     `json:"provider"`
	Model        string     `json:"model"`
	Purpose      string     `json:"purpose"`
	Operation    string     `json:"operation"`
	Attempt      int        `json:"attempt"`
	State        string     `json:"state"`
	ErrorCode    string     `json:"error_code"`
	HTTPStatus   int        `json:"http_status"`
	ErrorDetail  string     `json:"error_detail"`
	TraceID      string     `json:"trace_id"`
	TurnID       string     `json:"turn_id"`
	EventID      string     `json:"event_id"`
	InputTokens  int        `json:"input_tokens"`
	OutputTokens int        `json:"output_tokens"`
	TotalTokens  int        `json:"total_tokens"`
}

func errorDTO(r model.Record) errorItem {
	item := errorItem{
		ID: r.ID, StartedAt: r.Started, FinishedAt: r.Finished, Role: r.Role,
		Provider: r.Target.Provider, Model: r.Target.Model, Purpose: r.Purpose, Operation: r.Operation,
		Attempt: r.Attempt, State: r.State, ErrorCode: r.Code, HTTPStatus: r.HTTPStatus,
		ErrorDetail: trace.SafeText(r.ErrorDetail, 300), TraceID: r.TraceID, TurnID: r.TurnID, EventID: r.EventID,
	}
	if r.Finished != nil {
		item.DurationMS = max(0, r.Finished.Sub(r.Started).Milliseconds())
	}
	if r.Usage != nil {
		item.InputTokens, item.OutputTokens, item.TotalTokens = r.Usage.Input, r.Usage.Output, r.Usage.Total
	}
	return item
}
