package transport

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"lunarvow/internal/model"
	"lunarvow/internal/store"
)

type modelRevisionDeleter interface {
	DeleteRevision(context.Context, int64, string) error
}

func registerModelRevisionDelete(admin *gin.RouterGroup, revisions modelRevisionDeleter, actor string) {
	admin.DELETE("/models/revisions/:id", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(400, gin.H{"error": "版本编号须为正整数"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		err = revisions.DeleteRevision(ctx, id, actor)
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(404, gin.H{"error": "版本不存在"})
			return
		}
		apiResult(c, gin.H{"deleted": true}, err)
	})
}

// ModelAdmin exposes binding revisions and independent connectivity probes.
type ModelAdmin struct {
	Store     store.Models
	Gateway   *model.Gateway
	Providers []string
	Sources   *store.Providers
}
