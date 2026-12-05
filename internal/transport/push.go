package transport

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"lunarvow/internal/qq"
)

type ForwardAdmin struct {
	AdminID string
	Send    func(context.Context, qq.ForwardRequest) qq.ForwardResult
}

func registerForwardPush(admin *gin.RouterGroup, a *ForwardAdmin) {
	cache := &forwardCache{}
	admin.POST("/push/forward", func(c *gin.Context) {
		// A forward may take 30 s plus a bounded text fallback. Extend only this
		// route's HTTP deadlines, keeping the rest of the panel unchanged.
		rc := http.NewResponseController(c.Writer)
		_ = rc.SetReadDeadline(time.Now().Add(20 * time.Second))
		_ = rc.SetWriteDeadline(time.Now().Add(60 * time.Second))
		var request qq.ForwardRequest
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<20)
		if c.ShouldBindJSON(&request) != nil {
			c.JSON(400, gin.H{"error": "推送内容无效或超过 16 MiB"})
			return
		}
		if request.Kind == "" {
			request.Kind = "dm"
		}
		if request.Kind == "dm" && request.TargetID == "" && a != nil {
			request.TargetID = a.AdminID
		}
		if err := request.Validate(); err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		if a == nil || a.Send == nil {
			c.JSON(503, qq.ForwardResult{State: "not_sent", Code: "qq_unavailable"})
			return
		}
		c.JSON(200, cache.send(c.Request.Context(), request, a.Send))
	})
}
