package transport

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"lunarvow/internal/model"
	"lunarvow/internal/pluginhost"
	"lunarvow/sdk"
	"lunarvow/web"
)

type pluginsPage struct {
	CSRF, Error string
	Plugins     []pluginhost.PluginInfo
	Runs        int64
}

func registerPlugins(admin *gin.RouterGroup, service *pluginhost.Service, username string) {
	token := rand.Text()
	render := func(c *gin.Context, status int, runs int64, message string) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		list, err := service.List(ctx)
		if err != nil {
			status, message = http.StatusServiceUnavailable, "暂时无法读取插件状态，请检查数据库迁移和连接。"
		}
		c.Header("Content-Type", "text/html; charset=utf-8")
		c.Status(status)
		_ = web.Plugins.Execute(c.Writer, pluginsPage{CSRF: token, Error: message, Plugins: list, Runs: runs})
	}
	admin.GET("/plugins", func(c *gin.Context) {
		render(c, http.StatusOK, 0, "")
	})
	admin.POST("/plugins", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2048)
		if err := c.Request.ParseForm(); err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		form := c.Request.PostForm
		if subtle.ConstantTimeCompare([]byte(form.Get("csrf")), []byte(token)) != 1 {
			c.String(http.StatusForbidden, "请刷新插件管理页后重试。")
			return
		}
		id, operation := form.Get("id"), form.Get("operation")
		if operation == "check" {
			result, err := service.Check(c.Request.Context(), id)
			status, message := pluginStatus(err)
			render(c, status, result.Runs, message)
			return
		}
		if operation != "enable" && operation != "disable" {
			c.Status(http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		err := service.SetEnabled(ctx, id, operation == "enable", username)
		cancel()
		if err != nil {
			status, message := pluginStatus(err)
			render(c, status, 0, message)
			return
		}
		c.Redirect(http.StatusSeeOther, "/plugins")
	})
}

func pluginStatus(err error) (int, string) {
	if err == nil {
		return http.StatusOK, ""
	}
	var failure sdk.Error
	if errors.As(err, &failure) {
		switch failure.Code {
		case "plugin_not_found":
			return http.StatusNotFound, "当前版本中没有该内置插件。"
		case "not_enabled":
			return http.StatusConflict, "插件已停用。启用后可以运行自检。"
		case "state_conflict":
			return http.StatusConflict, "另一次自检已更新插件状态，请重试。"
		default:
			return http.StatusInternalServerError, "自检失败，插件返回了异常状态。"
		}
	}
	var provider model.Failure
	if errors.As(err, &provider) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return http.StatusServiceUnavailable, "自检未完成，请核对插件状态和模型调用记录。错误码为 " + model.Code(err) + "。"
	}
	return http.StatusServiceUnavailable, "暂时无法操作插件，请检查数据库状态后重试。"
}
