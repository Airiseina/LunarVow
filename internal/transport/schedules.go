package transport

import (
	"github.com/gin-gonic/gin"
	"lunarvow/internal/store"
	"net/http"
	"strconv"
)

func registerSchedules(admin *gin.RouterGroup, r *store.Relations, options ...Options) {
	if r == nil {
		return
	}
	admin.POST("/schedules/surf-now", func(c *gin.Context) {
		if len(options) == 0 || options[0].WakeSurf == nil || options[0].Search == nil || !options[0].Search.Configured() {
			c.JSON(400, gin.H{"error": "请先配置可用搜索源并启动后台任务"})
			return
		}
		options[0].WakeSurf()
		c.JSON(202, gin.H{"queued": true})
	})
	open := func(c *gin.Context) *store.QQStore {
		s := &store.QQStore{Pool: r.Pool, Account: r.Account}
		err := r.Pool.QueryRow(c.Request.Context(), `SELECT id::text FROM sources WHERE kind='qq_onebot11' AND account_id=$1 AND enabled`, r.Account).Scan(&s.SourceID)
		if err != nil {
			apiResult(c, nil, err)
			return nil
		}
		return s
	}
	admin.GET("/schedules", func(c *gin.Context) {
		s := open(c)
		if s == nil {
			return
		}
		rows, err := s.Schedules(c.Request.Context(), c.Query("kind"), c.Query("state"))
		if err != nil {
			apiResult(c, nil, err)
			return
		}
		cfg, err := s.ScheduleConfig(c.Request.Context())
		if err != nil {
			apiResult(c, nil, err)
			return
		}
		group, err := s.GroupOpenConfig(c.Request.Context())
		apiResult(c, gin.H{"schedules": rows, "config": cfg, "group_config": group}, err)
	})
	admin.POST("/schedules", func(c *gin.Context) {
		var in store.BotSchedule
		if !apiInput(c, &in) {
			return
		}
		s := open(c)
		if s == nil {
			return
		}
		id, err := s.AddSchedule(c.Request.Context(), in)
		apiResult(c, gin.H{"id": id}, err)
	})
	admin.POST("/schedules/:id/:action", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id < 1 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "日程编号无效"})
			return
		}
		s := open(c)
		if s == nil {
			return
		}
		apiResult(c, gin.H{"saved": true}, s.ScheduleAction(c.Request.Context(), id, c.Param("action")))
	})
	admin.POST("/schedules/config", func(c *gin.Context) {
		var in store.ScheduleConfig
		if !apiInput(c, &in) {
			return
		}
		s := open(c)
		if s == nil {
			return
		}
		apiResult(c, gin.H{"saved": true}, s.SaveScheduleConfig(c.Request.Context(), in))
	})
	admin.POST("/groups/open-config", func(c *gin.Context) {
		var in store.GroupOpenConfig
		if !apiInput(c, &in) {
			return
		}
		s := open(c)
		if s == nil {
			return
		}
		apiResult(c, gin.H{"saved": true}, s.SaveGroupOpenConfig(c.Request.Context(), in))
	})
	admin.POST("/groups/proactive", func(c *gin.Context) {
		var in struct {
			ID     string `json:"id"`
			Optout bool   `json:"proactive_optout"`
		}
		if !apiInput(c, &in) {
			return
		}
		apiResult(c, gin.H{"saved": true}, r.SetGroupProactive(c.Request.Context(), in.ID, in.Optout))
	})
}
