// Package transport adapts HTTP to the application services.
package transport

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"lunarvow/internal/app"
	"lunarvow/internal/gateway/bilicat"
	"lunarvow/internal/gateway/channel"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
	"lunarvow/internal/telemetry"
	"lunarvow/internal/trace"
	"lunarvow/internal/worker/search"
	"lunarvow/web"
)

type Options struct {
	Gateway           *GatewayAdmin
	WakeProfile       func(string)
	WakeLifeFeed      func()
	WakeSurf          func()
	HarvestFeedImages func(context.Context, int64) (store.SurfImageHarvestReport, error)
	TestSurfURL       func(context.Context, string) (store.SurfURLTestReport, error)
	SendMediaEnabled  bool
	OneBot            http.Handler
	BiliCat           http.Handler
	Channel           http.Handler
	QQSummary         func(context.Context) (qq.Summary, error)
	Models            *ModelAdmin
	Tasks             *store.Tasks
	Library           *store.Library
	Relations         *store.Relations
	ExternalPlugins   *pluginhost.ExternalService
	PluginStore       *pluginhost.StoreService
	Plugins           *pluginhost.Service
	RSI               *store.RSI
	Personas          *store.Personas
	Console           *store.Console
	Trace             *trace.Ring
	Executions        *telemetry.TraceProjector
	Search            *search.Fallback
	Push              *ForwardAdmin
}

func NewHTTP(status app.StatusService, username, password string, log *slog.Logger, options ...Options) http.Handler {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	_ = router.SetTrustedProxies(nil)
	router.Use(func(c *gin.Context) {
		defer func() {
			if recover() != nil {
				log.Error("HTTP 请求处理异常", "code", "internal_error")
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"code": "internal_error"})
			}
		}()
		c.Header("Cache-Control", "no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self'; img-src 'self' data:; font-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		c.Next()
	})
	auth := newAdminAuth(username, password)
	auth.routes(router)
	router.GET("/", gin.WrapH(web.Frontend()))
	router.GET("/assets/*path", gin.WrapH(web.Frontend()))
	api := router.Group("/api/admin", auth.protect, func(c *gin.Context) {
		switch c.Request.URL.Path {
		case "/api/admin/traces/stream", "/api/admin/executions/stream":
			c.Next()
			return
		}
		timeout := 20 * time.Second
		if c.Request.URL.Path == "/api/admin/push/forward" {
			timeout = 55 * time.Second
		}
		if strings.HasPrefix(c.Request.URL.Path, "/api/admin/plugins/") && strings.HasSuffix(c.Request.URL.Path, "/push") {
			timeout = 55 * time.Second
		}
		if c.FullPath() == "/api/admin/gateway/platforms/:id/browse-now" {
			timeout = 35 * time.Second
			_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(timeout))
		}
		if c.Request.URL.Path == "/api/admin/library/upload" {
			timeout = 28 * time.Second
		}
		if c.Request.URL.Path == "/api/admin/plugin-store/sync" || c.Request.URL.Path == "/api/admin/plugin-store/prepare" {
			timeout = 30 * time.Second
		}
		if c.Request.URL.Path == "/api/admin/plugin-store/confirm" || (strings.HasPrefix(c.Request.URL.Path, "/api/admin/plugins/") && strings.HasSuffix(c.Request.URL.Path, "/upgrade")) {
			timeout = 90 * time.Second
			_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(timeout))
		}
		if strings.HasPrefix(c.Request.URL.Path, "/api/admin/plugins/") && strings.Contains(c.Request.URL.Path, "/actions/") {
			timeout = 10 * time.Minute
			_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(timeout))
		}
		if strings.HasPrefix(c.Request.URL.Path, "/api/admin/life-feeds/") && (strings.HasSuffix(c.Request.URL.Path, "/harvest-images") || strings.HasSuffix(c.Request.URL.Path, "/test-url")) {
			timeout = 5 * time.Minute
			_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(timeout))
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	api.GET("/status", func(c *gin.Context) { c.JSON(200, status.Inspect(c.Request.Context())) })
	if len(options) > 0 {
		if options[0].ExternalPlugins != nil {
			registerScopedPluginAPI(router, options[0].ExternalPlugins, options[0].WakeLifeFeed)
		}
		registerConsoleAPI(api, options[0], username)
		registerGatewayAdmin(api, options[0].Gateway)
		registerPluginStoreAPI(api, options[0].PluginStore, username)
		registerForwardPush(api, options[0].Push)
	} else {
		registerForwardPush(api, nil)
	}
	router.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"state": "alive"})
	})
	if len(options) > 0 && options[0].Channel != nil {
		router.GET(channel.Path, gin.WrapH(options[0].Channel))
	}
	if len(options) > 0 && options[0].BiliCat != nil {
		router.GET(bilicat.Path, gin.WrapH(options[0].BiliCat))
	}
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
	if len(options) > 0 && options[0].Models != nil {
		router.GET("/models", func(c *gin.Context) { c.Redirect(http.StatusFound, "/#/models") })
	}
	if len(options) > 0 && options[0].RSI != nil {
		router.GET("/rsi", func(c *gin.Context) { c.Redirect(http.StatusFound, "/#/rsi") })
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
		api.GET("/qq", func(c *gin.Context) {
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
	return router
}
