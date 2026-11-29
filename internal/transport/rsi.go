package transport

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"github.com/gin-gonic/gin"
	"lunarvow/internal/store"
	"lunarvow/web"
	"net/http"
	"strconv"
	"time"
)

func registerRSI(admin *gin.RouterGroup, s *store.RSI, username string) {
	csrf := rand.Text()
	admin.GET("/rsi", func(c *gin.Context) {
		ctx, stop := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer stop()
		page, err := s.Inspect(ctx)
		if err != nil {
			c.String(http.StatusServiceUnavailable, "RSI 暂不可用，请检查数据库迁移。")
			return
		}
		var body bytes.Buffer
		data := struct {
			store.RSIPage
			CSRF string
		}{page, csrf}
		if err = web.RSI.Execute(&body, data); err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Data(http.StatusOK, "text/html; charset=utf-8", body.Bytes())
	})
	admin.POST("/rsi", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
		if err := c.Request.ParseForm(); err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		f := c.Request.PostForm
		if subtle.ConstantTimeCompare([]byte(f.Get("csrf")), []byte(csrf)) != 1 {
			c.String(http.StatusForbidden, "请刷新 RSI 页面后重试。")
			return
		}
		ctx, stop := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer stop()
		actor := "admin:" + username
		var err error
		switch f.Get("op") {
		case "settings":
			parse := func(v string) (*bool, bool) {
				if v == "default" {
					return nil, true
				}
				b, e := strconv.ParseBool(v)
				return &b, e == nil
			}
			auto, aok := parse(f.Get("auto"))
			gate, gok := parse(f.Get("gate"))
			if !aok || !gok {
				c.Status(http.StatusBadRequest)
				return
			}
			err = s.SetSettings(ctx, auto, gate, actor)
		case "active", "disabled":
			err = s.SetRule(ctx, f.Get("key"), f.Get("op"), actor)
		case "rollback":
			id, e := strconv.ParseInt(f.Get("revision"), 10, 64)
			if e != nil || id < 0 {
				c.Status(http.StatusBadRequest)
				return
			}
			err = s.Rollback(ctx, id, actor)
		default:
			c.Status(http.StatusBadRequest)
			return
		}
		if err != nil {
			c.String(http.StatusConflict, "操作未完成：请检查规则支持度、版本或数据库状态。")
			return
		}
		c.Redirect(http.StatusSeeOther, "/rsi")
	})
}
