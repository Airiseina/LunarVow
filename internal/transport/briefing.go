package transport

import (
	"context"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"lunarvow/internal/store"
	"lunarvow/internal/worker/briefing"
)

func registerBriefing(admin *gin.RouterGroup, a *store.Console, actor string) {
	with := func(c *gin.Context, fn func(*store.QQStore)) {
		s, e := a.Ledger(c.Request.Context())
		if e != nil {
			apiResult(c, nil, e)
			return
		}
		fn(s)
	}
	admin.GET("/briefing", func(c *gin.Context) {
		with(c, func(s *store.QQStore) {
			ctx, stop := context.WithTimeout(c.Request.Context(), 4*time.Second)
			defer stop()
			config, e := s.BriefingConfig(ctx)
			if e != nil {
				apiResult(c, nil, e)
				return
			}
			sources, e := s.BriefingSources(ctx)
			if e != nil {
				apiResult(c, nil, e)
				return
			}
			recipients, e := s.BriefingRecipients(ctx)
			if e != nil {
				apiResult(c, nil, e)
				return
			}
			runs, e := s.BriefingRuns(ctx)
			apiResult(c, gin.H{"config": config, "admin_id": s.AdminID, "sources": sources, "recipients": recipients, "runs": runs}, e)
		})
	})
	admin.POST("/briefing/config", func(c *gin.Context) {
		var in briefing.Config
		if !apiInput(c, &in) {
			return
		}
		with(c, func(s *store.QQStore) {
			apiResult(c, gin.H{"saved": true}, s.SaveBriefingConfig(c.Request.Context(), in, actor))
		})
	})
	admin.POST("/briefing/sources", func(c *gin.Context) {
		var in briefing.SourceConfig
		if !apiInput(c, &in) {
			return
		}
		with(c, func(s *store.QQStore) {
			apiResult(c, gin.H{"saved": true}, s.SaveBriefingSource(c.Request.Context(), in, actor))
		})
	})
	admin.POST("/briefing/recipients", func(c *gin.Context) {
		var in briefing.Recipient
		if !apiInput(c, &in) {
			return
		}
		with(c, func(s *store.QQStore) {
			apiResult(c, gin.H{"saved": true}, s.SaveBriefingRecipient(c.Request.Context(), in, actor))
		})
	})
	for _, v := range []struct{ path, kind string }{{"sources", "source"}, {"recipients", "recipient"}} {
		admin.DELETE("/briefing/"+v.path+"/:id", func(c *gin.Context) {
			id, e := strconv.ParseInt(c.Param("id"), 10, 64)
			if e != nil || id <= 0 {
				c.JSON(400, gin.H{"error": "编号无效"})
				return
			}
			with(c, func(s *store.QQStore) {
				apiResult(c, gin.H{"deleted": true}, s.DeleteBriefing(c.Request.Context(), v.kind, id, actor))
			})
		})
	}
	admin.POST("/briefing/sources/probe", func(c *gin.Context) {
		var in briefing.SourceConfig
		if !apiInput(c, &in) {
			return
		}
		if e := in.Validate(); e != nil {
			apiResult(c, nil, store.InputError(e.Error()))
			return
		}
		start := time.Now()
		items, e := (briefing.FeedSource{Config: in}).Collect(c.Request.Context())
		if e != nil {
			c.JSON(200, gin.H{"state": "error", "error": e.Error(), "hits": 0, "duration_ms": time.Since(start).Milliseconds()})
			return
		}
		apiResult(c, gin.H{"state": "ok", "hits": len(items), "duration_ms": time.Since(start).Milliseconds(), "items": items[:min(5, len(items))]}, nil)
	})
}
