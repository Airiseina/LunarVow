package transport

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/store"
)

func registerLifeFeedAPI(api *gin.RouterGroup, s *pluginhost.ExternalService, wakeLifeFeed ...func()) {
	api.POST("/life-feed", func(c *gin.Context) {
		if !requireCap(c, "life_feed") {
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<20)
		var in store.LifeFeed
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"error": "见闻内容无效或超过 4 MiB"})
			return
		}
		if in.PluginID != nil && *in.PluginID != "" && *in.PluginID != c.GetString("plugin_id") {
			c.JSON(403, gin.H{"error": "Token 仅限绑定的插件"})
			return
		}
		id, dup, err := s.ReportLifeFeed(c.Request.Context(), c.GetString("plugin_id"), in)
		if err != nil {
			pluginResult(c, nil, err)
			return
		}
		c.JSON(202, gin.H{"feed_id": id, "duplicate": dup})
		if len(wakeLifeFeed) > 0 && wakeLifeFeed[0] != nil {
			wakeLifeFeed[0]()
		}
	})
}
func registerLifeFeedAdmin(admin *gin.RouterGroup, o Options) {
	if o.ExternalPlugins == nil {
		return
	}
	open := func(c *gin.Context) pluginhost.LifeRepository {
		r, e := o.ExternalPlugins.Platform(c.Request.Context())
		if e != nil {
			pluginResult(c, nil, e)
			return nil
		}
		v, ok := r.(pluginhost.LifeRepository)
		if !ok {
			c.JSON(503, gin.H{"error": "见闻池不可用"})
		}
		return v
	}
	admin.POST("/life-feeds/summarize-now", func(c *gin.Context) {
		if o.WakeLifeFeed == nil {
			c.JSON(503, gin.H{"error": "见闻后台任务尚未启动"})
			return
		}
		r := open(c)
		if r == nil {
			return
		}
		cfg, err := r.LifeConfig(c.Request.Context())
		if err != nil {
			pluginResult(c, nil, err)
			return
		}
		if !cfg.Enabled {
			c.JSON(400, gin.H{"error": "请先开启并保存见闻收集后再总结"})
			return
		}
		o.WakeLifeFeed()
		c.JSON(202, gin.H{"queued": true})
	})
	admin.GET("/life-feeds", func(c *gin.Context) {
		r := open(c)
		if r == nil {
			return
		}
		cfg, e := r.LifeConfig(c.Request.Context())
		if e != nil {
			pluginResult(c, nil, e)
			return
		}
		rows, e := r.LifeFeeds(c.Request.Context())
		pluginResult(c, gin.H{"config": cfg, "feeds": rows}, e)
	})
	admin.PUT("/life-feeds/config", func(c *gin.Context) {
		var cfg store.LifeFeedConfig
		if !apiInput(c, &cfg) {
			return
		}
		r := open(c)
		if r == nil {
			return
		}
		pluginResult(c, gin.H{"saved": true}, r.SaveLifeConfig(c.Request.Context(), cfg))
	})
	admin.POST("/life-feeds/test-url", func(c *gin.Context) {
		if o.TestSurfURL == nil {
			c.JSON(503, gin.H{"error": "网页抓图测试服务暂不可用"})
			return
		}
		var in struct {
			URL string `json:"url"`
		}
		if !apiInput(c, &in) {
			return
		}
		report, err := o.TestSurfURL(c.Request.Context(), in.URL)
		pluginResult(c, report, err)
	})
	admin.POST("/life-feeds/:id/:action", func(c *gin.Context) {
		r := open(c)
		if r == nil {
			return
		}
		id, e := strconv.ParseInt(c.Param("id"), 10, 64)
		if e != nil || id < 1 {
			c.JSON(400, gin.H{"error": "见闻编号无效"})
			return
		}
		if c.Param("action") == "harvest-images" {
			if o.HarvestFeedImages == nil {
				c.JSON(503, gin.H{"error": "见闻抓图服务暂不可用"})
				return
			}
			report, err := o.HarvestFeedImages(c.Request.Context(), id)
			pluginResult(c, report, err)
			return
		}
		if c.Param("action") != "promote" {
			err := r.LifeFeedAction(c.Request.Context(), id, c.Param("action"))
			if err == nil && c.Param("action") == "retry" && o.WakeLifeFeed != nil {
				o.WakeLifeFeed()
			}
			pluginResult(c, gin.H{"saved": true}, err)
			return
		}
		if o.Library == nil {
			c.JSON(503, gin.H{"error": "知识库不可用"})
			return
		}
		f, e := r.LifeFeed(c.Request.Context(), id)
		if e != nil {
			pluginResult(c, nil, e)
			return
		}
		artifact, e := o.Library.PromoteLifeFeed(c.Request.Context(), f.SourceID, id)
		pluginResult(c, gin.H{"artifact_id": artifact}, e)
	})
}
