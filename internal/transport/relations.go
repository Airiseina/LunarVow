package transport

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"lunarvow/internal/store"
	"lunarvow/web"
)

type scoreField struct {
	ID, Score string
}

type relationsPage struct {
	CSRF, Kind, Target, Notice, Error string
	Available                         bool
	Friend, Group                     scoreField
	Friends                           []store.FriendScore
	Groups                            []store.GroupScore
}

func registerRelations(admin *gin.RouterGroup, scores *store.Relations, username string) {
	token := rand.Text()
	render := func(c *gin.Context, status int, kind, id, message string, saved bool) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()
		page := relationsPage{CSRF: token, Kind: kind, Target: id, Error: message}
		if kind == "friend" {
			page.Friend.ID = id
		} else if kind == "group" {
			page.Group.ID = id
		}
		available, err := scores.Available(ctx)
		page.Available = available
		if err == nil && available {
			page.Friends, err = scores.Friends(ctx, page.Friend.ID)
			if err == nil {
				page.Groups, err = scores.Groups(ctx, page.Group.ID)
			}
		}
		if err != nil {
			page.Available = false
			page.Error = "目前无法读取好感分。请检查数据库状态后重试。"
			status = http.StatusServiceUnavailable
		}
		for _, friend := range page.Friends {
			if friend.ID == page.Friend.ID {
				page.Friend.Score = strconv.Itoa(friend.Score)
				break
			}
		}
		for _, group := range page.Groups {
			if group.ID == page.Group.ID {
				page.Group.Score = strconv.Itoa(group.Score)
				break
			}
		}
		if saved && (page.Friend.Score != "" || page.Group.Score != "") {
			page.Notice = "好感分已保存。"
		} else if page.Available && page.Error == "" && id != "" && page.Friend.Score == "" && page.Group.Score == "" {
			page.Notice = "还没有该号码的记录。新好友初始 5 分，新群从 5 分起按熟悉好友占比加分。"
		}
		c.Header("Content-Type", "text/html; charset=utf-8")
		c.Status(status)
		_ = web.Relations.Execute(c.Writer, page)
	}
	admin.GET("/relations", func(c *gin.Context) {
		kind, id := c.Query("kind"), strings.TrimSpace(c.Query("id"))
		if id != "" {
			n, err := strconv.ParseInt(id, 10, 64)
			if (kind != "friend" && kind != "group") || err != nil || n <= 0 || strconv.FormatInt(n, 10) != id {
				render(c, http.StatusBadRequest, "", "", "请输入有效的好友 QQ 号或群号。", false)
				return
			}
		}
		render(c, http.StatusOK, kind, id, "", c.Query("saved") == "1")
	})
	admin.POST("/relations", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2048)
		if err := c.Request.ParseForm(); err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		form := c.Request.PostForm
		if subtle.ConstantTimeCompare([]byte(form.Get("csrf")), []byte(token)) != 1 {
			c.String(http.StatusForbidden, "请刷新好感度管理页后重试。")
			return
		}
		kind, id := form.Get("kind"), strings.TrimSpace(form.Get("id"))
		score, err := strconv.Atoi(strings.TrimSpace(form.Get("score")))
		if err != nil {
			render(c, http.StatusBadRequest, kind, id, "请填写整数分数。", false)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		err = scores.SetScore(ctx, kind, id, score, username)
		cancel()
		switch {
		case errors.Is(err, store.ErrRelationInput):
			render(c, http.StatusBadRequest, kind, id, "请核对号码和分数范围。机器人和管理员账号不使用普通好友分。", false)
		case errors.Is(err, store.ErrRelationSource):
			render(c, http.StatusConflict, kind, id, "当前 QQ 账号尚未接入。", false)
		case err != nil:
			render(c, http.StatusServiceUnavailable, kind, id, "保存失败，请检查数据库状态后重试。", false)
		default:
			query := url.Values{"kind": {kind}, "id": {id}, "saved": {"1"}}
			c.Redirect(http.StatusSeeOther, "/relations?"+query.Encode()+"#"+kind)
		}
	})
}
