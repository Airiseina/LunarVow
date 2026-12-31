package transport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"lunarvow/internal/memory"
	"lunarvow/internal/qq"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"lunarvow/internal/model"
	"lunarvow/internal/scheduler"
	"lunarvow/internal/store"
	"lunarvow/internal/trace"
)

func apiResult(c *gin.Context, value any, err error) {
	if err != nil {
		var input store.InputError
		if errors.As(err, &input) {
			c.JSON(400, gin.H{"error": input.Error()})
			return
		}
		if errors.Is(err, store.ErrRelationInput) || errors.Is(err, store.ErrSticker) || errors.Is(err, store.ErrModelRevision) {
			c.JSON(400, gin.H{"error": "输入无效，请检查号码、分数、标签或版本"})
			return
		}
		c.JSON(503, gin.H{"error": "操作未完成，请检查输入与数据库状态"})
		return
	}
	c.JSON(200, value)
}
func apiInput(c *gin.Context, value any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	if c.ShouldBindJSON(value) != nil {
		c.JSON(400, gin.H{"error": "请求内容无效"})
		return false
	}
	return true
}

func registerConsoleAPI(admin *gin.RouterGroup, o Options, username string) {
	admin.POST("/search/probe", func(c *gin.Context) {
		c.JSON(200, gin.H{"results": o.Search.Probe(c.Request.Context())})
	})
	actor := "admin:" + username
	registerSchedules(admin, o.Relations, o)
	registerProfileAdmin(admin, o.Relations, o.WakeProfile)
	if o.Personas != nil {
		registerPersonas(admin, o.Personas, actor)
	}
	if a := o.Models; a != nil {
		registerModelRevisionDelete(admin, a.Store, actor)
		if a.Sources != nil {
			registerProviders(admin, a.Sources)
		}
		var probeMu sync.Mutex
		probes := []model.ProbeResult{}
		admin.GET("/models", func(c *gin.Context) {
			ctx, stop := context.WithTimeout(c.Request.Context(), 3*time.Second)
			defer stop()
			active, err := a.Gateway.Active(ctx)
			if err != nil {
				apiResult(c, nil, err)
				return
			}
			revs, err := a.Store.Revisions(ctx)
			if err != nil {
				apiResult(c, nil, err)
				return
			}
			calls, err := a.Store.Calls(ctx)
			probeMu.Lock()
			results := append([]model.ProbeResult{}, probes...)
			probeMu.Unlock()
			names := a.Providers
			if a.Sources != nil {
				available, e := a.Sources.Names(ctx)
				if e != nil {
					apiResult(c, nil, e)
					return
				}
				names = []string{}
				for name, on := range available {
					if on {
						names = append(names, name)
					}
				}
				sort.Strings(names)
			}
			apiResult(c, gin.H{"active": active, "revisions": revs, "calls": calls, "roles": model.BindingRoles, "providers": names, "probes": results}, err)
		})
		admin.POST("/models", func(c *gin.Context) {
			var in struct {
				Bindings  model.Bindings `json:"bindings"`
				Revision  int64          `json:"revision"`
				Operation string         `json:"operation"`
			}
			if !apiInput(c, &in) {
				return
			}
			ctx, stop := context.WithTimeout(c.Request.Context(), 3*time.Second)
			defer stop()
			if in.Operation == "activate" {
				if in.Revision != 0 {
					r, err := a.Store.Revision(ctx, in.Revision)
					if err != nil || !a.Gateway.ValidateContext(ctx, r.Bindings) {
						c.JSON(400, gin.H{"error": "版本不可用"})
						return
					}
				}
				apiResult(c, gin.H{"revision": in.Revision}, a.Store.Activate(ctx, in.Revision, actor))
				return
			}
			if !a.Gateway.ValidateContext(ctx, in.Bindings) {
				c.JSON(400, gin.H{"error": "请填写有效供应商与模型名"})
				return
			}
			id, err := a.Store.SaveAndActivate(ctx, in.Bindings, actor)
			apiResult(c, gin.H{"revision": id}, err)
		})
		admin.POST("/models/probe", func(c *gin.Context) {
			var in struct {
				Bindings model.Bindings `json:"bindings"`
				Role     string         `json:"role"`
			}
			if !apiInput(c, &in) {
				return
			}
			ctx, stop := context.WithTimeout(c.Request.Context(), 19*time.Second)
			defer stop()
			if in.Bindings == nil {
				active, err := a.Gateway.Active(ctx)
				if err != nil {
					apiResult(c, nil, err)
					return
				}
				in.Bindings = active.Bindings
			}
			if !a.Gateway.ValidateContext(ctx, in.Bindings) {
				c.JSON(400, gin.H{"error": "模型绑定无效"})
				return
			}
			type probeKey struct {
				Target   model.Target
				Protocol string
			}
			groups := map[probeKey][]string{}
			for _, role := range model.BindingRoles {
				t := in.Bindings[role]
				if role == "router" {
					t = model.RouterTarget(in.Bindings)
				}
				if in.Role != "" && in.Role != role || t.Provider == "disabled" || (t.Model == "" && role != "embedding" && role != "reranker") {
					continue
				}
				protocol := "chat"
				if role == "embedding" || role == "reranker" {
					protocol = role
				}
				key := probeKey{t, protocol}
				groups[key] = append(groups[key], role)
			}
			results := make(chan []model.ProbeResult, len(groups))
			var wg sync.WaitGroup
			for target, roles := range groups {
				wg.Go(func() {
					result, _ := a.Gateway.ProbeDetailed(ctx, model.Revision{}, target.Target, roles[0])
					list := make([]model.ProbeResult, 0, len(roles))
					for _, role := range roles {
						r := result
						r.Role = role
						list = append(list, r)
					}
					results <- list
				})
			}
			wg.Wait()
			close(results)
			all := []model.ProbeResult{}
			for list := range results {
				all = append(all, list...)
			}
			probeMu.Lock()
			byRole := map[string]model.ProbeResult{}
			for _, result := range probes {
				byRole[result.Role] = result
			}
			for _, result := range all {
				byRole[result.Role] = result
			}
			probes = nil
			for _, role := range model.BindingRoles {
				if result, ok := byRole[role]; ok {
					probes = append(probes, result)
				}
			}
			probeMu.Unlock()
			c.JSON(200, gin.H{"results": all})
		})
	}
	if a := o.Console; a != nil {
		registerGatewayBindings(admin.Group("/gateway/bindings"), a, actor)
		admin.GET("/threads", func(c *gin.Context) { v, err := a.Threads(c.Request.Context()); apiResult(c, v, err) })
		admin.GET("/audit", func(c *gin.Context) { v, err := a.Audit(c.Request.Context()); apiResult(c, v, err) })
		admin.GET("/usage", func(c *gin.Context) { v, err := a.Usage(c.Request.Context()); apiResult(c, v, err) })
		admin.GET("/memories", func(c *gin.Context) {
			v, err := a.SourceMemories(c.Request.Context(), c.DefaultQuery("layer", "L1"), c.Query("subject"), c.Query("source_id"), c.Query("platform"))
			apiResult(c, v, err)
		})
		admin.GET("/memories/config", func(c *gin.Context) { v, err := a.MemoryIndexSettings(c.Request.Context()); apiResult(c, v, err) })
		admin.PUT("/memories/config", func(c *gin.Context) {
			var v store.MemoryIndexSettings
			if !apiInput(c, &v) {
				return
			}
			apiResult(c, gin.H{"saved": true}, a.SaveMemoryIndexSettings(c.Request.Context(), v))
		})
		admin.POST("/memories", func(c *gin.Context) {
			var in store.MemoryEdit
			if !apiInput(c, &in) {
				return
			}
			id, err := a.EditMemory(c.Request.Context(), in, actor)
			apiResult(c, gin.H{"id": id}, err)
		})
		admin.POST("/memories/recall", func(c *gin.Context) {
			var in struct {
				Thread  string `json:"thread"`
				Subject string `json:"subject"`
				Kind    string `json:"kind"`
				Group   string `json:"group"`
				Query   string `json:"query"`
			}
			if !apiInput(c, &in) {
				return
			}
			ctx, stop := context.WithTimeout(c.Request.Context(), 8*time.Second)
			defer stop()
			s, err := a.Ledger(ctx)
			if err != nil {
				apiResult(c, nil, err)
				return
			}
			v, err := s.DiagnoseRecall(ctx, store.AccessScope{Thread: in.Thread, Actor: in.Subject, Kind: in.Kind, Group: in.Group}, in.Query)
			apiResult(c, v, err)
		})
		admin.GET("/triggers", func(c *gin.Context) { v, err := a.Triggers(c.Request.Context()); apiResult(c, v, err) })
		admin.POST("/triggers", func(c *gin.Context) {
			var in struct {
				Kind   string `json:"kind"`
				Target string `json:"target"`
			}
			if !apiInput(c, &in) {
				return
			}
			s, err := a.Ledger(c.Request.Context())
			if err != nil {
				apiResult(c, nil, err)
				return
			}
			id, err := s.QueueAdminTrigger(c.Request.Context(), in.Kind, actor, in.Target)
			if err != nil {
				c.JSON(400, gin.H{"error": "请选择 memory、group、group_open、dm、rsi 或 sticker_patrol"})
				return
			}
			c.JSON(202, gin.H{"id": id, "state": "queued"})
		})
		admin.GET("/library", func(c *gin.Context) { v, err := a.LibraryItems(c.Request.Context()); apiResult(c, v, err) })
		admin.POST("/library/update", func(c *gin.Context) {
			var in struct {
				ID       int64 `json:"id"`
				External bool  `json:"external_allowed"`
				Delete   bool  `json:"delete"`
			}
			if !apiInput(c, &in) {
				return
			}
			apiResult(c, gin.H{"saved": true}, a.EditLibrary(c.Request.Context(), in.ID, in.External, in.Delete))
		})
	}
	if a := o.Relations; a != nil {
		admin.GET("/dm/config", func(c *gin.Context) { v, err := a.DMConfig(c.Request.Context()); apiResult(c, v, err) })
		admin.POST("/dm/config", func(c *gin.Context) {
			var in store.DMConfig
			if !apiInput(c, &in) {
				return
			}
			apiResult(c, gin.H{"saved": true}, a.SaveDMConfig(c.Request.Context(), in))
		})
		admin.POST("/dm/reset", func(c *gin.Context) {
			var in struct {
				ID string `json:"id"`
			}
			if !apiInput(c, &in) {
				return
			}
			if !qq.ID(in.ID).Positive() {
				c.JSON(400, gin.H{"error": "请填写有效 QQ"})
				return
			}
			apiResult(c, gin.H{"saved": true}, a.ResetProactive(c.Request.Context(), in.ID))
		})
		admin.GET("/users", func(c *gin.Context) { v, err := a.Friends(c.Request.Context(), c.Query("id")); apiResult(c, v, err) })
		admin.GET("/groups", func(c *gin.Context) {
			groups, err := a.Groups(c.Request.Context(), c.Query("id"))
			if err != nil {
				apiResult(c, nil, err)
				return
			}
			cfg, err := a.Rhythm(c.Request.Context())
			apiResult(c, gin.H{"groups": groups, "rhythm": cfg}, err)
		})
		admin.GET("/groups/rhythm", func(c *gin.Context) { v, err := a.Rhythm(c.Request.Context()); apiResult(c, v, err) })
		admin.POST("/groups/rhythm", func(c *gin.Context) {
			var cfg qq.GroupRhythm
			if !apiInput(c, &cfg) {
				return
			}
			apiResult(c, gin.H{"saved": true}, a.SaveRhythm(c.Request.Context(), cfg))
		})
		admin.POST("/groups", func(c *gin.Context) {
			var in struct {
				ID          string  `json:"id"`
				Muted       *bool   `json:"muted"`
				WeatherCity *string `json:"weather_city"`
			}
			if !apiInput(c, &in) {
				return
			}
			var err error
			if in.Muted != nil {
				err = a.SetControls(c.Request.Context(), in.ID, nil, nil, in.Muted, actor)
			}
			if err == nil && in.WeatherCity != nil {
				err = a.SetGroupWeatherCity(c.Request.Context(), in.ID, *in.WeatherCity)
			}
			apiResult(c, gin.H{"saved": true}, err)
		})
		admin.POST("/relations", func(c *gin.Context) {
			var in struct {
				Kind      string `json:"kind"`
				ID        string `json:"id"`
				Score     *int   `json:"score"`
				Media     *bool  `json:"media_optout"`
				Proactive *bool  `json:"proactive_optout"`
			}
			if !apiInput(c, &in) {
				return
			}
			var err error
			if in.Score != nil {
				err = a.SetScore(c.Request.Context(), in.Kind, in.ID, *in.Score, username)
			} else {
				err = a.SetControls(c.Request.Context(), in.ID, in.Media, in.Proactive, nil, actor)
			}
			apiResult(c, gin.H{"saved": true}, err)
		})

	}
	if a := o.Tasks; a != nil {
		admin.GET("/tasks", func(c *gin.Context) { v, err := a.List(c.Request.Context(), 0); apiResult(c, v, err) })
		admin.POST("/tasks/:id/cancel", func(c *gin.Context) {
			id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
			ok, err := a.Cancel(c.Request.Context(), id, username)
			apiResult(c, gin.H{"cancelled": ok}, err)
		})
	}
	if a := o.RSI; a != nil {
		admin.GET("/rsi", func(c *gin.Context) {
			v, err := a.Inspect(c.Request.Context())
			apiResult(c, struct {
				store.RSIPage
				HumanStyle gin.H `json:"human_style"`
			}{v, gin.H{"mood": v.Mood}}, err)
		})
		admin.POST("/rsi", func(c *gin.Context) {
			var in struct {
				Action        string  `json:"action"`
				ControlMode   string  `json:"control_mode"`
				Operation     string  `json:"operation"`
				Key           string  `json:"key"`
				Body          string  `json:"body"`
				Revision      int64   `json:"revision"`
				ID            int64   `json:"id"`
				State         string  `json:"state"`
				Auto          *bool   `json:"auto"`
				Gate          *bool   `json:"gate"`
				Enable        *bool   `json:"enabled"`
				ScopeKey      string  `json:"scope_key"`
				Scenario      string  `json:"scenario"`
				UserText      string  `json:"user_text"`
				BotReply      string  `json:"bot_reply"`
				SourceEventID string  `json:"source_event_id"`
				Score         int     `json:"score"`
				Label         string  `json:"label"`
				Reason        string  `json:"reason"`
				Valence       float64 `json:"valence"`
				Energy        float64 `json:"energy"`
				Snark         float64 `json:"snark"`
				HalfLife      int     `json:"half_life_minutes"`
				Situation     string  `json:"situation"`
				StyleNote     string  `json:"style_note"`
				Example       string  `json:"example"`
				Term          string  `json:"term"`
				Meaning       string  `json:"meaning"`
				UsageHint     string  `json:"usage_hint"`
				ThreadID      string  `json:"thread_id"`
			}
			if !apiInput(c, &in) {
				return
			}
			var err error
			if in.Operation == "" {
				in.Operation = in.Action
			}
			switch in.Operation {
			case "settings":
				err = a.SetSettings(c.Request.Context(), in.Auto, in.Gate, actor, in.Enable)
			case "active", "disabled":
				err = a.SetRule(c.Request.Context(), in.Key, in.Operation, actor)
			case "promote_rule":
				err = a.PromoteRule(c.Request.Context(), in.Key, in.Body, actor)
			case "rollback":
				err = a.Rollback(c.Request.Context(), in.Revision, actor)
			case "mood_set":
				err = a.SetMood(c.Request.Context(), in.ControlMode, in.Label, in.Reason, in.Valence, in.Energy, in.Snark, in.HalfLife, actor)
			case "mood_ai_refresh":
				if o.Models == nil || o.Models.Gateway == nil {
					c.JSON(503, gin.H{"error": "情绪模型未配置"})
					return
				}
				mood, ok, e := scheduler.RefreshDailyMood(c.Request.Context(), a, o.Models.Gateway, time.Now(), true)
				if e == nil && !ok {
					c.JSON(409, gin.H{"error": "请确认已保存 AI 模式，且当前没有其他更新任务"})
					return
				}
				apiResult(c, gin.H{"mood": mood}, e)
				return
			case "few_shot_upsert":
				err = a.UpsertFewShot(c.Request.Context(), in.ID, in.Scenario, in.UserText, in.BotReply, in.ScopeKey, in.SourceEventID, in.Score, actor)
			case "few_shot_state":
				err = a.SetFewShotState(c.Request.Context(), in.ID, in.State, actor)
			case "expression_upsert":
				err = a.UpsertExpression(c.Request.Context(), in.Situation, in.StyleNote, in.Example, in.ScopeKey, actor)
			case "expression_state":
				err = a.SetExpressionState(c.Request.Context(), in.ID, in.State, actor)
			case "jargon_upsert":
				err = a.UpsertJargon(c.Request.Context(), in.Term, in.Meaning, in.UsageHint, in.ThreadID, actor)
			case "jargon_state":
				err = a.SetJargonState(c.Request.Context(), in.ID, in.State, actor)
			default:
				c.JSON(400, gin.H{"error": "未知操作"})
				return
			}
			apiResult(c, gin.H{"saved": true}, err)
		})
	}
	registerPluginAPI(admin, o, username)
	if a := o.Library; a != nil {
		registerLibraryAPI(admin, a, o.SendMediaEnabled)
	}
	if o.Trace != nil {
		registerTraceAPI(admin, o.Trace)
	}
	if o.Executions != nil {
		var history errorCalls
		if o.Models != nil {
			history = o.Models.Store.ErrorCalls
		}
		registerExecutionAPI(admin, o.Executions, history)
	}
}

func registerLibraryAPI(admin *gin.RouterGroup, a *store.Library, sendMediaEnv bool) {
	admin.GET("/library/:id/chunks", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id < 1 {
			c.Status(400)
			return
		}
		rows, err := a.Chunks(c.Request.Context(), id)
		apiResult(c, rows, err)
	})
	admin.POST("/library/upload", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, memory.MaxArtifactBytes+(64<<10))
		if c.Request.ParseMultipartForm(memory.MaxArtifactBytes) != nil {
			c.JSON(400, gin.H{"error": "请上传不超过 256 KiB 的 TXT / Markdown"})
			return
		}
		defer c.Request.MultipartForm.RemoveAll()
		file, h, err := c.Request.FormFile("file")
		if err != nil {
			c.Status(400)
			return
		}
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, memory.MaxArtifactBytes+1))
		if err != nil || len(raw) > memory.MaxArtifactBytes {
			c.JSON(400, gin.H{"error": "文件超过 256 KiB 或读取失败"})
			return
		}
		if c.PostForm("friend") != "" {
			c.JSON(400, gin.H{"error": "此入口仅管理全局知识库，请在 QQ 对话中发送个人资料"})
			return
		}
		id, err := a.Import(c.Request.Context(), h.Filename, strings.TrimPrefix(string(raw), "\ufeff"), c.PostForm("external_allowed") != "false", c.PostForm("enhance_summary") == "true")
		apiResult(c, gin.H{"id": id}, err)
	})
	admin.GET("/stickers", func(c *gin.Context) {
		v, err := a.Stickers(c.Request.Context())
		if err != nil {
			apiResult(c, nil, err)
			return
		}
		config, err := a.StickerConfig(c.Request.Context())
		if err != nil {
			apiResult(c, nil, err)
			return
		}
		scopes, err := a.StickerScopes(c.Request.Context())
		readyCount := 0
		for _, item := range v {
			if item.State == "ready" && item.HasImage {
				readyCount++
			}
		}
		apiResult(c, gin.H{
			"rows":           v,
			"config":         config,
			"scopes":         scopes,
			"send_media_env": sendMediaEnv,
			"effective_send": sendMediaEnv && config.AutoSend && readyCount > 0,
			"ready_count":    readyCount,
		}, err)
	})
	admin.GET("/stickers/:id/image", func(c *gin.Context) {
		id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
		v, err := a.StickerPreview(c.Request.Context(), id)
		if err != nil {
			c.Status(404)
			return
		}
		c.Data(200, http.DetectContentType(v), v)
	})
	admin.POST("/stickers/config", func(c *gin.Context) {
		var in store.StickerConfig
		if !apiInput(c, &in) {
			return
		}
		apiResult(c, gin.H{"saved": true}, a.SetStickerConfig(c.Request.Context(), in))
	})
	admin.POST("/stickers/scope", func(c *gin.Context) {
		var in struct {
			Kind, Target          string
			Collect, Send, Delete bool
		}
		if !apiInput(c, &in) {
			return
		}
		if in.Delete {
			apiResult(c, gin.H{"saved": true}, a.DeleteStickerScope(c.Request.Context(), in.Kind, in.Target))
			return
		}
		apiResult(c, gin.H{"saved": true}, a.SetStickerScope(c.Request.Context(), in.Kind, in.Target, in.Collect, in.Send))
	})
	admin.POST("/stickers/update", func(c *gin.Context) {
		var in struct {
			ID          int64
			Tag         string
			Description string
			Revoke      bool
		}
		if !apiInput(c, &in) {
			return
		}
		apiResult(c, gin.H{"saved": true}, a.UpdateSticker(c.Request.Context(), in.ID, in.Tag, in.Revoke, in.Description))
	})
	admin.POST("/stickers/upload", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, store.MaxStickerBytes+(64<<10))
		if c.Request.ParseMultipartForm(store.MaxStickerBytes+(64<<10)) != nil {
			c.JSON(400, gin.H{"error": "请选择不超过 10 MiB 的图片。"})
			return
		}
		defer c.Request.MultipartForm.RemoveAll()
		file, _, err := c.Request.FormFile("file")
		if err != nil {
			c.Status(400)
			return
		}
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, store.MaxStickerBytes+1))
		if err != nil || len(raw) > store.MaxStickerBytes {
			c.JSON(400, gin.H{"error": "请选择不超过 10 MiB 的图片。"})
			return
		}
		apiResult(c, gin.H{"saved": true}, a.ImportSticker(c.Request.Context(), c.PostForm("kind"), c.PostForm("target"), c.PostForm("tag"), raw, true, c.PostForm("description")))
	})
}
func registerTraceAPI(admin *gin.RouterGroup, ring *trace.Ring) {
	admin.GET("/traces", func(c *gin.Context) { c.JSON(200, ring.Snapshot()) })
	admin.GET("/traces/stream", func(c *gin.Context) {
		prepareStream(c)
		events, stop := ring.Subscribe()
		defer stop()
		last, _ := strconv.ParseUint(c.GetHeader("Last-Event-ID"), 10, 64)
		write := func(e trace.Event) error {
			if e.ID <= last {
				return nil
			}
			raw, _ := json.Marshal(e)
			if _, err := io.WriteString(c.Writer, "id: "+strconv.FormatUint(e.ID, 10)+"\nevent: trace\ndata: "+string(raw)+"\n\n"); err != nil {
				return err
			}
			last = e.ID
			c.Writer.Flush()
			return nil
		}
		for _, e := range ring.Snapshot() {
			if write(e) != nil {
				return
			}
		}
		streamEvents(c, events, write)
	})
}

func prepareStream(c *gin.Context) {
	_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Time{})
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
}

func streamEvents[T any](c *gin.Context, events <-chan T, write func(T) error) {
	if _, err := io.WriteString(c.Writer, ": connected\n\n"); err != nil {
		return
	}
	c.Writer.Flush()
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-c.Request.Context().Done():
			return
		case e, ok := <-events:
			if !ok || write(e) != nil {
				return
			}
		case <-tick.C:
			if _, err := io.WriteString(c.Writer, ": heartbeat\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
		}
	}
}
