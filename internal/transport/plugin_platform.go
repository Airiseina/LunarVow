package transport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/store"
	"lunarvow/internal/trace"
)

func registerPluginPlatformAdmin(admin *gin.RouterGroup, s *pluginhost.ExternalService, builtins *pluginhost.Service, username string) {
	platform := func(c *gin.Context) pluginhost.PlatformRepository {
		repo, err := s.Platform(c.Request.Context())
		if err != nil {
			pluginResult(c, nil, err)
			return nil
		}
		return repo
	}
	admin.GET("/plugins/:id", func(c *gin.Context) {
		repo := platform(c)
		if repo == nil {
			return
		}
		p, err := repo.Plugin(c.Request.Context(), c.Param("id"))
		pluginResult(c, p, err)
	})
	admin.POST("/plugins", func(c *gin.Context) {
		var in pluginhost.PluginConnect
		if !apiInput(c, &in) {
			return
		}
		var reserved []string
		if builtins != nil {
			reserved = builtins.RegisteredIDs()
		}
		token, sync, err := s.Connect(c.Request.Context(), in, reserved...)
		pluginResult(c, gin.H{"plugin_token": token, "plugin_id": sync.PluginID, "sync": sync, "configuration": gin.H{"LUNARVOW_PLUGIN_ID": sync.PluginID, "LUNARVOW_PLUGIN_TOKEN": token}}, err)
	})
	admin.PUT("/plugins/:id/capabilities", func(c *gin.Context) {
		var in struct {
			Granted []string `json:"granted"`
		}
		if !apiInput(c, &in) {
			return
		}
		if in.Granted == nil {
			in.Granted = []string{}
		}
		if err := pluginhost.ValidateCapabilities(in.Granted); err != nil {
			pluginResult(c, nil, err)
			return
		}
		repo := platform(c)
		if repo == nil {
			return
		}
		err := repo.GrantPluginCapabilities(c.Request.Context(), c.Param("id"), in.Granted, username)
		if err == nil {
			err = s.SyncControl(c.Request.Context(), c.Param("id"))
		}
		pluginResult(c, gin.H{"granted_capabilities": in.Granted}, err)
	})
	admin.POST("/plugins/:id/token", func(c *gin.Context) {
		repo := platform(c)
		if repo == nil {
			return
		}
		token, err := repo.RotatePluginToken(c.Request.Context(), c.Param("id"))
		if err != nil {
			pluginResult(c, nil, err)
			return
		}
		trace.RegisterSecret(token)
		warning := ""
		p, readErr := repo.Plugin(c.Request.Context(), c.Param("id"))
		if readErr != nil {
			warning = "Token 已轮换，但无法读取插件状态，请检查回连配置"
		} else if p.ManagedByRunner && s.Runner.Configured() {
			botURL := s.PluginCallbackURL("")
			if updateErr := s.Runner.UpdateCallback(c.Request.Context(), p.PluginID, botURL, token); updateErr != nil {
				warning = "Token 已轮换，但 Runner 回连更新失败，请重试轮换 Token"
			}
		}
		pluginResult(c, gin.H{"plugin_id": c.Param("id"), "plugin_token": token, "warning": warning}, nil)
	})
	admin.PUT("/plugins/:id/config", func(c *gin.Context) {
		var values map[string]any
		if !apiInput(c, &values) {
			return
		}
		version, err := s.Configure(c.Request.Context(), c.Param("id"), values)
		var fields pluginhost.ConfigErrors
		if errors.As(err, &fields) {
			c.JSON(400, gin.H{"error": "配置校验失败", "field_errors": fields})
			return
		}
		pluginResult(c, gin.H{"config_version": version}, err)
	})
	admin.PUT("/plugins/:id/schedule", func(c *gin.Context) {
		var in store.PluginSchedule
		if !apiInput(c, &in) {
			return
		}
		pluginResult(c, gin.H{"saved": true}, s.SavePluginSchedule(c.Request.Context(), c.Param("id"), in))
	})
	admin.POST("/plugins/:id/actions/:actionId", func(c *gin.Context) {
		var payload json.RawMessage
		if !apiInput(c, &payload) {
			return
		}
		id, err := s.PluginAction(c.Request.Context(), c.Param("id"), c.Param("actionId"), payload)
		pluginResult(c, gin.H{"command_id": id}, err)
	})
	admin.GET("/plugins/:id/commands", func(c *gin.Context) {
		repo := platform(c)
		if repo == nil {
			return
		}
		v, err := repo.Commands(c.Request.Context(), c.Param("id"))
		pluginResult(c, gin.H{"commands": v}, err)
	})
}

func registerScopedPluginAPI(router *gin.Engine, s *pluginhost.ExternalService, wakeLifeFeed ...func()) {
	api := router.Group("/api/plugins/v1", func(c *gin.Context) {
		timeout := 20 * time.Second
		if c.Request.URL.Path == "/api/plugins/v1/push" {
			timeout = 55 * time.Second
		}
		if c.Request.URL.Path == "/api/plugins/v1/digest" {
			timeout = 185 * time.Second
		}
		ctx, stop := context.WithTimeout(c.Request.Context(), timeout)
		defer stop()
		c.Request = c.Request.WithContext(ctx)
		bearer := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
		if bearer == c.GetHeader("Authorization") || bearer == "" {
			c.AbortWithStatusJSON(401, gin.H{"error": "缺少插件 Token"})
			return
		}
		repo, err := s.Platform(ctx)
		if err != nil {
			c.AbortWithStatusJSON(503, gin.H{"error": "插件平台不可用"})
			return
		}
		id, err := repo.AuthenticatePlugin(ctx, bearer)
		if err != nil {
			c.AbortWithStatusJSON(401, gin.H{"error": "插件 Token 无效"})
			return
		}
		if requested := c.Query("plugin_id"); requested != "" && requested != id {
			c.AbortWithStatusJSON(403, gin.H{"error": "Token 仅限绑定的插件"})
			return
		}
		trace.RegisterSecret(bearer)
		p, err := repo.Plugin(ctx, id)
		if err != nil {
			pluginResult(c, nil, err)
			c.Abort()
			return
		}
		c.Set("granted_capabilities", p.GrantedCapabilities)
		c.Set("plugin_enabled", p.Enabled)
		c.Set("plugin_id", id)
		c.Set("plugin_repo", repo)
		c.Next()
	})
	registerLifeFeedAPI(api, s, wakeLifeFeed...)
	registerProfilePluginAPI(api, s)
	id := func(c *gin.Context) string { return c.GetString("plugin_id") }
	same := func(c *gin.Context, requested string) bool {
		if requested != "" && requested != id(c) {
			c.JSON(403, gin.H{"error": "Token 仅限绑定的插件"})
			return false
		}
		return true
	}
	api.POST("/register", func(c *gin.Context) {
		var in struct {
			store.ExternalManifest
			Manifest *store.ExternalManifest `json:"manifest"`
		}
		if !apiInput(c, &in) || !same(c, in.PluginID) {
			return
		}
		m := in.ExternalManifest
		if in.Manifest != nil {
			m = *in.Manifest
		}
		if !same(c, m.PluginID) {
			return
		}
		v, err := s.RegisterManifest(c.Request.Context(), id(c), m)
		pluginResult(c, v, err)
	})
	api.POST("/heartbeat", func(c *gin.Context) {
		var in struct {
			PluginID   string    `json:"plugin_id"`
			Status     string    `json:"status"`
			Summary    string    `json:"summary"`
			RecentLogs *[]string `json:"recent_logs"`
		}
		if !apiInput(c, &in) || !same(c, in.PluginID) {
			return
		}
		v, err := s.Sync(c.Request.Context(), id(c), in.Status, in.Summary, true, in.RecentLogs)
		pluginResult(c, v, err)
	})
	api.POST("/commands/:cid/finish", func(c *gin.Context) {
		var in struct {
			PluginID string `json:"plugin_id"`
			State    string `json:"state"`
			Result   string `json:"result"`
		}
		if !apiInput(c, &in) || !same(c, in.PluginID) {
			return
		}
		cid, err := strconv.ParseInt(c.Param("cid"), 10, 64)
		if err != nil || cid <= 0 || (in.State != "completed" && in.State != "failed") {
			c.JSON(400, gin.H{"error": "指令编号或状态无效"})
			return
		}
		repo := c.MustGet("plugin_repo").(pluginhost.PlatformRepository)
		pluginResult(c, gin.H{"saved": true}, repo.FinishPluginCommand(c.Request.Context(), id(c), cid, in.State, in.Result))
	})
	api.POST("/digest", func(c *gin.Context) {
		if !requireCap(c, "llm_digest") {
			return
		}
		if !c.GetBool("plugin_enabled") {
			pluginResult(c, nil, store.ErrPluginDisabled)
			return
		}
		_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(190 * time.Second))
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10)
		var in pluginhost.PluginDigestRequest
		raw, readErr := io.ReadAll(c.Request.Body)
		if readErr != nil || json.Unmarshal(raw, &in) != nil {
			c.JSON(400, gin.H{"error": "解析请求无效或超过 256 KiB"})
			return
		}
		if s.Digest == nil {
			c.JSON(503, gin.H{"error": "宿主解析模型不可用"})
			return
		}
		out, err := s.Digest(c.Request.Context(), in)
		pluginResult(c, out, err)
	})
	api.POST("/push", func(c *gin.Context) {
		if !requireCap(c, "push_forward") {
			return
		}
		rc := http.NewResponseController(c.Writer)
		_ = rc.SetReadDeadline(time.Now().Add(20 * time.Second))
		_ = rc.SetWriteDeadline(time.Now().Add(60 * time.Second))
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<20)
		var in struct {
			pluginhost.PluginPush
			PluginID string `json:"plugin_id"`
		}
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"error": "推送内容无效或超过 16 MiB"})
			return
		}
		if !same(c, in.PluginID) {
			return
		}
		v, err := s.Push(c.Request.Context(), id(c), in.PluginPush)
		pluginResult(c, v, err)
	})
	api.GET("/runs", func(c *gin.Context) {
		repo := c.MustGet("plugin_repo").(pluginhost.PlatformRepository)
		v, err := repo.Runs(c.Request.Context(), id(c))
		pluginResult(c, gin.H{"runs": v}, err)
	})
}

func requireCap(c *gin.Context, cap string) bool {
	caps, _ := c.Get("granted_capabilities")
	if values, ok := caps.([]string); ok {
		for _, v := range values {
			if v == cap {
				return true
			}
		}
	}
	c.AbortWithStatusJSON(403, gin.H{"error": "插件未获授权：" + cap})
	return false
}
