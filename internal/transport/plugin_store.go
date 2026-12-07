package transport

import (
	"net/url"
	"strconv"

	"github.com/gin-gonic/gin"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/store"
)

func registerPluginStoreAPI(admin *gin.RouterGroup, s *pluginhost.StoreService, username string) {
	available := func(c *gin.Context) bool {
		if s == nil {
			c.JSON(503, gin.H{"error": "插件商店不可用"})
			return false
		}
		return true
	}
	rid := func(c *gin.Context) (int64, bool) {
		id, e := strconv.ParseInt(c.Param("rid"), 10, 64)
		if e != nil || id <= 0 {
			c.JSON(400, gin.H{"error": "源 ID 无效"})
			return 0, false
		}
		return id, true
	}
	admin.GET("/plugin-store/registries", func(c *gin.Context) {
		if !available(c) {
			return
		}
		v, e := s.Registries.ListRegistries(c.Request.Context())
		pluginResult(c, gin.H{"registries": v}, e)
	})
	admin.POST("/plugin-store/registries", func(c *gin.Context) {
		if !available(c) {
			return
		}
		in := store.PluginRegistry{Enabled: true}
		if !apiInput(c, &in) {
			return
		}
		if e := pluginhost.ValidateRegistry(in); e != nil {
			pluginResult(c, nil, e)
			return
		}
		v, e := s.Registries.CreateRegistry(c.Request.Context(), in)
		pluginResult(c, v, e)
	})
	admin.PUT("/plugin-store/registries/:rid", func(c *gin.Context) {
		if !available(c) {
			return
		}
		id, ok := rid(c)
		if !ok {
			return
		}
		var in store.PluginRegistry
		if !apiInput(c, &in) {
			return
		}
		in.ID = id
		if e := pluginhost.ValidateRegistry(in); e != nil {
			pluginResult(c, nil, e)
			return
		}
		v, e := s.Registries.UpdateRegistry(c.Request.Context(), in)
		pluginResult(c, v, e)
	})
	admin.DELETE("/plugin-store/registries/:rid", func(c *gin.Context) {
		if !available(c) {
			return
		}
		id, ok := rid(c)
		if !ok {
			return
		}
		pluginResult(c, gin.H{"saved": true}, s.Registries.DeleteRegistry(c.Request.Context(), id))
	})
	admin.POST("/plugin-store/sync", func(c *gin.Context) {
		if !available(c) {
			return
		}
		var in struct {
			RegistryID int64 `json:"registry_id"`
		}
		if !apiInput(c, &in) {
			return
		}
		v, e := s.Sync(c.Request.Context(), in.RegistryID)
		pluginResult(c, gin.H{"results": v}, e)
	})
	admin.GET("/plugin-store/catalog", func(c *gin.Context) {
		if !available(c) {
			return
		}
		v, e := s.Catalog(c.Request.Context())
		pluginResult(c, v, e)
	})
	admin.POST("/plugin-store/prepare", func(c *gin.Context) {
		if !available(c) {
			return
		}
		var in pluginhost.PrepareInstall
		if !apiInput(c, &in) {
			return
		}
		v, e := s.PrepareStoreInstall(c.Request.Context(), in)
		pluginResult(c, v, e)
	})
	admin.POST("/plugin-store/confirm", func(c *gin.Context) {
		if !available(c) {
			return
		}
		var in pluginhost.ConfirmInstall
		if !apiInput(c, &in) {
			return
		}
		scheme := "http"
		if c.Request.TLS != nil {
			scheme = "https"
		}
		in.BotURL = (&url.URL{Scheme: scheme, Host: c.Request.Host}).String()
		in.Actor = "admin:" + username
		v, e := s.ConfirmStoreInstall(c.Request.Context(), in)
		pluginResult(c, v, e)
	})
	admin.POST("/plugins/:id/upgrade", func(c *gin.Context) {
		if !available(c) {
			return
		}
		v, e := s.Upgrade(c.Request.Context(), c.Param("id"), "admin:"+username)
		pluginResult(c, v, e)
	})
	admin.GET("/plugins/:id/runner-logs", func(c *gin.Context) {
		if !available(c) {
			return
		}
		v, e := s.Runner.Logs(c.Request.Context(), c.Param("id"))
		pluginResult(c, v, e)
	})
}
