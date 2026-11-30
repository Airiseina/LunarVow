package transport

import (
	"github.com/gin-gonic/gin"
	"lunarvow/internal/store"
)

func registerProviders(admin *gin.RouterGroup, p *store.Providers) {
	admin.GET("/providers", func(c *gin.Context) { value, err := p.List(c.Request.Context()); apiResult(c, value, err) })
	admin.POST("/providers", func(c *gin.Context) {
		var in struct {
			Name    string `json:"name"`
			BaseURL string `json:"base_url"`
			Key     string `json:"api_key"`
			Enabled *bool  `json:"enabled"`
		}
		if !apiInput(c, &in) {
			return
		}
		enabled := true
		if in.Enabled != nil {
			enabled = *in.Enabled
		}
		apiResult(c, gin.H{"saved": true}, p.Save(c.Request.Context(), in.Name, in.BaseURL, in.Key, enabled))
	})
	remove := func(c *gin.Context) {
		name := c.Query("name")
		if name == "" {
			name = c.Param("name")
		}
		apiResult(c, gin.H{"deleted": true}, p.Delete(c.Request.Context(), name))
	}
	admin.DELETE("/providers", remove)
	admin.DELETE("/providers/:name", remove)
}
