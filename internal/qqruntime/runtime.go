// Package qqruntime coordinates QQ admission, the PostgreSQL ledger and transport.
package qqruntime

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/attribute"

	"lunarvow/internal/calendar"
	"lunarvow/internal/diagnostics"
	"lunarvow/internal/model"
	"lunarvow/internal/napcat"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/qq"
	"lunarvow/internal/redline"
	"lunarvow/internal/router"
	"lunarvow/internal/scheduler"
	"lunarvow/internal/storage"
	"lunarvow/internal/store"
	"lunarvow/internal/task"
	"lunarvow/internal/telemetry"
	"lunarvow/internal/worker/chat"
	"lunarvow/internal/worker/profile"
	"lunarvow/internal/worker/search"
	"lunarvow/internal/worker/sticker"
	"lunarvow/internal/worker/surf"
)

type Runtime struct {
	RunGatewayBrowse func(context.Context, string)
	ForwardVideo     func(context.Context, *store.Turn, []model.Message, bool) string
	VideoInspector   VideoInspector
	WeatherCity      string
	RSSURLs          []string
	ExternalPlugins  *pluginhost.ExternalService
	Signals          *BackgroundSignals
	Client           *napcat.Client
	Pool             *pgxpool.Pool
	Policy           qq.Policy
	Log              *slog.Logger
	Chat             *model.Gateway
	Lookup           task.Lookup
	AdminID          string
	Memory           store.MemoryServices
	Blobs            storage.BlobStore
	RSI              *store.RSI
	searchFlow       *search.Flow
}

func (r Runtime) Run(ctx context.Context) {
	if r.Signals == nil {
		r.Signals = NewBackgroundSignals()
	}
	r.Policy.AdminID = r.AdminID
	if r.Lookup != nil && r.Chat != nil {
		var err error
		r.searchFlow, err = search.NewFlow(ctx, r.Lookup)
		if err != nil {
			r.Log.Error("联网工作流编译失败", "code", "search_graph_invalid")
			return
		}
	}
	// A failed DB or a pending migration must not block the HTTP status page.
	var ledger *store.QQStore
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, 3*time.Second)
		if store.Readiness(r.Pool)(attempt).State == "ready" {
			ledger, _ = store.OpenQQ(attempt, r.Pool, r.Policy.Account)
			if ledger != nil {
				ledger.AdminID = r.AdminID
				ledger.WeatherCity = r.WeatherCity
				ledger.Weather = &calendar.Weather{}
				ledger.OnGroupWake = r.Signals.WakeGroups
				ledger.OnChatToolWake = r.Signals.WakeChatTools
				ledger.Memory = r.Memory
				ledger.Blobs = r.Blobs
				ledger.RSI = r.RSI
				if r.Chat != nil {
					ledger.StickerPatrol = r.Chat.PatrolStickers
					ledger.JudgeGroup = r.Chat.GroupMind
					imageClient := &http.Client{Timeout: 5 * time.Second}
					ledger.GroupImage = func(c context.Context, ref qq.Segment) (string, error) {
						raw, err := sticker.DownloadWithLimit(c, imageClient, ref, r.Client.ImageURL, sticker.MaxChatImageBytes)
						if err != nil {
							return "", err
						}
						return store.PrepareChatVisionImageSized(c, raw, 1280, 2<<20)
					}
				}
				ledger.Memory.ClassifyConversations = r.Chat != nil
				if err := ledger.ConfigurePrivateChat(attempt, r.Policy); err != nil {
					ledger = nil
				}
			}
		}
		cancel()
		if ledger != nil {
			break
		}
		if !pause(ctx, time.Second) {
			return
		}
	}
	if ledger == nil {
		return
	}
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := ledger.Link(attempt, false)
		cancel()
		if err == nil {
			break
		}
		if !pause(ctx, time.Second) {
			return
		}
	}
	if ctx.Err() != nil {
		return
	}
	r.Client.FriendDiscovery = true
	ingress, err := router.NewIngress(ctx, ledger, r.Client, r.Policy, r.Chat != nil, r.Lookup != nil)
	if err != nil {
		r.Log.Error("QQ 入站工作流编译失败", "code", "ingress_graph_invalid")
		return
	}
	senderDone := make(chan struct{})
	go func() { defer close(senderDone); r.sendLoop(ctx, ledger) }()
	nightDone := make(chan struct{})
	go func() { defer close(nightDone); scheduler.RunMemory(ctx, ledger, r.Log) }()
	dayDone := make(chan struct{})
	go func() { defer close(dayDone); scheduler.RunMemoryDay(ctx, ledger, r.Log) }()
	chatDone := []chan struct{}{nightDone, dayDone}
	if r.ExternalPlugins != nil {
		for range 2 {
			done := make(chan struct{})
			chatDone = append(chatDone, done)
			go func() { defer close(done); r.chatToolLoop(ctx, ledger) }()
		}
		pluginDone := make(chan struct{})
		chatDone = append(chatDone, pluginDone)
		go func() { defer close(pluginDone); scheduler.RunPluginSchedules(ctx, r.ExternalPlugins, r.Log) }()
	}
	patrolDone := make(chan struct{})
	chatDone = append(chatDone, patrolDone)
	go func() { defer close(patrolDone); scheduler.RunStickerPatrol(ctx, ledger, r.Log) }()
	triggerDone := make(chan struct{})
	chatDone = append(chatDone, triggerDone)
	go func() {
		defer close(triggerDone)
		scheduler.RunAdminTriggers(ctx, ledger, r.Policy, r.Client.FriendIDs, r.Log)
	}()
	if r.Chat != nil {
		profileWorker := profile.Worker{Repo: ledger, Client: r.Client, Decide: r.Chat.ProfileDecision, Wake: r.Signals.WakeProfile,
			ReviewAvatar: func(call context.Context, image string) (profile.Review, error) {
				if r.Blobs != nil && r.Blobs.Backend() == "seaweedfs" {
					blobs := storage.PluginStore(r.Blobs)
					if key, hosted := storage.PluginImageKey(blobs, image); hosted {
						raw, err := blobs.Get(call, key)
						if err != nil {
							return profile.Review{}, err
						}
						image = "data:" + http.DetectContentType(raw) + ";base64," + base64.StdEncoding.EncodeToString(raw)
					}
				}
				return r.Chat.ReviewProfileAvatar(call, image)
			},
			Notify: func(c context.Context, text string) error {
				push := ForwardPush{Client: r.Client, Account: r.Policy.Account, AdminID: r.AdminID, Log: r.Log,
					CheckTarget: func(check context.Context, kind, target string, friends []string) (bool, error) {
						return ledger.PushTargetAllowed(check, kind, target, r.Policy, friends)
					}}
				result := push.Forward(c, qq.ForwardRequest{Kind: "dm", TargetID: r.AdminID, FallbackText: text})
				if result.State != "confirmed" {
					return errors.New("profile alert unconfirmed")
				}
				return nil
			}}
		for _, module := range []string{"profile", "qzone"} {
			done := make(chan struct{})
			chatDone = append(chatDone, done)
			wake := r.Signals.Profile
			if module == "qzone" {
				wake = r.Signals.Qzone
			}
			go func() { defer close(done); scheduler.RunProfile(ctx, profileWorker, module, r.Log, wake) }()
		}
		feedDone := make(chan struct{})
		chatDone = append(chatDone, feedDone)
		go func() {
			defer close(feedDone)
			summarize := func(call context.Context, input string, images []string) (string, error) {
				if r.Blobs != nil && r.Blobs.Backend() == "seaweedfs" {
					blobs := storage.PluginStore(r.Blobs)
					images = append([]string(nil), images...)
					for i, image := range images {
						key, hosted := storage.PluginImageKey(blobs, image)
						if !hosted {
							continue
						}
						raw, err := blobs.Get(call, key)
						if err != nil {
							return "", err
						}
						images[i] = "data:" + http.DetectContentType(raw) + ";base64," + base64.StdEncoding.EncodeToString(raw)
					}
				}
				return r.Chat.SummarizeLifeFeed(call, input, images, scheduler.ValidateLifeFeed)
			}
			scheduler.RunLifeFeedConcurrent(ctx, store.ExternalPlugins{Pool: r.Pool, SourceID: ledger.SourceID, AdminID: r.AdminID}, summarize, r.Log, r.Chat.RoleConcurrency(), r.Signals.LifeFeed)
		}()
		if r.RunGatewayBrowse != nil {
			done := make(chan struct{})
			chatDone = append(chatDone, done)
			go func() { defer close(done); r.RunGatewayBrowse(ctx, ledger.SourceID) }()
		}
		participation := scheduler.Participation{Ledger: ledger, Policy: r.Policy, Client: r.Client, Log: r.Log, GroupWake: r.Signals.Groups}
		for _, run := range []func(context.Context){participation.Schedules, participation.GroupOpen, participation.CalendarScan, func(c context.Context) {
			var pullSources scheduler.SurfPlugins
			if r.ExternalPlugins != nil {
				pullSources = r.ExternalPlugins
			}
			scheduler.RunSurf(c, ledger, surf.Worker{RSSURLs: r.RSSURLs, RSS: &surf.RSSFetcher{}, Lookup: r.Lookup, Queries: r.Chat.SurfQueries}, r.Log, scheduler.SurfSignals{Manual: r.Signals.Surf, LifeFeed: r.Signals.WakeLifeFeed, Plugins: pullSources, TagSticker: r.Chat.StickerTag, ReviewAvatar: r.Chat.ReviewProfileAvatar})
		}} {
			done := make(chan struct{})
			chatDone = append(chatDone, done)
			go func() { defer close(done); run(ctx) }()
		}
		if r.Policy.ProactiveDM {
			done := make(chan struct{})
			chatDone = append(chatDone, done)
			go func() { defer close(done); participation.Friends(ctx) }()
		}
		for i := range r.Chat.RoleConcurrency() {
			done := make(chan struct{})
			chatDone = append(chatDone, done)
			go func() { defer close(done); r.chatLoop(ctx, ledger, i == 0) }()
		}
		// Disabling new lookups must still settle tickets persisted before restart.
		taskWorkers := 1
		if r.searchFlow != nil {
			taskWorkers = 2
		}
		for range taskWorkers {
			done := make(chan struct{})
			chatDone = append(chatDone, done)
			go func() { defer close(done); r.taskLoop(ctx, ledger) }()
		}
		done := make(chan struct{})
		chatDone = append(chatDone, done)
		go func() { defer close(done); r.routeLoop(ctx, ledger) }()
		participationDone := make(chan struct{})
		chatDone = append(chatDone, participationDone)
		go func() { defer close(participationDone); participation.Groups(ctx) }()
		mediaDone := make(chan struct{})
		chatDone = append(chatDone, mediaDone)
		go func() {
			defer close(mediaDone)
			client := diagnostics.NewClient()
			defer client.CloseIdleConnections()
			for pause(ctx, 2*time.Second) {
				visionTimeout := r.Chat.StickerVisionTimeout()
				call, stop := context.WithTimeout(ctx, visionTimeout+90*time.Second)
				var tagger func(context.Context, string, func(context.Context) bool) (string, error)
				var reviewAvatar store.AvatarReviewer
				binding, bindingErr := r.Chat.Active(call)
				if bindingErr == nil {
					target := binding.Bindings["vision"]
					if target.Model != "" && target.Provider != "disabled" && r.Chat.HasProvider(call, target.Provider) {
						tagger = r.Chat.StickerTag
						reviewAvatar = r.Chat.ReviewProfileAvatar
					}
				}
				_, err := ledger.EvaluateAndCaptureSticker(call, func(ctx context.Context, ref qq.Segment) ([]byte, error) {
					return sticker.Download(ctx, client, ref, r.Client.ImageURL)
				}, tagger, reviewAvatar)
				stop()
				if err != nil && ctx.Err() == nil {
					code := model.Code(err)
					if code == "" || code == "unavailable" {
						code = "image_unavailable"
					}
					r.Log.Warn("表情采集延后", "code", code)
				}
			}
		}()
		for range 3 {
			extractDone := make(chan struct{})
			chatDone = append(chatDone, extractDone)
			go func() { defer close(extractDone); r.extractLoop(ctx, ledger) }()
		}
		maintenanceDone := make(chan struct{})
		chatDone = append(chatDone, maintenanceDone)
		go func() {
			defer close(maintenanceDone)
			for pause(ctx, 10*time.Second) {
				db, cancel := context.WithTimeout(ctx, 2*time.Second)
				err := ledger.MaintainMemory(db)
				cancel()
				if err != nil && ctx.Err() == nil {
					r.Log.Warn("记忆维护失败", "code", "database_unavailable")
				}
				r.labelSticker(ctx, ledger)

			}
		}()
	}
	r.Client.Run(ctx, func(ctx context.Context, raw json.RawMessage) error {
		attempt, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		var response napcat.Response
		if json.Unmarshal(raw, &response) == nil && strings.HasPrefix(response.Echo, "action:") {
			id, part, ok := parseActionEcho(response.Echo)
			if !ok {
				return nil
			}
			state, code, receipt := response.Outcome()
			if part {
				if state == "confirmed" {
					return ledger.RecordBubbleReceipt(attempt, id, receipt)
				}
				return nil
			}
			return ledger.Finish(attempt, id, 0, state, code, receipt)
		}
		_, err := ingress.Invoke(attempt, raw)
		if err != nil {
			var dbErr *pgconn.PgError
			sqlstate := ""
			if errors.As(err, &dbErr) {
				sqlstate = dbErr.Code
			}
			r.Log.Warn("QQ 事件保存失败", "code", "database_write_failed", "sqlstate", sqlstate)
		}
		return err
	}, func(c context.Context, online bool) error {
		r.Log.InfoContext(c, "QQ 连接状态变更", "online", online)
		return ledger.Link(c, online)
	})
	<-senderDone
	for _, done := range chatDone {
		<-done
	}
}

func (r Runtime) extractLoop(ctx context.Context, ledger *store.QQStore) {
	worker := "memory:" + rand.Text()
	for ctx.Err() == nil {
		extractTimeout := r.Chat.MemoryTransformTimeout()*2 + 15*time.Second
		db, cancel := context.WithTimeout(ctx, 2*time.Second)
		x, err := ledger.ClaimExtraction(db, worker, extractTimeout+30*time.Second)
		cancel()
		if err != nil || x == nil {
			if !pause(ctx, 2*time.Second) {
				return
			}
			continue
		}
		work, span := telemetry.Root(ctx, "scheduler.memory_extract", "memory", attribute.String("event_id", x.Event))
		active := func(ctx context.Context) bool { return ledger.ExtractionActive(ctx, x) }
		call, stop := context.WithTimeout(work, extractTimeout)
		if x.BindingID == "" || active(call) {
			x.Decision, err = r.Chat.AnalyzeMemory(call, x.Event, x.Input, active)
		}
		stop()
		if err != nil {
			r.Log.WarnContext(work, "记忆提炼失败", "code", model.Code(err))
			telemetry.Fail(span, model.Code(err), "")
		}
		db, cancel = context.WithTimeout(work, 2*time.Second)
		if finishErr := ledger.CompleteExtraction(db, x, err == nil, err); finishErr != nil && ctx.Err() == nil {
			telemetry.Fail(span, "database_unavailable", "")
			r.Log.WarnContext(work, "记忆提炼结果保存失败", "code", "database_unavailable")
		}
		cancel()
		span.End()
	}
}

func (r Runtime) labelSticker(ctx context.Context, ledger *store.QQStore) {
	db, cancel := context.WithTimeout(ctx, 2*time.Second)
	binding, err := r.Chat.Active(db)
	if err != nil || binding.Bindings["vision"].Model == "" {
		cancel()
		return
	}
	cancel()
	visionTimeout := r.Chat.StickerVisionTimeout()
	db, cancel = context.WithTimeout(ctx, 15*time.Second)
	job, err := ledger.ClaimStickerVision(db, visionTimeout+120*time.Second)
	cancel()
	if err != nil || job == nil {
		return
	}
	ctx, span := telemetry.Root(ctx, "scheduler.sticker_vision", "sticker", attribute.Int64("media_id", job.ID))
	defer span.End()
	call, cancel := context.WithTimeout(ctx, visionTimeout+60*time.Second)
	label, callErr := r.Chat.StickerTag(call, job.Data, func(ctx context.Context) bool {
		return ledger.StickerVisionActive(ctx, job)
	})
	cancel()
	db, cancel = context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err = ledger.CompleteStickerVision(db, job, label, callErr); err != nil && ctx.Err() == nil {
		telemetry.Fail(span, "database_unavailable", "")
		r.Log.WarnContext(ctx, "表情标签保存失败", "code", "database_unavailable")
	} else if callErr != nil {
		telemetry.Fail(span, model.Code(callErr), "")
	}
}

func (r Runtime) taskLoop(ctx context.Context, ledger *store.QQStore) {
	worker := "task:" + rand.Text()
	idle := 350 * time.Millisecond
	if r.searchFlow == nil {
		idle = 2 * time.Second
	}
	for ctx.Err() == nil {
		db, cancel := context.WithTimeout(ctx, 2*time.Second)
		run, err := ledger.ClaimTask(db, worker)
		cancel()
		if err != nil {
			r.Log.Warn("任务领取失败", "code", "database_unavailable")
		}
		if run == nil {
			if !pause(ctx, idle) {
				return
			}
			continue
		}
		r.runTask(ctx, ledger, run)
	}
}
func (r Runtime) runTask(ctx context.Context, ledger *store.QQStore, run *store.TaskRun) {
	ctx, span := telemetry.Root(ctx, "qq.search", "search", attribute.String("event_id", run.Event),
		attribute.String("thread_id", run.Thread), attribute.Int64("ticket_id", run.ID))
	defer span.End()
	started := time.Now()
	step, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for pause(step, 3*time.Second) {
			db, stop := context.WithTimeout(step, time.Second)
			ok, err := ledger.RenewTask(db, run)
			stop()
			if err != nil || !ok {
				cancel()
				return
			}
		}
	}()
	var evidence task.SearchEvidence
	failed := true
	if r.searchFlow != nil && !run.Exhausted && r.Policy.CanSend(run.Destination.Kind, run.Destination.Group) {
		r.Log.InfoContext(ctx, "联网查询开始", "ticket", run.ID)
		call, stop := context.WithTimeout(step, 18*time.Second)
		active := func(ctx context.Context) bool {
			ok, err := ledger.ReplyAllowed(ctx, run.Destination.Kind, run.Destination.Actor, run.Destination.Group, r.AdminID, redline.Clear)
			return err == nil && ok && ledger.TaskRunning(ctx, run)
		}
		result, err := r.searchFlow.Invoke(call, search.Request{Query: run.Query, Active: active})
		stop()
		if err == nil {
			evidence, failed = result, false
			span.SetAttributes(attribute.StringSlice("engines", result.Engines), attribute.Int("hits", result.Hits))
			r.Log.InfoContext(ctx, "联网查询完成", "ticket", run.ID, "engines", result.Engines, "hits", result.Hits, "duration_ms", time.Since(started).Milliseconds())
		} else {
			r.Log.WarnContext(ctx, "联网查询失败", "ticket", run.ID, "reason", err.Error(), "duration_ms", time.Since(started).Milliseconds())
		}
	}
	if failed {
		telemetry.Fail(span, "search_failed", "")
	}
	if step.Err() == nil {
		db, stop := context.WithTimeout(step, 2*time.Second)
		_, err := ledger.FinishTask(db, run, evidence, failed, r.Policy)
		stop()
		if err != nil {
			telemetry.Fail(span, "database_unavailable", "")
			r.Log.WarnContext(ctx, "任务检查点保存失败", "code", "database_unavailable")
		}
	} else {
		telemetry.Fail(span, model.Code(step.Err()), "")
	}
	cancel()
	<-done
}

type routeLedger interface {
	ClaimRoute(context.Context, string) (*store.RouteRun, error)
	ReplyAllowed(context.Context, string, string, string, string, redline.Level) (bool, error)
	FinishRoute(context.Context, *store.RouteRun, task.Decision, qq.Policy, bool) error
}

func (r Runtime) routeLoop(ctx context.Context, ledger routeLedger) {
	worker := "router:" + rand.Text()
	for ctx.Err() == nil {
		db, cancel := context.WithTimeout(ctx, 2*time.Second)
		run, err := ledger.ClaimRoute(db, worker)
		cancel()
		if err != nil {
			r.Log.Warn("路由任务领取失败", "code", "database_unavailable")
		}
		if run == nil {
			if !pause(ctx, 350*time.Millisecond) {
				return
			}
			continue
		}
		work, span := telemetry.Root(ctx, "qq.route", "route", attribute.String("event_id", run.Event), attribute.String("thread_id", run.Thread))
		d := task.Decision{Kind: "chat"}
		active := func(ctx context.Context) bool {
			ok, err := ledger.ReplyAllowed(ctx, run.Message.Kind, run.Message.Actor, run.Message.Group, r.AdminID, redline.Clear)
			return err == nil && ok
		}
		check, stopCheck := context.WithTimeout(work, 2*time.Second)
		canRoute := r.Lookup != nil && !run.Exhausted && active(check)
		stopCheck()
		if canRoute && r.Policy.CanSend(run.Message.Kind, run.Message.Group) &&
			(run.Message.Kind != "group" || time.Since(run.Received) < 60*time.Second) {
			call, stop := context.WithTimeout(work, 15*time.Second)
			result, err := r.Chat.Route(call, run.Event, run.Message.Text, active)
			stop()
			if err == nil {
				d = result
			} else {
				r.Log.InfoContext(work, "路由回退到普通聊天", "code", model.Code(err))
			}
		}
		span.SetAttributes(attribute.String("decision_kind", d.Kind))
		r.Log.InfoContext(work, "联网路由决策完成", "event", run.Event, "kind", d.Kind)
		db, cancel = context.WithTimeout(work, 2*time.Second)
		err = ledger.FinishRoute(db, run, d, r.Policy, r.Lookup != nil)
		cancel()
		if err != nil {
			r.Log.WarnContext(work, "路由结果保存失败", "code", "database_unavailable")
		}
		telemetry.End(span, err, "database_unavailable")
	}
}

func (r Runtime) chatLoop(ctx context.Context, ledger *store.QQStore, allowProactive bool) {
	worker := "chat:" + rand.Text()
	imageClient := &http.Client{Timeout: 20 * time.Second}
	defer imageClient.CloseIdleConnections()
	generator := chat.Worker{ForwardVideo: r.ForwardVideo, VideoContext: r.videoContext, ReadForward: r.Client.ForwardMessages, ReadFile: r.Client.TextFile, Gateway: r.Chat, Policy: r.Policy, Friends: r.Client.FriendIDs, GroupNames: r.Client.GroupNames, Log: r.Log, RSI: r.RSI,
		Download: func(ctx context.Context, ref qq.Segment) ([]byte, error) {
			return sticker.DownloadWithLimit(ctx, imageClient, ref, r.Client.ImageURL, sticker.MaxChatImageBytes)
		}}
	for ctx.Err() == nil {
		db, cancel := context.WithTimeout(ctx, 3*time.Second)
		turn, err := ledger.ClaimTurn(db, worker, allowProactive)
		cancel()
		if err != nil {
			r.Log.Warn("聊天任务领取失败", "code", "database_unavailable")
			if !pause(ctx, time.Second) {
				return
			}
			continue
		}
		if turn == nil {
			if !pause(ctx, 250*time.Millisecond) {
				return
			}
			continue
		}
		generator.Run(ctx, ledger, turn)
	}
}

func (r Runtime) sendLoop(ctx context.Context, ledger *store.QQStore) {
	worker := "qq:" + rand.Text()
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := ledger.Recover(attempt)
		cancel()
		if err != nil {
			r.Log.Warn("QQ 发送账本恢复失败", "code", "database_unavailable")
			if !pause(ctx, time.Second) {
				return
			}
			continue
		}
		if !r.Client.Ready() {
			if !pause(ctx, 250*time.Millisecond) {
				return
			}
			continue
		}
		attempt, cancel = context.WithTimeout(ctx, 3*time.Second)
		delivery, err := ledger.Claim(attempt, worker, r.Policy)
		cancel()
		if err != nil {
			r.Log.Warn("QQ 待发消息领取失败", "code", "database_unavailable")
		}
		if delivery == nil {
			if !pause(ctx, 250*time.Millisecond) {
				return
			}
			continue
		}
		r.deliver(ctx, ledger, delivery)
	}
}

type deliveryLedger interface {
	DeliveryReplyTarget(context.Context, *store.QQDelivery) (string, error)
	TaskDeliveryActive(context.Context, *store.QQDelivery) (bool, error)
	ReplyAllowed(context.Context, string, string, string, string, redline.Level) (bool, error)
	DeliveryParticipationActive(context.Context, *store.QQDelivery, qq.Policy) (bool, error)
	StickerSegment(context.Context, *store.QQDelivery, qq.Policy) (json.RawMessage, error)
	MarkStickerAttached(context.Context, *store.QQDelivery, bool) error
	Finish(context.Context, string, int64, string, string, string, ...string) error
}

func (r Runtime) deliver(ctx context.Context, ledger deliveryLedger, delivery *store.QQDelivery) {
	ctx, span := telemetry.Root(ctx, "qq.delivery", "chat", attribute.String("action_id", delivery.ActionID),
		attribute.String("thread_id", delivery.ThreadID), attribute.String("turn_id", delivery.TurnID), attribute.String("event_id", delivery.EventID),
		attribute.String("operation", delivery.Operation))
	var params map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(delivery.Payload)))
	decoder.UseNumber()
	state, code, receipt := "not_sent", "invalid_payload", ""
	defer func() {
		span.SetAttributes(attribute.String("delivery_state", state))
		if state != "confirmed" || code == "partial_delivery" {
			telemetry.Fail(span, code, "")
		}
		span.End()
	}()
	var receipts []string
	// Finalize even during shutdown. Pre-submit failures use the same bounded
	// retry path as a WebSocket write that never started.
	finish := func() {
		db, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := ledger.Finish(db, delivery.ActionID, delivery.Fence, state, code, receipt, receipts...); err != nil {
			telemetry.Fail(span, "database_unavailable", "")
			r.Log.WarnContext(ctx, "QQ 发送结果保存失败", "code", "database_unavailable")
		}
	}
	friend := true
	if (delivery.Proactive == "dm" || delivery.VideoBindingID != "") && delivery.ExpiresAt != nil && time.Now().Before(*delivery.ExpiresAt) {
		read, cancel := context.WithTimeout(ctx, 3*time.Second)
		ids, err := r.Client.FriendIDs(read)
		cancel()
		friend = err == nil && slices.Contains(ids, delivery.Owner)
	}
	activeCtx, stop := context.WithTimeout(ctx, time.Second)
	active, activeErr := ledger.TaskDeliveryActive(activeCtx, delivery)
	if active && activeErr == nil {
		active, activeErr = ledger.ReplyAllowed(activeCtx, delivery.Kind, delivery.Owner, delivery.Group, r.AdminID, r.Policy.CheckText(delivery.Text))
	}
	if active && activeErr == nil {
		active, activeErr = ledger.DeliveryParticipationActive(activeCtx, delivery, r.Policy)
	}
	stop()
	if delivery.ExpiresAt == nil || !time.Now().Before(*delivery.ExpiresAt) {
		code = "delivery_expired"
	} else if !friend {
		code = "friendship_unverified"
	} else if activeErr != nil {
		code = "task_permission_unavailable"
	} else if !active {
		code = "task_revision_revoked"
	} else if decoder.Decode(&params) == nil {
		var mediaSegment any
		if _, ok := params["message"].([]any); ok && delivery.MediaID != 0 {
			media, cancel := context.WithTimeout(ctx, 5*time.Second)
			segment, err := ledger.StickerSegment(media, delivery, r.Policy)
			cancel()
			if err == nil && len(segment) != 0 {
				mediaSegment = segment
			}
		}
		mediaReady := mediaSegment != nil
		if delivery.MediaID != 0 && delivery.Text == "" && !mediaReady {
			code = "media_unavailable"
			finish()
			return
		}
		send, cancel := context.WithDeadline(ctx, *delivery.ExpiresAt)
		markMedia := func(attached bool) error {
			db, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer stop()
			return ledger.MarkStickerAttached(db, delivery, attached)
		}
		if delivery.MediaID != 0 {
			if err := markMedia(false); err != nil {
				cancel()
				state, code = "not_sent", "not_submitted"
				r.Log.WarnContext(ctx, "QQ 配图状态保存失败", "code", "database_unavailable")
				finish()
				return
			}
		}
		part := 0
		sendPart := func(call context.Context, operation string, payload map[string]any, echo string) (napcat.Response, bool, error) {
			// A burst spans multiple requests. Recheck scoped memory/permission
			// changes before later bubbles, just as we did before the first.
			if part > 0 {
				read, stop := context.WithTimeout(call, time.Second)
				allowed, err := ledger.TaskDeliveryActive(read, delivery)
				if allowed && err == nil {
					allowed, err = ledger.ReplyAllowed(read, delivery.Kind, delivery.Owner, delivery.Group, r.AdminID, r.Policy.CheckText(delivery.Text))
				}
				if allowed && err == nil {
					allowed, err = ledger.DeliveryParticipationActive(read, delivery, r.Policy)
				}
				stop()
				if err != nil || !allowed {
					return napcat.Response{}, false, context.Canceled
				}
			}
			if operation != "get_mini_app_ark" {
				part++
			}
			return r.Client.Send(call, operation, payload, echo)
		}
		replyCtx, replyCancel := context.WithTimeout(send, time.Second)
		replyID, replyErr := ledger.DeliveryReplyTarget(replyCtx, delivery)
		replyCancel()
		if replyErr != nil {
			r.Log.DebugContext(ctx, "查询出站引用目标失败", "action_id", delivery.ActionID)
			replyID = ""
		}
		state, code, receipt, receipts = sendDeliveryBubbles(send, delivery, params, mediaSegment, sendPart, pause, markMedia, r.Log, replyID)
		cancel()
		if state == "confirmed" && delivery.PokeTarget != "" && qq.ID(delivery.PokeTarget).Positive() && r.Client != nil {
			pokeCtx, pokeCancel := context.WithTimeout(ctx, 5*time.Second)
			err := r.Client.Poke(pokeCtx, delivery.Kind, delivery.Group, delivery.PokeTarget)
			pokeCancel()
			if err != nil {
				r.Log.WarnContext(ctx, "QQ 戳一戳发送失败", "action_id", delivery.ActionID, "err", err)
			}
		}
	}
	finish()
	if state == "unknown" {
		r.Log.WarnContext(ctx, "QQ 回执暂不确定", "action_id", delivery.ActionID, "code", code)
	}
}
func pause(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
func validUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
		} else if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
