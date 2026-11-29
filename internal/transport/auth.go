package transport

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type adminSession struct {
	CSRF    string
	Expires time.Time
}
type adminAuth struct {
	user, password [32]byte
	mu             sync.Mutex
	sessions       map[string]adminSession
	basicCSRF      string
}

func newAdminAuth(user, password string) *adminAuth {
	return &adminAuth{user: sha256.Sum256([]byte(user)), password: sha256.Sum256([]byte(password)), sessions: map[string]adminSession{}, basicCSRF: rand.Text()}
}
func (a *adminAuth) matches(user, password string) bool {
	u, p := sha256.Sum256([]byte(user)), sha256.Sum256([]byte(password))
	return subtle.ConstantTimeCompare(u[:], a.user[:])&subtle.ConstantTimeCompare(p[:], a.password[:]) == 1
}
func (a *adminAuth) credentials(c *gin.Context) (string, bool) {
	if user, password, ok := c.Request.BasicAuth(); ok && a.matches(user, password) {
		return a.basicCSRF, true
	}
	id, err := c.Cookie("lunarvow_session")
	if err != nil {
		return "", false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[id]
	if !ok || time.Now().After(s.Expires) {
		delete(a.sessions, id)
		return "", false
	}
	return s.CSRF, true
}
func (a *adminAuth) protect(c *gin.Context) {
	token, ok := a.credentials(c)
	if !ok {
		c.Header("WWW-Authenticate", `Basic realm="LunarVow", charset="UTF-8"`)
		c.AbortWithStatusJSON(401, gin.H{"error": "请先登录"})
		return
	}
	if c.Request.Method != "GET" && c.Request.Method != "HEAD" && c.Request.Method != "OPTIONS" && subtle.ConstantTimeCompare([]byte(token), []byte(c.GetHeader("X-CSRF-Token"))) != 1 {
		c.AbortWithStatusJSON(403, gin.H{"error": "CSRF 校验失败，请刷新登录状态"})
		return
	}
	c.Next()
}
func (a *adminAuth) routes(r *gin.Engine) {
	r.POST("/api/auth/login", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
		var input struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if c.ShouldBindJSON(&input) != nil {
			c.JSON(400, gin.H{"error": "请输入用户名与密码"})
			return
		}
		if !a.matches(input.Username, input.Password) {
			c.JSON(401, gin.H{"error": "用户名或密码不正确"})
			return
		}
		id, csrf := rand.Text(), rand.Text()
		a.mu.Lock()
		for key, s := range a.sessions {
			if time.Now().After(s.Expires) {
				delete(a.sessions, key)
			}
		}
		a.sessions[id] = adminSession{csrf, time.Now().Add(12 * time.Hour)}
		a.mu.Unlock()
		http.SetCookie(c.Writer, &http.Cookie{Name: "lunarvow_session", Value: id, Path: "/", HttpOnly: true, Secure: c.Request.TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: 43200})
		c.JSON(200, gin.H{"authenticated": true, "csrf_token": csrf})
	})
	r.GET("/api/auth/session", func(c *gin.Context) {
		token, ok := a.credentials(c)
		if !ok {
			c.JSON(401, gin.H{"authenticated": false})
			return
		}
		c.JSON(200, gin.H{"authenticated": true, "csrf_token": token})
	})
	r.POST("/api/auth/logout", a.protect, func(c *gin.Context) {
		id, _ := c.Cookie("lunarvow_session")
		a.mu.Lock()
		delete(a.sessions, id)
		a.mu.Unlock()
		http.SetCookie(c.Writer, &http.Cookie{Name: "lunarvow_session", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		c.JSON(200, gin.H{"authenticated": false})
	})
}
