package transport

import (
	"fmt"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/store"
	"lunarvow/internal/worker/profile"
)

func registerProfilePluginAPI(api *gin.RouterGroup, s *pluginhost.ExternalService) {
	api.POST("/profile-actions", func(c *gin.Context) {
		if !requireCap(c, "profile_write") {
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<20)
		var in profile.Request
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"error": "动作内容无效或超过16 MiB"})
			return
		}
		id, err := s.RequestProfileAction(c.Request.Context(), c.GetString("plugin_id"), in)
		if err != nil {
			pluginResult(c, nil, err)
			return
		}
		c.JSON(202, gin.H{"action_id": id})
	})
}
func registerProfileAdmin(admin *gin.RouterGroup, r *store.Relations) {
	if r == nil {
		return
	}
	open := func(c *gin.Context) *store.QQStore {
		s := &store.QQStore{Pool: r.Pool, Account: r.Account, AdminID: r.QQAdminID}
		err := r.Pool.QueryRow(c.Request.Context(), `SELECT id::text FROM sources WHERE kind='qq_onebot11' AND account_id=$1 AND enabled`, r.Account).Scan(&s.SourceID)
		if err != nil {
			apiResult(c, nil, err)
			return nil
		}
		return s
	}
	admin.GET("/profile", func(c *gin.Context) {
		s := open(c)
		if s == nil {
			return
		}
		cfg, err := s.ProfileConfig(c.Request.Context())
		if err != nil {
			apiResult(c, nil, err)
			return
		}
		breakers, err := s.ProfileBreakers(c.Request.Context())
		if err != nil {
			apiResult(c, nil, err)
			return
		}
		actions, err := s.ProfileActions(c.Request.Context())
		apiResult(c, gin.H{"config": cfg, "breakers": breakers, "actions": actions}, err)
	})
	admin.PUT("/profile/config", func(c *gin.Context) {
		var in profile.Config
		if !apiInput(c, &in) {
			return
		}
		s := open(c)
		if s == nil {
			return
		}
		apiResult(c, gin.H{"saved": true}, s.SaveProfileConfig(c.Request.Context(), in))
	})
	admin.POST("/profile/breakers/:module/reset", func(c *gin.Context) {
		s := open(c)
		if s == nil {
			return
		}
		apiResult(c, gin.H{"saved": true}, s.ResetProfileBreaker(c.Request.Context(), c.Param("module")))
	})
	admin.POST("/profile/test", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<20)
		var in profile.Request
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"error": "测试内容无效"})
			return
		}
		s := open(c)
		if s == nil {
			return
		}
		id, err := s.TestProfile(c.Request.Context(), in)
		if err != nil {
			apiResult(c, nil, err)
			return
		}
		c.JSON(202, gin.H{"action_id": id})
	})
	admin.POST("/profile/assets", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, (2<<20)+(64<<10))
		if c.Request.ParseMultipartForm(2<<20) != nil {
			c.JSON(400, gin.H{"error": "请上传2 MiB以内的图片"})
			return
		}
		if c.Request.MultipartForm != nil {
			defer c.Request.MultipartForm.RemoveAll()
		}
		file, _, err := c.Request.FormFile("file")
		if err != nil {
			c.JSON(400, gin.H{"error": "请选择图片"})
			return
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, (2<<20)+1))
		if err != nil || len(data) > 2<<20 {
			c.JSON(400, gin.H{"error": "图片读取失败或超过2 MiB"})
			return
		}
		s := open(c)
		if s == nil {
			return
		}
		id, err := s.AddProfileAsset(c.Request.Context(), data)
		apiResult(c, gin.H{"asset_id": id, "file": fmt.Sprintf("profile-asset:%d", id)}, err)
	})
}
