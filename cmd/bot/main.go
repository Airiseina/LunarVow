package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"lunarvow/internal/app"
	"lunarvow/internal/config"
	"lunarvow/internal/diagnostics"
	"lunarvow/internal/fault"
	channels "lunarvow/internal/gateway"
	"lunarvow/internal/gateway/bilicat"
	"lunarvow/internal/gateway/channel"
	"lunarvow/internal/memory/retriever"
	"lunarvow/internal/model"
	"lunarvow/internal/napcat"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/qq"
	"lunarvow/internal/qqruntime"
	"lunarvow/internal/scheduler"
	"lunarvow/internal/storage"
	"lunarvow/internal/store"
	"lunarvow/internal/task"
	"lunarvow/internal/telemetry"
	"lunarvow/internal/trace"
	"lunarvow/internal/transport"
	"lunarvow/internal/worker/search"
)

func main() {
	log := trace.New(os.Stderr, "info", "text", nil)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], log); err != nil {
		code, detail := fault.Public(err)
		log.Error("服务命令执行失败", "code", code, "detail", detail)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, log *slog.Logger) error {
	flags := flag.NewFlagSet("bot", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("config", os.Getenv("LUNARVOW_CONFIG"), "path to configuration JSON")
	if err := flags.Parse(args); err != nil {
		return usage()
	}
	commands := flags.Args()
	if len(commands) == 0 {
		commands = []string{"serve"}
	}
	switch {
	case len(commands) == 1 && commands[0] == "healthcheck":
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:8080/healthz", nil)
		if err != nil {
			return fault.New(fault.HTTP, "cannot build local health probe")
		}
		res, err := diagnostics.NewClient().Do(req)
		if err != nil {
			return fault.New(fault.HTTP, "local health endpoint did not respond")
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return fault.New(fault.HTTP, "local health endpoint returned an unhealthy status")
		}
		return nil
	case len(commands) == 1 && (commands[0] == "serve" || commands[0] == "check-config" || commands[0] == "qq-inspect"):
	case len(commands) == 2 && commands[0] == "migrate" && (commands[1] == "up" || commands[1] == "status"):
	default:
		return usage()
	}

	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	ring := trace.NewRing()
	log = trace.New(os.Stderr, cfg.Log.Level, cfg.Log.Format, ring)
	slog.SetDefault(log)
	var dbPassword string
	if commands[0] != "qq-inspect" {
		dbPassword, err = cfg.DatabasePassword()
		if err != nil {
			return err
		}
	}
	if commands[0] == "migrate" {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		return store.Migrate(ctx, cfg.Database, dbPassword, commands[1], log)
	}
	secrets, err := cfg.ServeSecrets()
	if err != nil {
		return err
	}
	secretValues := []string{dbPassword, secrets.AdminPassword, secrets.QQToken, secrets.ModelAPIKey}
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "LUNARVOW_") && (strings.HasSuffix(key, "_API_KEY") || strings.HasSuffix(key, "_TOKEN") || strings.HasSuffix(key, "_PASSWORD")) {
			secretValues = append(secretValues, value)
		}
	}
	for _, value := range secretValues {
		trace.RegisterSecret(value)
	}
	providers, defaults, err := modelSettings(cfg, secrets)
	if err != nil {
		return err
	}
	if commands[0] == "check-config" {
		log.Info("配置校验通过")
		return nil
	}
	if commands[0] == "qq-inspect" {
		if cfg.QQ.WebSocketURL == "" {
			return fault.New(fault.Config, "qq-inspect requires qq.websocket_url and qq.account_id")
		}
		client := diagnostics.NewClient()
		defer client.CloseIdleConnections()
		qqClient := napcat.New(cfg.QQ.WebSocketURL, secrets.QQToken, cfg.QQ.AccountID, time.Duration(cfg.QQ.RequestTimeoutSeconds)*time.Second, client)
		if err := qqruntime.Inspect(ctx, qqClient, qq.NewPolicy(cfg.QQ.AccountID, cfg.QQ.DisabledGroups), os.Stdout); err != nil {
			return fault.New(fault.HTTP, "QQ inspection failed; check account, WebSocket settings and output destination")
		}
		return nil
	}
	pool, err := store.Open(ctx, cfg.Database, dbPassword)
	if err != nil {
		return err
	}
	defer pool.Close()
	observability, err := telemetry.Setup(ctx, cfg.Telemetry, log)
	if err != nil {
		return fault.New(fault.Config, "cannot initialize telemetry")
	}
	ring.SetAttachLog(observability.Projector.AttachLog)
	defer func() {
		ring.SetAttachLog(nil)
		flush, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := observability.Shutdown(flush); err != nil {
			log.Warn("遥测上报未能在停机前完成", "code", "telemetry_shutdown_failed")
		}
	}()
	client := diagnostics.NewClient()
	defer client.CloseIdleConnections()
	available := map[string]bool{"mock": true}
	names := []string{"mock"}
	for name := range providers {
		available[name] = true
		names = append(names, name)
	}
	sort.Strings(names)
	modelStore := store.Models{Pool: pool}
	providerStore := &store.Providers{Pool: pool, Defaults: providers, Fallback: defaults}
	gateway, err := model.NewWithOptions(modelStore, model.TRPC{Providers: providers, Client: client, Source: providerStore}, defaults, available, model.Options{RoleConcurrency: cfg.Model.RoleConcurrency})
	if err != nil {
		return err
	}
	defer func() {
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if err := gateway.Shutdown(shutdown); err != nil {
			log.Warn("内容解析 Worker 停机超时", "code", "digest_shutdown_timeout")
		}
	}()
	gateway.Budgets = model.Budgets{
		CriticMaxTokens: cfg.RSI.CriticMaxTokens, CriticTimeout: time.Duration(cfg.RSI.CriticTimeoutSeconds) * time.Second,
		ChatMaxTokens: cfg.Model.ChatMaxTokens, MemoryExtractMaxTokens: cfg.Model.MemoryExtractMaxTokens,
		MemoryTransformMaxTokens: cfg.Model.MemoryTransformMaxTokens, RouteMaxTokens: cfg.Model.RouteMaxTokens,
		MemoryTransformTimeout: time.Duration(cfg.Model.MemoryTransformTimeoutSeconds) * time.Second,
		StickerVisionTimeout:   time.Duration(cfg.Model.StickerVisionTimeoutSeconds) * time.Second,
	}
	gateway.ChatSampling = model.NewSampling(cfg.Model.ChatTemperature, cfg.Model.ChatPresencePenalty, cfg.Model.ChatFrequencyPenalty)
	gateway.Providers = providerStore
	rsiService := &store.RSI{Pool: pool, Defaults: cfg.RSI, CheckModel: gateway.CheckCriticModel, Evaluate: gateway.EvaluateReply, Generalize: gateway.GeneralizeStyle, MineStyle: gateway.MineStyle}
	rsiService.DescribeCritic = func(c context.Context) (string, error) {
		v, e := gateway.Active(c)
		if e != nil {
			return "", e
		}
		b := v.Bindings["critic"]
		return b.Provider + " / " + b.Model, nil
	}
	gateway.Styles = rsiService
	personaStore := &store.Personas{Pool: pool}
	gateway.Personas = personaStore
	plugins, err := pluginhost.New(store.Plugins{Pool: pool}, gateway)
	if err != nil {
		return fault.New(fault.Config, "built-in plugin registration failed: "+err.Error())
	}
	modelStatus := func(ctx context.Context) app.Check {
		active, err := gateway.Active(ctx)
		if err != nil {
			return app.Check{State: "unavailable", Code: "model_ledger_unavailable"}
		}
		if active.Bindings["chat"].Provider == "disabled" {
			return app.Check{State: "disabled"}
		}
		if !gateway.ValidateContext(ctx, active.Bindings) {
			return app.Check{State: "unavailable", Code: "provider_unavailable"}
		}
		if active.Bindings["chat"].Provider == "mock" {
			return app.Check{State: "mock"}
		}
		return app.Check{State: "configured"}
	}
	status := app.StatusService{
		Database: store.Readiness(pool),
		QQ:       diagnostics.QQ(client, cfg.QQ.StatusURL, secrets.QQToken),
		Model:    modelStatus,
	}
	mem := store.MemoryServices{Raptor: cfg.Memory.StructuredIndex.Raptor, Graph: cfg.Memory.StructuredIndex.Graph,
		Transform: gateway.TransformMemory, CheckModel: gateway.CheckMemoryModel}
	if cfg.Memory.Embedding.URL != "" {
		mem.Encoder = modelStore.ObserveRetrieval(retriever.Remote{Endpoint: cfg.Memory.Embedding, Client: client, Key: os.Getenv("LUNARVOW_MEMORY_EMBEDDING_API_KEY")}, model.Target{Provider: "deployment", Model: cfg.Memory.Embedding.Model}, 0)
	}
	if cfg.Memory.Reranker.URL != "" {
		mem.Reranker = modelStore.ObserveRetrieval(retriever.Remote{Endpoint: cfg.Memory.Reranker, Client: client, Key: os.Getenv("LUNARVOW_MEMORY_RERANKER_API_KEY")}, model.Target{Provider: "deployment", Model: cfg.Memory.Reranker.Model}, 0)
	}

	gateway.Retrieval = func(ctx context.Context, role string, target model.Target) (retriever.Remote, error) {
		if target.Provider != "" {
			return providerStore.RetrievalRemote(ctx, role, target, 0, client)
		}
		var remote retriever.Remote
		var ok bool
		if role == "embedding" {
			remote, ok = mem.Encoder.(retriever.Remote)
		} else {
			remote, ok = mem.Reranker.(retriever.Remote)
		}
		if !ok {
			return remote, model.Failure{Code: "未配置部署端点"}
		}
		return remote, nil
	}
	mem.Resolve = providerStore.MemoryResolver(mem, client)
	gateway.PublicInterests = (store.Library{Pool: pool, Account: cfg.QQ.AccountID}).StickerInterests
	moodCtx, stopMood := context.WithCancel(ctx)
	moodDone := make(chan struct{})
	go func() { defer close(moodDone); scheduler.RunDailyMood(moodCtx, rsiService, gateway, log) }()
	defer func() { stopMood(); <-moodDone }()
	searches := &search.Fallback{}
	if key := os.Getenv("LUNARVOW_SEARCH_API_KEY"); key != "" {
		braveClient := client
		if cfg.Search.BraveProxyURL != "" {
			trace.RegisterSecret(cfg.Search.BraveProxyURL)
			if u, parseErr := url.Parse(cfg.Search.BraveProxyURL); parseErr == nil && u.User != nil {
				if pw, ok := u.User.Password(); ok {
					trace.RegisterSecret(pw)
				}
			}
			proxied, proxyErr := diagnostics.NewProxyClient(cfg.Search.BraveProxyURL)
			if proxyErr != nil {
				return fault.New(fault.Config, "invalid search.brave_proxy_url")
			}
			defer proxied.CloseIdleConnections()
			braveClient = proxied
		}
		searches.Brave = &search.Brave{Client: braveClient, Key: key, BaseURL: cfg.Search.BraveBaseURL}
	}
	if cfg.Search.OpenSERPURL != "" {
		searches.OpenSERP = &search.OpenSERP{Client: client, BaseURL: cfg.Search.OpenSERPURL, Engines: cfg.Search.OpenSERPEngines}
	}
	var blobs storage.BlobStore = storage.PGBlobStore{Pool: pool}
	if cfg.Storage.SeaweedFS.FilerURL != "" {
		blobs = storage.SeaweedFSBlobStore{FilerURL: cfg.Storage.SeaweedFS.FilerURL, Prefix: cfg.Storage.SeaweedFS.Prefix, NapCatBase: cfg.Storage.SeaweedFS.NapCatURL, Client: client}
	}
	options := transport.Options{
		SendMediaEnabled: cfg.QQ.SendMedia,
		Search:           searches,
		Models:           &transport.ModelAdmin{Store: modelStore, Gateway: gateway, Providers: names, Sources: providerStore},
		Tasks:            &store.Tasks{Pool: pool},
		Library:          &store.Library{Pool: pool, Account: cfg.QQ.AccountID, Blobs: blobs, Memory: mem},
		Relations:        &store.Relations{Pool: pool, Account: cfg.QQ.AccountID, QQAdminID: cfg.QQ.AdminID},
		Plugins:          plugins,
		RSI:              rsiService,
		Personas:         personaStore,
		Trace:            ring,
		Executions:       observability.Projector,
		Console:          &store.Console{Pool: pool, Account: cfg.QQ.AccountID, AdminID: cfg.QQ.AdminID, RSI: rsiService, Memory: mem, Blobs: blobs},
	}
	options.TestSurfURL = func(c context.Context, rawURL string) (store.SurfURLTestReport, error) {
		ledger, err := options.Console.Ledger(c)
		if err != nil {
			return store.SurfURLTestReport{}, err
		}
		ledger.Blobs = blobs
		return ledger.TestSurfURL(c, rawURL, gateway.StickerTag, gateway.ReviewProfileAvatar)
	}
	options.ExternalPlugins = &pluginhost.ExternalService{HTTPClient: client, AdminID: cfg.QQ.AdminID, Digest: gateway.DigestPlugin, CallbackURL: cfg.PluginCallbackURL, CallbackListen: cfg.HTTP.Listen, Open: func(c context.Context) (pluginhost.ExternalRepository, error) {
		ledger, err := options.Console.Ledger(c)
		if err != nil {
			return nil, err
		}
		return store.ExternalPlugins{Pool: pool, SourceID: ledger.SourceID, AdminID: cfg.QQ.AdminID}, nil
	}}
	options.PluginStore = &pluginhost.StoreService{
		Registries: store.PluginRegistries{Pool: pool}, External: options.ExternalPlugins, HTTPClient: client,
		Runner: &pluginhost.RunnerClient{BaseURL: cfg.PluginRunnerURL, Token: os.Getenv("LUNARVOW_PLUGIN_RUNNER_TOKEN"), Client: client},
		BuiltinIDs: func(c context.Context) ([]string, error) {
			list, err := plugins.List(c)
			if err != nil {
				return nil, err
			}
			ids := make([]string, 0, len(list))
			for _, p := range list {
				ids = append(ids, p.ID)
			}
			return ids, nil
		},
	}
	options.ExternalPlugins.Runner = options.PluginStore.Runner
	srv := &http.Server{
		ReadHeaderTimeout: 3 * time.Second,
		WriteTimeout:      30 * time.Second,
		ReadTimeout:       5 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelError),
	}
	listener, err := net.Listen("tcp", cfg.HTTP.Listen)
	if err != nil {
		return fault.New(fault.HTTP, "cannot bind http.listen; check address and port availability")
	}
	channelDB := &store.Store{Pool: pool}
	hub := channels.NewHub(channelDB)
	hub.OnAlert = func(a channels.PlatformAlert) {
		// Keep client-supplied reasons, peer IDs and arbitrary status text out of logs.
		label := func(v string) string {
			switch v {
			case "auth", "storage", "link", "global", "browse", "dm", "read", "write",
				"dm.read", "dm.write", "relation", "video.view", "conclusion", "subtitle", "comment", "danmaku", "dynamic.write",
				"content.browse", "browse_feed", "degraded", "draining", "open", "half_open", "closed", "expired", "missing", "invalid", "ready", "reset", "offline", "online", "ok", "circuit_open":
				return v
			}
			return "other"
		}
		log.Warn("gateway status changed", "source_id", a.SourceID, "scope", label(a.Scope), "state", label(a.Current), "revision", a.Revision, "until", a.Until)
	}
	var once sync.Once
	dm := channels.NewRuntime(hub, channelDB, gateway)
	options.HarvestFeedImages = func(c context.Context, feedID int64) (store.SurfImageHarvestReport, error) {
		ledger, err := options.Console.Ledger(c)
		if err != nil {
			return store.SurfImageHarvestReport{}, err
		}
		ledger.Blobs = blobs
		return ledger.HarvestLifeFeedImages(c, feedID, gateway.StickerTag, gateway.ReviewProfileAvatar, func(ctx context.Context, bvid string) ([]string, error) {
			ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()
			e, err := dm.InspectVideoFresh(ctx, channels.VideoRef{Platform: "bilibili", BVID: bvid})
			return channels.CommentImages(e), err
		})
	}
	dm.SetCommentImageCollector(channels.NewCommentImageCollector(func(ctx context.Context, raw []byte, source string) error {
		ledger, err := options.Console.Ledger(ctx)
		if err != nil {
			return err
		}
		return ledger.EvaluateCommentImage(ctx, raw, source, gateway.ClassifyCommentImage)
	}))
	var runner *scheduler.GatewayBrowseRunner
	browseRunner := func(source string) *scheduler.GatewayBrowseRunner {
		once.Do(func() {
			runner = &scheduler.GatewayBrowseRunner{Selector: gateway, Inspector: dm, Summarizer: gateway, Store: channelDB, Hub: hub, LifeFeedSourceID: source, WakeLifeFeed: options.WakeLifeFeed}
		})
		return runner
	}
	options.Gateway = &transport.GatewayAdmin{SendQQVideo: dm.TestQQVideo, VideoSummarizer: gateway, Store: channelDB, Hub: hub, BrowseNow: func(c context.Context, id string) (scheduler.GatewayBrowseSummary, error) {
		ledger, err := options.Console.Ledger(c)
		if err != nil {
			return scheduler.GatewayBrowseSummary{}, errors.New("gateway life feed source unavailable")
		}
		return browseRunner(ledger.SourceID).BrowseNow(c, id)
	}}
	options.BiliCat = bilicat.NewHandler(hub)
	options.Channel = channel.NewHandler(hub)
	channelCtx, stopChannels := context.WithCancel(ctx)
	channelDone := make(chan struct{})
	var lookup task.Lookup
	if searches.Configured() {
		lookup = searches
	}
	dm.Lookup = lookup
	dm.Ledger = options.Console.Ledger
	dm.QQSource = func(ctx context.Context) (string, error) {
		ledger, err := options.Console.Ledger(ctx)
		if err != nil {
			return "", err
		}
		return ledger.SourceID, nil
	}
	if cfg.QQ.ReverseWS || cfg.QQ.WebSocketURL != "" {
		background := qqruntime.NewBackgroundSignals()
		options.WakeProfile = background.WakeProfile
		options.WakeLifeFeed = background.WakeLifeFeed
		options.WakeSurf = background.WakeSurf
		policy := qq.NewPolicy(cfg.QQ.AccountID, cfg.QQ.DisabledGroups)
		policy.Redline = cfg.Redline
		policy.TrialGroup, policy.ProactiveDM, policy.SendMedia = cfg.QQ.TrialGroup, cfg.QQ.ProactiveDM, cfg.QQ.SendMedia
		qqClient := napcat.New(cfg.QQ.WebSocketURL, secrets.QQToken, cfg.QQ.AccountID, time.Duration(cfg.QQ.RequestTimeoutSeconds)*time.Second, client)
		if cfg.QQ.ReverseWS {
			qqClient = napcat.NewReverse(secrets.QQToken, cfg.QQ.AccountID, time.Duration(cfg.QQ.RequestTimeoutSeconds)*time.Second)
			options.OneBot = qqClient
		}
		dm.QQFriend = func(ctx context.Context, id string) bool {
			friends, e := qqClient.FriendIDs(ctx)
			return e == nil && slices.Contains(friends, id)
		}
		dm.SendQQ = func(ctx context.Context, b store.PlatformBinding, video qq.VideoShare, key string) error {
			c, stop := context.WithTimeout(ctx, 10*time.Second)
			defer stop()
			ledger, err := options.Console.Ledger(c)
			if err != nil {
				return err
			}
			if ledger.SourceID != b.QQSourceID {
				return channels.ErrVideoBinding
			}
			friends, err := qqClient.FriendIDs(c)
			if err != nil {
				return err
			}
			allowed, err := ledger.PushTargetAllowed(c, "dm", b.QQActorID, policy, friends)
			if err != nil {
				return err
			}
			if !allowed || !slices.Contains(friends, b.QQActorID) {
				return channels.ErrVideoBinding
			}
			return ledger.EnqueueBoundVideo(c, b, video, key)
		}
		if cfg.QQ.AdminID != "" {
			dm.NotifyBinding = func(c context.Context, b store.PlatformBinding) error {
				text := fmt.Sprintf("待审核的 QQ 绑定申请：%s 用户 %s（%s）申请绑定 QQ %s。", b.Platform, b.ExternalDisplayName, b.ExternalUserID, b.QQActorID)
				_, _, err := qqClient.Send(c, "send_private_msg", map[string]any{"user_id": cfg.QQ.AdminID, "message": text, "auto_escape": true}, "binding:"+b.GatewaySourceID+":"+b.ExternalUserID)
				return err
			}
		}
		pusher := qqruntime.ForwardPush{Client: qqClient, Account: cfg.QQ.AccountID, AdminID: cfg.QQ.AdminID, Log: log, Blobs: blobs,
			CheckTarget: func(c context.Context, kind, target string, friends []string) (bool, error) {
				ledger, err := options.Console.Ledger(c)
				if err != nil {
					return false, err
				}
				return ledger.PushTargetAllowed(c, kind, target, policy, friends)
			},
		}
		options.ExternalPlugins.Send = pusher.Forward
		options.ExternalPlugins.Prepare = pusher.Prepare
		options.Push = &transport.ForwardAdmin{AdminID: cfg.QQ.AdminID, Send: pusher.Forward}
		status.QQ = qqClient.Probe
		options.QQSummary = func(ctx context.Context) (qq.Summary, error) { return store.QQSummary(ctx, pool, cfg.QQ.AccountID) }
		qqCtx, stopQQ := context.WithCancel(ctx)
		options.Console.Memory = mem
		qqDone := make(chan struct{})
		go func() {
			defer close(qqDone)
			qqruntime.Runtime{RunGatewayBrowse: func(c context.Context, source string) {
				scheduler.RunGatewayBrowse(c, browseRunner(source), log)
			}, ForwardVideo: dm.ForwardFromQQ, VideoInspector: dm, WeatherCity: cfg.QQ.WeatherCity, RSSURLs: cfg.Surf.RSSURLs,
				Client: qqClient, Pool: pool, Policy: policy, Log: log, Chat: gateway, Lookup: lookup, Memory: mem,
				AdminID: cfg.QQ.AdminID, RSI: rsiService, Blobs: blobs, Signals: background, ExternalPlugins: options.ExternalPlugins,
			}.Run(qqCtx)
		}()
		defer func() { stopQQ(); <-qqDone }()
	} else if cfg.QQ.AccountID != "" {
		// An offline QQ transport does not prevent panel-only memory validation.
		work, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for work.Err() == nil {
				db, cancel := context.WithTimeout(work, 2*time.Second)
				ledger, err := options.Console.Ledger(db)
				cancel()
				if err == nil {
					ledger.Blobs = blobs
					ledger.StickerPatrol = gateway.PatrolStickers
					patrolDone := make(chan struct{})
					go func() { defer close(patrolDone); scheduler.RunStickerPatrol(work, ledger, log) }()
					policy := qq.NewPolicy(cfg.QQ.AccountID, cfg.QQ.DisabledGroups)
					policy.ProactiveDM = cfg.QQ.ProactiveDM
					scheduler.RunAdminTriggers(work, ledger, policy, nil, log)
					<-patrolDone
					return
				}
				select {
				case <-work.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}()
		defer func() { stop(); <-done }()
	}
	go func() { defer close(channelDone); dm.Run(channelCtx) }()
	defer func() { stopChannels(); <-channelDone }()
	srv.Handler = transport.NewHTTP(status, cfg.Admin.Username, secrets.AdminPassword, log, options)
	served := make(chan error, 1)
	go func() { served <- srv.Serve(listener) }()
	log.Info("服务已启动", "component", "http")
	select {
	case err := <-served:
		if !errors.Is(err, http.ErrServerClosed) {
			return fault.New(fault.HTTP, "HTTP server stopped unexpectedly")
		}
	case <-ctx.Done():
		log.Info("服务正在停止")
		shutdown, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdown); err != nil {
			_ = srv.Close()
			return fault.New(fault.HTTP, "HTTP shutdown timed out")
		}
		<-served
	}
	log.Info("服务已停止")
	return nil
}

func modelSettings(cfg config.Config, secrets config.ServiceSecrets) (map[string]model.Provider, model.Bindings, error) {
	providers := make(map[string]model.Provider)
	target := model.Target{Provider: cfg.Model.Mode, Model: cfg.Model.Mode}
	if cfg.Model.Mode == "openai_compatible" {
		providers["default"] = model.Provider{BaseURL: cfg.Model.GatewayURL(), Key: secrets.ModelAPIKey}
		target = model.Target{Provider: "default", Model: cfg.Model.ID}
	}
	const prefix = "LUNARVOW_MODEL_PROVIDER_"
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(key, prefix) || !strings.HasSuffix(key, "_BASE_URL") {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(key, prefix), "_BASE_URL")
		id := strings.ToLower(name)
		if !model.ValidProviderName(id) || id == "default" || id == "mock" || id == "disabled" {
			return nil, nil, fault.New(fault.Config, "invalid or reserved named model provider")
		}
		p := model.Provider{BaseURL: os.Getenv(key), Key: os.Getenv(prefix + name + "_API_KEY")}
		if !model.ValidProvider(p) {
			return nil, nil, fault.New(fault.Config, "named model providers require an HTTPS base URL and API Key")
		}
		providers[id] = p
	}
	bindings := model.Uniform(target)
	bindings["router"] = model.Target{Provider: "disabled"}
	if cfg.Model.RouterModel != "" && cfg.Model.RouterProvider != "disabled" {
		source := cfg.Model.RouterProvider
		if source == "" {
			source = "default"
		}
		if _, ok := providers[source]; !ok && source != "mock" {
			return nil, nil, fault.New(fault.Config, "router provider is not configured")
		}
		bindings["router"] = model.Target{Provider: source, Model: cfg.Model.RouterModel}
	}
	bindings["critic"] = model.Target{Provider: "disabled"}
	if cfg.RSI.CriticModel != "" && cfg.RSI.CriticProvider != "disabled" {
		source := cfg.RSI.CriticProvider
		if source == "" {
			source = "default"
		}
		if _, ok := providers[source]; !ok && source != "mock" {
			return nil, nil, fault.New(fault.Config, "critic provider is not configured")
		}
		bindings["critic"] = model.Target{Provider: source, Model: cfg.RSI.CriticModel}
	}
	if cfg.QQ.VisionModel != "" {
		source := cfg.QQ.VisionProvider
		if source == "" {
			source = "default"
		}
		if _, ok := providers[source]; !ok {
			return nil, nil, fault.New(fault.Config, "vision provider is not configured")
		}
		bindings["vision"] = model.Target{Provider: source, Model: cfg.QQ.VisionModel}
	}
	return providers, bindings, nil
}

func usage() error {
	return fault.New(fault.Config, "usage: bot [-config path] [serve | check-config | migrate up | migrate status | healthcheck | qq-inspect]")
}
