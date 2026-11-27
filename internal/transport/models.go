package transport

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"lunarvow/internal/model"
	"lunarvow/internal/store"
	"lunarvow/web"
)

type ModelAdmin struct {
	Store     store.Models
	Gateway   *model.Gateway
	Providers []string
}
type modelPage struct {
	Active           model.Revision
	Revisions        []model.Revision
	Calls            []model.Record
	Roles, Providers []string
	CSRF, Notice     string
}

func registerModels(admin *gin.RouterGroup, a *ModelAdmin, username string) {
	csrf := rand.Text()
	admin.GET("/models", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		active, err := a.Gateway.Active(ctx)
		if err != nil {
			c.String(http.StatusServiceUnavailable, "模型配置暂不可用，请检查数据库迁移。")
			return
		}
		revisions, err := a.Store.Revisions(ctx)
		if err != nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		calls, err := a.Store.Calls(ctx)
		if err != nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		notice := map[string]string{"saved": "草稿已保存。", "probed": "探测通过，可以发布。", "active": "已切换生效版本。"}[c.Query("result")]
		var body bytes.Buffer
		if err = web.Models.Execute(&body, modelPage{active, revisions, calls, model.Roles, a.Providers, csrf, notice}); err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Data(http.StatusOK, "text/html; charset=utf-8", body.Bytes())
	})
	admin.POST("/models", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
		if err := c.Request.ParseForm(); err != nil {
			c.String(http.StatusBadRequest, "无效表单。")
			return
		}
		f := c.Request.PostForm
		if subtle.ConstantTimeCompare([]byte(f.Get("csrf")), []byte(csrf)) != 1 {
			c.String(http.StatusForbidden, "请刷新模型配置页后重试。")
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		defer cancel()
		actor := "admin:" + username
		result := ""
		switch f.Get("op") {
		case "draft":
			b := make(model.Bindings)
			for _, role := range model.Roles {
				if role == "vision" && (f.Get(role+"_provider") == "" || f.Get(role+"_provider") == "disabled") {
					b[role] = model.Target{Provider: "disabled"}
					continue
				}
				b[role] = model.Target{Provider: strings.TrimSpace(f.Get(role + "_provider")), Model: strings.TrimSpace(f.Get(role + "_model"))}
			}
			if !a.Gateway.Validate(b) {
				c.String(http.StatusBadRequest, "请使用已配置的供应商并填写有效模型名。")
				return
			}
			if _, err := a.Store.Draft(ctx, b, actor); err == nil {
				result = "saved"
			}
		case "publish", "probe", "rollback":
			id, err := strconv.ParseInt(f.Get("id"), 10, 64)
			op := f.Get("op")
			if err != nil || id < 0 || (id == 0 && op != "rollback") {
				c.String(http.StatusBadRequest, "无效版本号。")
				return
			}
			if id != 0 {
				revision, err := a.Store.Revision(ctx, id)
				if err != nil || !a.Gateway.Validate(revision.Bindings) {
					c.String(http.StatusConflict, "版本不可用，请检查当前 .env 的供应商。")
					return
				}
				if op == "probe" {
					seen := make(map[model.Target]bool)
					for _, r := range model.Roles {
						t := revision.Bindings[r]
						if (r == "vision" && t.Model == "") || seen[t] {
							continue
						}
						seen[t] = true
						if err := a.Gateway.Probe(ctx, revision, t, r); err != nil {
							c.String(http.StatusBadGateway, "探测未通过："+model.Code(err))
							return
						}
					}
					if err := a.Store.MarkProbed(ctx, id); err == nil {
						result = "probed"
					}
					break
				}
			}
			err = a.Store.Activate(ctx, id, actor)
			if errors.Is(err, store.ErrModelRevision) {
				c.String(http.StatusConflict, "请先完成探测。")
				return
			}
			if err == nil {
				result = "active"
			}
		default:
			c.String(http.StatusBadRequest, "未知操作。")
			return
		}
		if result == "" {
			c.String(http.StatusServiceUnavailable, "模型配置暂不可用，请稍后重试。")
			return
		}
		c.Redirect(http.StatusSeeOther, "/models?result="+result)
	})
}
