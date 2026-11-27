package transport

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"html/template"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"lunarvow/internal/store"
)

var stickersPage = template.Must(template.New("stickers").Parse(`<!doctype html><html lang="zh-CN"><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>表情库</title>
<nav><a href="/">状态页</a> · <a href="/library">资料库</a></nav>
<h1>表情库</h1>
<h2>会话设置</h2>
<form method="post" action="/stickers/scope">
<input type="hidden" name="csrf" value="{{.Token}}">
<label>会话 <select name="kind"><option value="group">群聊</option><option value="dm">私聊</option></select></label>
<label>群号或好友 QQ <input name="target" required inputmode="numeric"></label>
<label><input type="checkbox" name="collect" value="yes">收录本会话的表情和图片候选</label>
<label><input type="checkbox" name="send" value="yes" checked>发送应景表情</label>
<button>保存会话设置</button>
</form>
<h2>上传素材</h2>
<form method="post" action="/stickers/upload" enctype="multipart/form-data">
<input type="hidden" name="csrf" value="{{.Token}}">
<label>素材 <input type="file" name="file" accept="image/png,image/jpeg,image/gif" required></label>
<label>来源 <select name="kind"><option value="dm">好友私聊</option><option value="group">群聊</option><option value="public">通用素材</option></select></label>
<label>群号或好友 QQ（公开留空） <input name="target" inputmode="numeric"></label>
<label>标签 <select name="tag">{{range .Tags}}<option>{{.}}</option>{{end}}</select></label>
<button>上传</button>
</form>
<h2>素材记录</h2>
<ul>{{range .Rows}}<li>{{.ID}} · {{.Scope}} · {{.Kind}} · {{.Tag}} · {{.State}}
{{if .HasImage}}<img src="/stickers/{{.ID}}/image" alt="{{.Tag}}" loading="lazy" width="128" style="max-height:128px;object-fit:contain">{{end}}
{{if .VisionState}} · 视觉 {{.VisionState}}{{if .Suggestion}} · 建议 {{.Suggestion}}{{end}}{{end}}
{{if ne .State "revoked"}}<form method="post" action="/stickers/update">
<input type="hidden" name="csrf" value="{{$.Token}}"><input type="hidden" name="id" value="{{.ID}}">
<label>标签 <select name="tag">{{range $.Tags}}<option>{{.}}</option>{{end}}</select></label>
<button name="command" value="tag">更新标签</button><button name="command" value="revoke">撤回素材</button>
</form>{{end}}</li>{{else}}<li>暂无素材</li>{{end}}</ul></html>`))

func registerStickers(admin *gin.RouterGroup, library *store.Library) {
	token := rand.Text()
	admin.GET("/stickers", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()
		rows, err := library.Stickers(ctx)
		if err != nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		c.Header("Content-Type", "text/html; charset=utf-8")
		c.Header("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		_ = stickersPage.Execute(c.Writer, struct {
			Token string
			Rows  []store.Sticker
			Tags  []string
		}{token, rows, store.StickerTags})
	})
	admin.GET("/stickers/:id/image", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id < 1 {
			c.Status(http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()
		raw, err := library.StickerPreview(ctx, id)
		if err != nil {
			c.Status(http.StatusNotFound)
			return
		}
		c.Data(http.StatusOK, http.DetectContentType(raw), raw)
	})
	uploadSlot := make(chan struct{}, 1)
	admin.POST("/stickers/:operation", func(c *gin.Context) {
		op := c.Param("operation")
		if op == "upload" {
			select {
			case uploadSlot <- struct{}{}:
				defer func() { <-uploadSlot }()
			default:
				c.String(http.StatusTooManyRequests, "有一张图片正在处理，请稍后再试。")
				return
			}
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, store.MaxStickerBytes+(64<<10))
			if err := c.Request.ParseMultipartForm(store.MaxStickerBytes); err != nil {
				c.String(http.StatusBadRequest, "请选择不超过 5 MiB 的图片。")
				return
			}
			defer c.Request.MultipartForm.RemoveAll()
		} else {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2048)
			if err := c.Request.ParseForm(); err != nil {
				c.Status(http.StatusBadRequest)
				return
			}
		}
		form := c.Request.PostForm
		if subtle.ConstantTimeCompare([]byte(form.Get("csrf")), []byte(token)) != 1 {
			c.Status(http.StatusForbidden)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
		defer cancel()
		target := strings.TrimSpace(form.Get("target"))
		err := store.ErrSticker
		switch op {
		case "scope":
			err = library.SetStickerScope(ctx, form.Get("kind"), target, form.Get("collect") == "yes", form.Get("send") == "yes")
		case "update":
			id, parseErr := strconv.ParseInt(form.Get("id"), 10, 64)
			command := form.Get("command")
			if parseErr == nil && id > 0 && (command == "tag" || command == "revoke") {
				err = library.UpdateSticker(ctx, id, form.Get("tag"), command == "revoke")
			}
		case "upload":
			file, _, fileErr := c.Request.FormFile("file")
			if fileErr == nil {
				defer file.Close()
				raw, readErr := io.ReadAll(io.LimitReader(file, store.MaxStickerBytes+1))
				if readErr == nil {
					err = library.ImportSticker(ctx, form.Get("kind"), target, form.Get("tag"), raw, true)
				}
			}
		}
		if err != nil {
			c.String(http.StatusBadRequest, "保存失败，请检查会话、标签和文件大小。")
			return
		}
		c.Redirect(http.StatusSeeOther, "/stickers")
	})
}
