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

var libraryPage = template.Must(template.New("library").Parse(`<!doctype html><html lang="zh-CN"><meta charset="utf-8">
 <meta name="viewport" content="width=device-width,initial-scale=1"><title>资料库</title>
 <nav><a href="/">状态页</a></nav><h1>全局公开资料</h1>
 <p>指定好友的临时资料仅供该好友私聊使用。</p>
 <form action="/library" method="post" enctype="multipart/form-data">
 <input type="hidden" name="csrf" value="{{.CSRF}}">
 <input type="file" name="file" accept=".txt,.md,.markdown" required>
 <label>临时资料接收 QQ（留空导入全局） <input name="friend" inputmode="numeric"></label>
 <label><input name="external" type="checkbox" value="yes" checked>允许发送给聊天模型</label>
 <button>导入</button></form>
 <h2>公开事实</h2>
 <form action="/library/fact" method="post"><input type="hidden" name="csrf" value="{{.CSRF}}">
 <label>名称 <input name="key" required maxlength="50"></label><label>内容 <input name="body" maxlength="400"></label>
 <label><input name="external" type="checkbox" value="yes" checked>允许模型使用</label>
 <button>保存（内容留空则撤回）</button></form>
 <h2>文件</h2><ul>{{range .Rows}}<li>资料 {{.ID}} · {{.Name}} · {{if .External}}允许模型使用{{else}}仅本地{{end}}
 <form action="/library/delete" method="post"><input type="hidden" name="csrf" value="{{$.CSRF}}">
 <input type="hidden" name="id" value="{{.ID}}"><button>删除</button></form></li>{{else}}<li>暂无资料</li>{{end}}</ul></html>`))

func registerLibrary(admin *gin.RouterGroup, l *store.Library) {
	token := rand.Text()
	authorized := func(s string) bool { return subtle.ConstantTimeCompare([]byte(s), []byte(token)) == 1 }
	admin.POST("/library/fact", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
		if err := c.Request.ParseForm(); err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		if !authorized(c.Request.PostForm.Get("csrf")) {
			c.Status(http.StatusForbidden)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()
		if err := l.PublicFact(ctx, c.Request.PostForm.Get("key"), c.Request.PostForm.Get("body"), c.Request.PostForm.Get("external") == "yes"); err != nil {
			c.String(http.StatusBadRequest, "无法更新公开事实，请检查内容、QQ 账号和配额。")
			return
		}
		c.Redirect(http.StatusSeeOther, "/library")
	})
	admin.GET("/library", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		rows, err := l.List(ctx)
		if err != nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		c.Header("Content-Type", "text/html; charset=utf-8")
		_ = libraryPage.Execute(c.Writer, struct {
			CSRF string
			Rows []store.PublicArtifact
		}{token, rows})
	})
	admin.POST("/library", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 20<<10)
		if err := c.Request.ParseMultipartForm(20 << 10); err != nil {
			c.String(http.StatusBadRequest, "请上传不超过 16 KiB 的 TXT 或 Markdown。")
			return
		}
		defer c.Request.MultipartForm.RemoveAll()
		if !authorized(c.Request.PostForm.Get("csrf")) {
			c.Status(http.StatusForbidden)
			return
		}
		file, h, err := c.Request.FormFile("file")
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, (16<<10)+1))
		if err != nil || len(raw) > 16<<10 {
			c.Status(http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()
		body := strings.TrimPrefix(string(raw), "\ufeff")
		friend := strings.TrimSpace(c.Request.PostForm.Get("friend"))
		if friend != "" {
			id, err := l.ImportTemporary(ctx, friend, h.Filename, body, c.Request.PostForm.Get("external") == "yes")
			if err != nil {
				c.String(http.StatusBadRequest, "无法保存临时资料，请确认是已接入的好友私聊。")
				return
			}
			c.String(http.StatusCreated, "已保存临时资料 %d，允许模型使用时将按相关性带入该好友私聊。", id)
			return
		}
		if _, err = l.Import(ctx, h.Filename, body, c.Request.PostForm.Get("external") == "yes"); err != nil {
			c.String(http.StatusBadRequest, "无法导入，请确认文件格式、资料配额和已接入的 QQ 账号。")
			return
		}
		c.Redirect(http.StatusSeeOther, "/library")
	})
	admin.POST("/library/delete", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
		if err := c.Request.ParseForm(); err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		if !authorized(c.Request.PostForm.Get("csrf")) {
			c.Status(http.StatusForbidden)
			return
		}
		id, err := strconv.ParseInt(c.Request.PostForm.Get("id"), 10, 64)
		if err != nil || id < 1 {
			c.Status(http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()
		ok, err := l.Delete(ctx, id)
		if err != nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		if !ok {
			c.Status(http.StatusNotFound)
			return
		}
		c.Redirect(http.StatusSeeOther, "/library")
	})
}
