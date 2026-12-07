package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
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

type profileAdminRepository interface {
	ProfileConfig(context.Context) (profile.Config, error)
	SaveProfileConfig(context.Context, profile.Config) error
	ProfileBreakers(context.Context) ([]profile.Breaker, error)
	ProfileActions(context.Context) ([]profile.Action, error)
	ResetProfileBreaker(context.Context, string) error
	TestProfile(context.Context, profile.Request) (int64, error)
	AddProfileAsset(context.Context, []byte) (int64, error)
	ProfileAssets(context.Context) ([]store.ProfileAsset, error)
	ProfileAssetImage(context.Context, int64) ([]byte, error)
	RecentQzoneFeeds(context.Context) ([]store.SeenQzoneFeed, error)
	DeleteProfileAsset(context.Context, int64) error
	CleanupProfileAssets(context.Context, bool) (int64, error)
}

func registerProfileAdmin(admin *gin.RouterGroup, r *store.Relations, wake ...func(string)) {
	if r == nil {
		return
	}
	open := func(c *gin.Context) profileAdminRepository {
		s := &store.QQStore{Pool: r.Pool, Account: r.Account, AdminID: r.QQAdminID}
		err := r.Pool.QueryRow(c.Request.Context(), `SELECT id::text FROM sources WHERE kind='qq_onebot11' AND account_id=$1 AND enabled`, r.Account).Scan(&s.SourceID)
		if err != nil {
			apiResult(c, nil, err)
			return nil
		}
		return s
	}
	var signal func(string)
	if len(wake) > 0 {
		signal = wake[0]
	}
	registerProfileRoutes(admin, open, signal)
}
func registerProfileRoutes(admin *gin.RouterGroup, open func(*gin.Context) profileAdminRepository, wake func(string)) {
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
		if err != nil {
			apiResult(c, nil, err)
			return
		}
		feeds, err := s.RecentQzoneFeeds(c.Request.Context())
		apiResult(c, gin.H{"config": cfg, "breakers": breakers, "actions": actions, "recent_feeds": feeds}, err)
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
		cfg, err := s.ProfileConfig(c.Request.Context())
		if err != nil {
			apiResult(c, nil, err)
			return
		}
		enabled, _, _ := cfg.Limits(in.Action)
		labels := map[string]string{"set_qq_avatar": "更换头像", "set_self_longnick": "更新个签", "set_qq_profile": "修改个人资料", "set_diy_online_status": "自定义在线状态", "set_qzone_profile": "修改空间资料", "send_qzone_msg": "发表说说", "get_qzone_feeds": "逛好友空间", "like_qzone": "点赞", "comment_qzone": "评论", "qzone_interact": "自主互动"}
		label, known := labels[in.Action]
		if !known {
			c.JSON(400, gin.H{"error": "测试动作无效"})
			return
		}
		if !enabled {
			c.JSON(400, gin.H{"error": "请先开启并保存“" + label + "”开关后再测试"})
			return
		}
		breakers, err := s.ProfileBreakers(c.Request.Context())
		if err != nil {
			apiResult(c, nil, err)
			return
		}
		for _, b := range breakers {
			if b.Module == profile.Module(in.Action) && b.State == "open" {
				c.JSON(400, gin.H{"error": "对应模块已熔断暂停，请先检查并手动恢复"})
				return
			}
		}
		if wake == nil {
			c.JSON(503, gin.H{"error": "形象后台任务尚未启动"})
			return
		}
		id, err := s.TestProfile(c.Request.Context(), in)
		if err != nil {
			apiResult(c, nil, err)
			return
		}
		wake(profile.Module(in.Action))
		c.JSON(202, gin.H{"action_id": id})
	})

	admin.DELETE("/profile/assets/:id", func(c *gin.Context) {
		id, e := strconv.ParseInt(c.Param("id"), 10, 64)
		if e != nil || id <= 0 {
			c.JSON(400, gin.H{"error": "素材编号无效"})
			return
		}
		s := open(c)
		if s == nil {
			return
		}
		apiResult(c, gin.H{"deleted": true}, s.DeleteProfileAsset(c.Request.Context(), id))
	})
	admin.POST("/profile/assets/cleanup", func(c *gin.Context) {
		s := open(c)
		if s == nil {
			return
		}
		n, e := s.CleanupProfileAssets(c.Request.Context(), true)
		apiResult(c, gin.H{"removed": n}, e)
	})
	admin.GET("/profile/assets", func(c *gin.Context) {
		s := open(c)
		if s == nil {
			return
		}
		assets, err := s.ProfileAssets(c.Request.Context())
		apiResult(c, gin.H{"assets": assets}, err)
	})
	admin.GET("/profile/assets/:id/image", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(400, gin.H{"error": "素材编号无效"})
			return
		}
		s := open(c)
		if s == nil {
			return
		}
		data, err := s.ProfileAssetImage(c.Request.Context(), id)
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(404, gin.H{"error": "素材不存在"})
			return
		}
		if err != nil {
			apiResult(c, nil, err)
			return
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(200, http.DetectContentType(data), data)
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
		switch http.DetectContentType(data) {
		case "image/jpeg", "image/png", "image/gif", "image/webp":
		default:
			c.JSON(400, gin.H{"error": "仅支持 JPG、PNG、GIF 或 WebP 图片"})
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
