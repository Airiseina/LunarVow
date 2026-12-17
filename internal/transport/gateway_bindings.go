package transport

import (
	"context"
	"github.com/gin-gonic/gin"
	"lunarvow/internal/store"
	"time"
)

type bindingAdmin interface {
	GatewayBindings(context.Context, string, string, string) (map[string]any, error)
	ChangeGatewayBinding(context.Context, string, string, string, store.BindingInput) error
}

func registerGatewayBindings(g *gin.RouterGroup, a bindingAdmin, actor string) {
	g.GET("", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		v, err := a.GatewayBindings(ctx, c.Query("status"), c.Query("platform"), c.Query("qq_actor_id"))
		apiResult(c, v, err)
	})
	change := func(op string) gin.HandlerFunc {
		return func(c *gin.Context) {
			var in store.BindingInput
			if (op == "create" || op == "settings") && !apiInput(c, &in) {
				return
			}
			ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
			defer cancel()
			apiResult(c, gin.H{"saved": true}, a.ChangeGatewayBinding(ctx, c.Param("id"), op, actor, in))
		}
	}
	g.POST("", change("create"))
	for _, op := range []string{"approve", "reject", "revoke"} {
		g.POST("/:id/"+op, change(op))
	}
	g.PUT("/:id/settings", change("settings"))
}
