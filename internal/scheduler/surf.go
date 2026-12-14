package scheduler

import (
	"context"
	"go.opentelemetry.io/otel/attribute"
	"log/slog"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/store"
	"lunarvow/internal/task"
	"lunarvow/internal/telemetry"
	"lunarvow/internal/worker/surf"
	"time"
)

type SurfSignals struct {
	Manual       <-chan struct{}
	LifeFeed     func()
	Plugins      SurfPlugins
	TagSticker   func(context.Context, string, func(context.Context) bool) (string, error)
	ReviewAvatar store.AvatarReviewer
}

func RunSurf(ctx context.Context, s *store.QQStore, w surf.Worker, log *slog.Logger, signals ...SurfSignals) {
	if len(w.RSSURLs) > 0 && w.RSS == nil {
		w.RSS = &surf.RSSFetcher{}
	}
	var signal SurfSignals
	if len(signals) > 0 {
		signal = signals[0]
	}
	repeatWake(ctx, 30*time.Second, signal.Manual, func(manual bool) {
		if w.Lookup == nil && len(w.RSSURLs) == 0 && signal.Plugins == nil {
			if manual {
				log.Warn("自主上网未执行", "code", "surf_unavailable", "reason", "search_unconfigured")
			}
			return
		}
		now := time.Now()
		db, stop := context.WithTimeout(ctx, 3*time.Second)
		var slot int
		var ok bool
		var err error
		if manual {
			slot, err = s.ClaimManualSurf(db, now)
			ok = err == nil
		} else {
			slot, ok, err = s.ClaimSurf(db, now)
		}
		stop()
		if err != nil {
			log.Warn("自主上网领取延后", "code", "surf_failed", "stage", "claim", "reason", failureReason(err))
			return
		}
		if !ok {
			return
		}
		items := 2
		ctx, span := telemetry.Root(ctx, "scheduler.surf", "surf", attribute.Bool("manual", manual), attribute.Int("slot", slot))
		defer span.End()
		cfgCtx, cfgStop := context.WithTimeout(ctx, 2*time.Second)
		if cfg, cfgErr := s.ScheduleConfig(cfgCtx); cfgErr == nil && cfg.SurfItemsPerRun > 0 {
			items = cfg.SurfItemsPerRun
		}
		cfgStop()
		log.InfoContext(ctx, "自主上网开始", "manual", manual, "slot", slot, "items", items)
		work, cancel := context.WithTimeout(ctx, time.Duration(50+max(0, items-2)*5)*time.Second)
		tags, err := s.SurfTags(work)
		stage := "material"
		var hits []task.Hit
		added := 0
		if err == nil {
			stage = "explore"
			hits, added, err = collectSurfMaterials(work, w, signal.Plugins, tags, items, log)
		}
		cancel()
		save, finish := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		saveErr := s.FinishSurf(save, now, slot, hits, err != nil)
		finish()
		if saveErr != nil {
			telemetry.Fail(span, "surf_save_failed", "")
			log.WarnContext(ctx, "自主上网保存延后", "code", "surf_failed", "stage", "save", "reason", failureReason(saveErr))
			return
		}
		if err != nil && ctx.Err() == nil {
			telemetry.Fail(span, "surf_failed", failureReason(err))
			log.WarnContext(ctx, "自主上网本轮结束", "code", "surf_failed", "stage", stage, "reason", failureReason(err))
			return
		}

		mediaCtx, stopMedia := context.WithTimeout(ctx, 4*time.Minute)
		var candidates []struct{ URL, Referer string }
		for _, h := range hits {
			for _, u := range h.Images {
				candidates = append(candidates, struct{ URL, Referer string }{URL: u, Referer: h.URL})
			}
		}
		if added > 0 {
			candidates = append(candidates, s.RecentLifeFeedImageSources(mediaCtx, now.Add(-1*time.Minute), 8)...)
		}
		if len(candidates) > 0 {
			if signal.TagSticker != nil {
				if _, e := s.HarvestSurfImages(mediaCtx, "surf", candidates, signal.TagSticker, signal.ReviewAvatar, 6, false); e != nil {
					log.WarnContext(ctx, "上网见闻抓图延后", "code", "surf_media_failed", "reason", e.Error())
				}
			} else if signal.ReviewAvatar != nil {
				if e := s.CollectSurfAvatars(mediaCtx, hits, signal.ReviewAvatar); e != nil {
					log.WarnContext(ctx, "上网头像候选收录延后", "code", "surf_avatar_failed")
				}
			}
		}
		stopMedia()
		span.SetAttributes(attribute.Int("hits", len(hits)), attribute.Int("plugin_items", added))
		log.InfoContext(ctx, "自主上网完成", "manual", manual, "hits", len(hits), "plugin_items", added, "candidate_images", len(candidates))
		if (len(hits) > 0 || added > 0) && signal.LifeFeed != nil {
			signal.LifeFeed()
		}
	})
}

// SurfPlugins is supplied by the same plugin platform service used by the admin API.
type SurfPlugins interface {
	ActivePullPlugins(context.Context) ([]store.ExternalPlugin, error)
	PullPlugin(context.Context, string, pluginhost.PullRequest) (pluginhost.PullResponse, error)
	ImportPulledItems(context.Context, string, []pluginhost.PullItem) (int, error)
}

func collectSurfMaterials(ctx context.Context, w surf.Worker, plugins SurfPlugins, tags task.SurfContext, limit int, log *slog.Logger) ([]task.Hit, int, error) {
	added := 0
	if plugins != nil {
		// Charge only discovery/pull IO to this budget; media ingestion has its own timeout.
		remaining := 25 * time.Second
		started := time.Now()
		discovery, cancel := context.WithTimeout(ctx, 3*time.Second)
		list, err := plugins.ActivePullPlugins(discovery)
		cancel()
		remaining -= time.Since(started)
		if err != nil {
			log.Warn("插件资讯发现延后", "code", "plugin_pull_list_failed")
		}
		for i, p := range list {
			if added >= limit || ctx.Err() != nil || remaining <= 0 {
				break
			}
			// Reserve a fair share for later plugins if this one is slow or offline.
			pull, stopPull := context.WithTimeout(ctx, min(18*time.Second, remaining/time.Duration(len(list)-i)))
			started = time.Now()
			result, e := plugins.PullPlugin(pull, p.PluginID, pluginhost.PullRequest{Keywords: tags.Interests, Limit: limit - added, FetchArticle: true})
			stopPull()
			remaining -= time.Since(started)
			if e != nil {
				log.Warn("插件资讯拉取跳过", "code", "plugin_pull_failed", "plugin_id", p.PluginID)
				continue
			}
			ingest, stopIngest := context.WithTimeout(ctx, 15*time.Second)
			n, e := plugins.ImportPulledItems(ingest, p.PluginID, result.Items)
			stopIngest()
			added += n
			if e != nil {
				log.Warn("插件资讯入库延后", "code", "plugin_pull_ingest_failed", "plugin_id", p.PluginID)
			}
		}
	}
	if added >= limit {
		return nil, added, nil
	}
	hits, err := w.Run(ctx, true, tags, limit-added)
	if err != nil && added > 0 {
		log.Warn("网页资讯暂不可用", "code", "surf_web_failed")
		err = nil
	}
	return hits, added, err
}
