package transport

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/qq"
	"lunarvow/internal/store"
)

func pluginResult(c *gin.Context, value any, err error) {
	var upstream *pluginhost.PluginHTTPError
	switch {
	case errors.As(err, &upstream):
		c.JSON(502, gin.H{"error": upstream.Error()})
	case errors.Is(err, pluginhost.ErrPullReadDenied):
		c.JSON(403, gin.H{"error": err.Error()})
	case errors.Is(err, pluginhost.ErrRunnerUnavailable):
		c.JSON(503, gin.H{"error": err.Error()})
	case errors.Is(err, pluginhost.ErrLifeFeedDisabled), errors.Is(err, store.ErrPluginDisabled), errors.Is(err, store.ErrPluginOnline), errors.Is(err, store.ErrPluginConflict), errors.Is(err, store.ErrPluginBuiltin):
		c.JSON(409, gin.H{"error": err.Error()})
	case errors.Is(err, store.ErrPluginMissing):
		c.JSON(404, gin.H{"error": err.Error()})
	default:
		apiResult(c, value, err)
	}
}
func registerPluginAPI(admin *gin.RouterGroup, o Options, username string) {
	registerLifeFeedAdmin(admin, o)
	s := o.ExternalPlugins
	if s != nil {
		registerPluginPlatformAdmin(admin, s, o.Plugins, username)
	}
	open := func(c *gin.Context) pluginhost.ExternalRepository {
		if s == nil || s.Open == nil {
			c.JSON(503, gin.H{"error": "插件存储不可用"})
			return nil
		}
		repo, err := s.Open(c.Request.Context())
		if err != nil {
			apiResult(c, nil, err)
			return nil
		}
		return repo
	}
	admin.GET("/plugins", func(c *gin.Context) {
		builtin := []pluginhost.PluginInfo{}
		if o.Plugins != nil {
			v, err := o.Plugins.List(c.Request.Context())
			if err != nil {
				apiResult(c, nil, err)
				return
			}
			builtin = v
		}
		external := []store.ExternalPlugin{}
		if s != nil {
			repo := open(c)
			if repo == nil {
				return
			}
			v, err := repo.List(c.Request.Context())
			if err != nil {
				apiResult(c, nil, err)
				return
			}
			external = v
			if o.PluginStore != nil && o.PluginStore.Runner.Configured() {
				healthCtx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
				h, err := o.PluginStore.Runner.Health(healthCtx)
				cancel()
				if err == nil && h.OK {
					running := map[string]bool{}
					for _, rp := range h.Plugins {
						running[rp.PluginID] = rp.Status == "running"
					}
					for i := range external {
						if external[i].ManagedByRunner {
							external[i].Online = running[external[i].PluginID]
						}
					}
				}
			}
		}
		c.JSON(200, gin.H{"builtin": builtin, "external": external})
	})
	admin.POST("/plugins/register", func(c *gin.Context) {
		var m store.ExternalManifest
		if !apiInput(c, &m) {
			return
		}
		if err := pluginhost.ValidateExternalManifest(m); err != nil {
			apiResult(c, nil, err)
			return
		}
		if o.Plugins != nil {
			list, err := o.Plugins.List(c.Request.Context())
			if err != nil {
				apiResult(c, nil, err)
				return
			}
			for _, b := range list {
				if b.ID == m.PluginID {
					c.JSON(409, gin.H{"error": "插件 ID 已被内置插件使用"})
					return
				}
			}
		}
		repo := open(c)
		if repo == nil {
			return
		}
		enabled, err := repo.Register(c.Request.Context(), m)
		apiResult(c, gin.H{"plugin_id": m.PluginID, "enabled": enabled}, err)
	})
	admin.POST("/plugins/:id", func(c *gin.Context) {
		var in struct {
			Operation string `json:"operation"`
			PurgeData bool   `json:"purge_data"`
		}
		if !apiInput(c, &in) {
			return
		}
		id := c.Param("id")
		if o.Plugins != nil {
			list, err := o.Plugins.List(c.Request.Context())
			if err != nil {
				apiResult(c, nil, err)
				return
			}
			for _, b := range list {
				if b.ID == id {
					if in.Operation == "check" {
						v, err := o.Plugins.Check(c.Request.Context(), id)
						apiResult(c, v, err)
						return
					}
					if in.Operation != "enable" && in.Operation != "disable" {
						c.JSON(400, gin.H{"error": "未知操作"})
						return
					}
					apiResult(c, gin.H{"saved": true}, o.Plugins.SetEnabled(c.Request.Context(), id, in.Operation == "enable", username))
					return
				}
			}
		}
		if in.Operation != "enable" && in.Operation != "disable" && in.Operation != "delete" {
			c.JSON(400, gin.H{"error": "未知操作"})
			return
		}
		if o.PluginStore != nil {
			warning, err := o.PluginStore.Operate(c.Request.Context(), id, in.Operation, "admin:"+username, in.PurgeData || c.Query("purge_data") == "true")
			pluginResult(c, gin.H{"saved": true, "warning": warning}, err)
			return
		}
		repo := open(c)
		if repo == nil {
			return
		}
		err := repo.Operate(c.Request.Context(), id, in.Operation, "admin:"+username)
		if err == nil && in.Operation != "delete" {
			if _, ok := repo.(pluginhost.PlatformRepository); ok {
				err = s.SyncControl(c.Request.Context(), id)
			}
		}
		pluginResult(c, gin.H{"saved": true}, err)
	})
	admin.POST("/plugins/:id/recipients", func(c *gin.Context) {
		r := qq.PushRecipient{Enabled: true}
		if !apiInput(c, &r) {
			return
		}
		if err := (qq.ForwardRequest{Kind: r.Kind, TargetID: r.TargetID, FallbackText: "target"}).Validate(); err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		if s != nil && r.Kind == "dm" && r.TargetID == s.AdminID {
			c.JSON(400, gin.H{"error": "管理员已是必选推送目标"})
			return
		}
		repo := open(c)
		if repo == nil {
			return
		}
		pluginResult(c, gin.H{"saved": true}, repo.SaveRecipient(c.Request.Context(), c.Param("id"), r))
	})
	admin.DELETE("/plugins/:id/recipients/:rid", func(c *gin.Context) {
		rid, err := strconv.ParseInt(c.Param("rid"), 10, 64)
		if err != nil || rid <= 0 {
			c.JSON(400, gin.H{"error": "目标编号无效"})
			return
		}
		repo := open(c)
		if repo == nil {
			return
		}
		apiResult(c, gin.H{"saved": true}, repo.DeleteRecipient(c.Request.Context(), c.Param("id"), rid))
	})
	admin.POST("/plugins/:id/push", func(c *gin.Context) {
		rc := http.NewResponseController(c.Writer)
		_ = rc.SetReadDeadline(time.Now().Add(20 * time.Second))
		_ = rc.SetWriteDeadline(time.Now().Add(60 * time.Second))
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<20)
		var p pluginhost.PluginPush
		if c.ShouldBindJSON(&p) != nil {
			c.JSON(400, gin.H{"error": "推送内容无效或超过 16 MiB"})
			return
		}
		if !pluginhost.ValidPluginID(c.Param("id")) {
			c.JSON(400, gin.H{"error": "插件 ID 无效"})
			return
		}
		if s == nil {
			c.JSON(503, gin.H{"error": "插件推送不可用"})
			return
		}
		v, err := s.Push(c.Request.Context(), c.Param("id"), p)
		pluginResult(c, v, err)
	})
	admin.GET("/plugins/:id/runs", func(c *gin.Context) {
		repo := open(c)
		if repo == nil {
			return
		}
		v, err := repo.Runs(c.Request.Context(), c.Param("id"))
		apiResult(c, gin.H{"runs": v}, err)
	})
}
