// Package transport adapts HTTP to the application services.
package transport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"lunarvow/internal/app"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"lunarvow/web"
)

type Options struct {
	OneBot    http.Handler
	QQSummary func(context.Context) (qq.Summary, error)
	Models    *ModelAdmin
	Tasks     *store.Tasks
	Library   *store.Library
	Relations *store.Relations
	Plugins   *pluginhost.Service
}

func NewHTTP(status app.StatusService, username, password string, log *slog.Logger, options ...Options) http.Handler {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	_ = router.SetTrustedProxies(nil)
	router.Use(func(c *gin.Context) {
		defer func() {
			if recover() != nil {
				log.Error("HTTP handler panic", "code", "internal_error")
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"code": "internal_error"})
			}
		}()
		c.Header("Cache-Control", "no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		c.Next()
	})
	router.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"state": "alive"})
	})
	if len(options) > 0 && options[0].OneBot != nil {
		router.GET("/onebot/v11/ws", gin.WrapH(options[0].OneBot))
	}
	router.GET("/readyz", func(c *gin.Context) {
		check := status.Readiness(c.Request.Context())
		if check.State != "ready" {
			c.JSON(http.StatusServiceUnavailable, gin.H{"state": "not_ready"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"state": "ready"})
	})

	uHash, pHash := sha256.Sum256([]byte(username)), sha256.Sum256([]byte(password))
	admin := router.Group("/", func(c *gin.Context) {
		u, p, ok := c.Request.BasicAuth()
		inUser, inPass := sha256.Sum256([]byte(u)), sha256.Sum256([]byte(p))
		match := subtle.ConstantTimeCompare(inUser[:], uHash[:]) & subtle.ConstantTimeCompare(inPass[:], pHash[:])
		if !ok || match != 1 {
			c.Header("WWW-Authenticate", `Basic realm="LunarVow", charset="UTF-8"`)
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Next()
	})
	admin.GET("/api/admin/status", func(c *gin.Context) {
		c.JSON(http.StatusOK, status.Inspect(c.Request.Context()))
	})
	if len(options) > 0 && options[0].Models != nil {
		registerModels(admin, options[0].Models, username)
	}
	if len(options) > 0 && options[0].Tasks != nil {
		registerTasks(admin, options[0].Tasks, username)
	}
	if len(options) > 0 && options[0].Library != nil {
		registerLibrary(admin, options[0].Library)
		registerStickers(admin, options[0].Library)
	}
	if len(options) > 0 && options[0].Relations != nil {
		registerRelations(admin, options[0].Relations, username)
	}
	if len(options) > 0 && options[0].Plugins != nil {
		registerPlugins(admin, options[0].Plugins, username)
	}
	if len(options) > 0 && options[0].QQSummary != nil {
		admin.GET("/api/admin/qq", func(c *gin.Context) {
			ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
			defer cancel()
			result, err := options[0].QQSummary(ctx)
			if err != nil {
				c.JSON(http.StatusServiceUnavailable, gin.H{"code": "qq_ledger_unavailable"})
				return
			}
			c.JSON(http.StatusOK, result)
		})
	}
	admin.GET("/", func(c *gin.Context) {
		var body bytes.Buffer
		if err := web.Status.ExecuteTemplate(&body, "status.html", status.Inspect(c.Request.Context())); err != nil {
			log.Error("render status page failed", "code", "internal_error")
			c.AbortWithStatus(http.StatusInternalServerError)
			return
		}
		c.Data(http.StatusOK, "text/html; charset=utf-8", body.Bytes())
	})
	return router
}
