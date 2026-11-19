package transport

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"lunarvow/internal/store"
	"lunarvow/web"
)

func registerTasks(admin *gin.RouterGroup, tasks *store.Tasks, username string) {
	token := rand.Text()
	idFrom := func(c *gin.Context) (int64, bool) {
		raw := c.Param("id")
		if raw == "" {
			return 0, true
		}
		id, err := strconv.ParseInt(raw, 10, 64)
		return id, err == nil && id > 0
	}
	show := func(c *gin.Context) {
		id, ok := idFrom(c)
		if !ok {
			c.Status(http.StatusNotFound)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		rows, err := tasks.List(ctx, id)
		if err != nil {
			c.String(http.StatusServiceUnavailable, "任务暂不可用，请检查数据库迁移。")
			return
		}
		if id != 0 && len(rows) == 0 {
			c.Status(http.StatusNotFound)
			return
		}
		var b bytes.Buffer
		if err = web.Tasks.Execute(&b, struct {
			ID   int64
			Rows []store.TicketView
			CSRF string
		}{id, rows, token}); err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Data(http.StatusOK, "text/html; charset=utf-8", b.Bytes())
	}
	admin.GET("/tasks", show)
	admin.GET("/tasks/:id", show)
	admin.POST("/tasks/:id/cancel", func(c *gin.Context) {
		id, ok := idFrom(c)
		if !ok || id <= 0 {
			c.Status(http.StatusNotFound)
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2048)
		if err := c.Request.ParseForm(); err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		if subtle.ConstantTimeCompare([]byte(c.Request.PostForm.Get("csrf")), []byte(token)) != 1 {
			c.Status(http.StatusForbidden)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		updated, err := tasks.Cancel(ctx, id, username)
		if err != nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		if !updated {
			c.String(http.StatusConflict, "任务已结束、过期或不存在。")
			return
		}
		c.Redirect(http.StatusSeeOther, "/tasks/"+strconv.FormatInt(id, 10))
	})
}
