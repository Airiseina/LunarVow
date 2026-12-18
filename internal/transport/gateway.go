package transport

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"lunarvow/internal/gateway"
	"lunarvow/internal/scheduler"
	"lunarvow/internal/store"
)

type gatewayAdminStore interface {
	ListGatewayRecentActivity(context.Context, string, int) (store.GatewayRecentActivity, error)
	ListGatewayPlatforms(context.Context) ([]store.GatewayPlatform, error)
	GetGatewayPlatformByID(context.Context, string) (store.GatewayPlatform, error)
	CreateGatewayPlatform(context.Context, store.GatewayPlatform, string) (store.GatewayPlatform, error)
	RotateGatewayPlatformToken(context.Context, string, string) error
	UpdateGatewayPlatformGrants(context.Context, string, []string, bool) error
	UpdateGatewayPlatformSettings(context.Context, string, store.GatewayPlatformSettings, *string) error
	DisableGatewayPlatform(context.Context, string) error
}

type GatewayAdmin struct {
	SendQQVideo     func(context.Context, string, string, gateway.VideoRef, string, string) error
	Store           gatewayAdminStore
	VideoSummarizer gateway.VideoSummarizer
	Hub             interface {
		GetHealth(context.Context, string) (json.RawMessage, error)
		GetSelfInfo(context.Context, string) (json.RawMessage, error)
		GetRelation(context.Context, string, string) (json.RawMessage, error)
		VerifyDMReplied(context.Context, string, gateway.ReplyTarget) (json.RawMessage, error)
		GetVideoComments(context.Context, string, string, string) (json.RawMessage, error)
		GetVideoDanmaku(context.Context, string, string, string) (json.RawMessage, error)
		InspectVideoBySource(context.Context, string, gateway.VideoRef) (gateway.InspectEvidence, error)
		GetDelivery(context.Context, string, string, string) (gateway.OutboundResult, error)
		SendDM(context.Context, string, gateway.OutboundRequest) (gateway.OutboundResult, error)
		OnlineStatus(string) bool
		Disconnect(string, string) error
		RefreshGrants(context.Context, string) error
		ResetCircuit(context.Context, string, string, int64) error
	}
	BrowseNow func(context.Context, string) (scheduler.GatewayBrowseSummary, error)
}

type gatewayRow struct {
	store.GatewayPlatform
	Effective []string `json:"effective_capabilities"`
}

func (a *GatewayAdmin) row(p store.GatewayPlatform) gatewayRow {
	p.Online = a.Hub.OnlineStatus(p.SourceID)
	return gatewayRow{p, gateway.IntersectCapabilities(p.AdvertisedCapabilities, p.GrantedCapabilities)}
}

func newGatewayToken() string {
	var b [32]byte
	rand.Read(b[:])
	return "lvgw_" + hex.EncodeToString(b[:])
}

var gatewaySlug = regexp.MustCompile("^[a-z0-9_-]{2,32}$")

func registerGatewayAdmin(admin *gin.RouterGroup, a *GatewayAdmin) {
	if a == nil {
		return
	}
	g := admin.Group("/gateway/platforms")
	g.GET("", func(c *gin.Context) {
		platforms, err := a.Store.ListGatewayPlatforms(c.Request.Context())
		rows := make([]gatewayRow, 0, len(platforms))
		for _, p := range platforms {
			rows = append(rows, a.row(p))
		}
		apiResult(c, gin.H{"platforms": rows}, err)
	})
	g.POST("", func(c *gin.Context) {
		var in struct {
			Platform    string `json:"platform"`
			Protocol    string `json:"protocol"`
			AccountID   string `json:"account_id"`
			DisplayName string `json:"display_name"`
		}
		if !apiInput(c, &in) {
			return
		}
		in.AccountID = strings.TrimSpace(in.AccountID)
		if !gatewaySlug.MatchString(in.Platform) || (in.Protocol != "bilicat.v1" && in.Protocol != "channel.v1") || in.AccountID == "" {
			c.JSON(400, gin.H{"error": "请检查平台标识、协议和账号"})
			return
		}
		token := newGatewayToken()
		p, err := a.Store.CreateGatewayPlatform(c.Request.Context(), store.GatewayPlatform{Platform: in.Platform, Protocol: in.Protocol, AccountID: in.AccountID, DisplayName: strings.TrimSpace(in.DisplayName)}, token)
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			c.JSON(409, gin.H{"error": "该平台账号已接入，请在原记录中轮换 Token"})
			return
		}
		c.Header("Cache-Control", "no-store")
		apiResult(c, gin.H{"platform": a.row(p), "token": token}, err)
	})
	withPlatform := func(fn func(*gin.Context, context.Context, store.GatewayPlatform)) gin.HandlerFunc {
		return func(c *gin.Context) {
			ctx := c.Request.Context()
			p, err := a.Store.GetGatewayPlatformByID(ctx, c.Param("id"))
			if errors.Is(err, pgx.ErrNoRows) {
				c.JSON(404, gin.H{"error": "平台不存在"})
				return
			}
			if err != nil {
				apiResult(c, nil, err)
				return
			}
			fn(c, ctx, p)
		}
	}
	g.GET("/:id/recent", withPlatform(func(c *gin.Context, ctx context.Context, p store.GatewayPlatform) {
		c.Header("Cache-Control", "no-store")
		activity, err := a.Store.ListGatewayRecentActivity(ctx, p.SourceID, 10)
		apiResult(c, activity, err)
	}))
	for _, op := range []string{"health", "inspect-video", "video-comments", "video-danmaku", "relation", "verify-dm", "delivery", "send-dm", "send-video"} {
		g.POST("/:id/test/"+op, withPlatform(func(c *gin.Context, ctx context.Context, p store.GatewayPlatform) {
			start := time.Now()
			result, err := a.testGateway(c, ctx, p, op)
			if c.Writer.Written() {
				return
			}
			if err != nil {
				gatewayTestError(c, err)
				return
			}
			result["duration_ms"] = time.Since(start).Milliseconds()
			c.JSON(200, result)
		}))
	}
	g.POST("/:id/token", withPlatform(func(c *gin.Context, ctx context.Context, p store.GatewayPlatform) {
		token := newGatewayToken()
		if err := a.Store.RotateGatewayPlatformToken(ctx, p.ID, token); err != nil {
			apiResult(c, nil, err)
			return
		}
		// Disconnect removes the live session even if closing its socket fails.
		_ = a.Hub.Disconnect(p.SourceID, "token rotated")
		c.Header("Cache-Control", "no-store")
		c.JSON(200, gin.H{"id": p.ID, "token": token})
	}))
	g.PUT("/:id/grants", withPlatform(func(c *gin.Context, ctx context.Context, p store.GatewayPlatform) {
		var in struct {
			Grants  []string `json:"granted_capabilities" binding:"required"`
			Enabled *bool    `json:"enabled" binding:"required"`
		}
		if !apiInput(c, &in) {
			return
		}
		err := a.Store.UpdateGatewayPlatformGrants(ctx, p.ID, in.Grants, *in.Enabled)
		if err == nil {
			err = a.Hub.RefreshGrants(ctx, p.SourceID)
		}
		apiResult(c, gin.H{"id": p.ID}, err)
	}))
	g.PUT("/:id/settings", withPlatform(func(c *gin.Context, ctx context.Context, p store.GatewayPlatform) {
		var in struct {
			store.GatewayPlatformSettings
			DisplayName *string `json:"display_name"`
		}
		if !apiInput(c, &in) {
			return
		}
		s := in.GatewayPlatformSettings
		if s.MaxConcurrentTurns < 0 || s.MaxConcurrentTurns > 8 || s.VideoForwardTarget != "" && s.VideoForwardTarget != "auto" && s.VideoForwardTarget != "client" && s.VideoForwardTarget != "qq" {
			c.JSON(400, gin.H{"error": "无效的视频转发通道或平台并发数"})
			return
		}
		if s.DMReplyMaxChars < 50 || s.DMReplyMaxChars > 4000 ||
			s.BrowseRunsPerDay < 1 || s.BrowseRunsPerDay > 24 ||
			s.BrowseIntervalMinutes < 0 || s.BrowseIntervalMinutes > 1440 ||
			s.BrowseItemsPerRun < 1 || s.BrowseItemsPerRun > 10 ||
			s.WindowStartHour < 0 || s.WindowStartHour > 23 ||
			s.WindowEndHour < 0 || s.WindowEndHour > 24 {
			c.JSON(400, gin.H{"error": "回复字数、巡航频率、条数或作息时间超出范围"})
			return
		}
		if in.DisplayName != nil {
			*in.DisplayName = strings.TrimSpace(*in.DisplayName)
		}
		if len(s.BrowseOptions) == 0 {
			s.BrowseOptions = []byte("{}")
		}
		if s.BrowseOptions[0] != '{' {
			c.JSON(400, gin.H{"error": "巡航选项须为 JSON 对象"})
			return
		}
		s.NextBrowseAt = nil
		if err := a.Store.UpdateGatewayPlatformSettings(ctx, p.SourceID, s, in.DisplayName); err != nil {
			apiResult(c, nil, err)
			return
		}
		updated, err := a.Store.GetGatewayPlatformByID(ctx, p.ID)
		apiResult(c, a.row(updated), err)
	}))
	g.POST("/:id/browse-now", func(c *gin.Context) {
		result, err := a.BrowseNow(c.Request.Context(), c.Param("id"))
		if errors.Is(err, pgx.ErrNoRows) {
			c.JSON(404, gin.H{"error": "平台不存在"})
			return
		}
		if err != nil {
			apiResult(c, nil, err)
			return
		}
		messages := map[string]string{"disabled": "平台已停用", "busy": "平台正在巡航", "skipped_offline": "客户端离线", "skipped_ungranted": "客户端未声明或未获授巡航能力", "skipped_circuit": "授权失效或巡航已熔断"}
		if msg := messages[result.Status]; msg != "" {
			c.JSON(409, gin.H{"error": msg, "status": result.Status})
			return
		}
		c.JSON(200, result)
	})
	g.POST("/:id/circuit/reset", withPlatform(func(c *gin.Context, ctx context.Context, p store.GatewayPlatform) {
		var in struct {
			Bucket   string `json:"bucket" binding:"required"`
			Revision *int64 `json:"expected_revision" binding:"required,gte=0"`
		}
		if !apiInput(c, &in) {
			return
		}
		err := a.Hub.ResetCircuit(ctx, p.SourceID, in.Bucket, *in.Revision)
		if errors.Is(err, gateway.ErrOffline) || errors.Is(err, gateway.ErrUnsupported) {
			c.JSON(409, gin.H{"error": "客户端离线或未授权复位熔断"})
			return
		}
		apiResult(c, gin.H{"id": p.ID}, err)
	}))
	g.DELETE("/:id", withPlatform(func(c *gin.Context, ctx context.Context, p store.GatewayPlatform) {
		err := a.Store.DisableGatewayPlatform(ctx, p.ID)
		if err == nil {
			_ = a.Hub.Disconnect(p.SourceID, "disabled")
		}
		apiResult(c, gin.H{"id": p.ID}, err)
	}))
}
