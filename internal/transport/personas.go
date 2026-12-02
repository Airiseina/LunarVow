package transport

import (
	"github.com/gin-gonic/gin"
	"lunarvow/internal/prompt"
	"lunarvow/internal/store"
)

func registerPersonas(admin *gin.RouterGroup, s *store.Personas, actor string) {
	admin.GET("/personas", func(c *gin.Context) {
		list, err := s.List(c.Request.Context())
		active := ""
		for _, p := range list {
			if p.IsActive {
				active = p.ID
			}
		}
		apiResult(c, gin.H{"personas": list, "active_id": active, "default": prompt.DefaultPersona()}, err)
	})
	admin.POST("/personas", func(c *gin.Context) {
		var p store.Persona
		if !apiInput(c, &p) {
			return
		}
		apiResult(c, gin.H{"saved": true}, s.Save(c.Request.Context(), p, actor))
	})
	admin.POST("/personas/:id/activate", func(c *gin.Context) {
		apiResult(c, gin.H{"activated": true}, s.Activate(c.Request.Context(), c.Param("id"), actor))
	})
	admin.DELETE("/personas/:id", func(c *gin.Context) {
		apiResult(c, gin.H{"deleted": true}, s.Delete(c.Request.Context(), c.Param("id"), actor))
	})
}
