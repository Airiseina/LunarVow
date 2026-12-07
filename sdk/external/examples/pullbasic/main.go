package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"

	"github.com/Airiseina/LunarVow/sdk/external"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	client := external.New(os.Getenv("LUNARVOW_BASE_URL"), os.Getenv("LUNARVOW_PLUGIN_ID"), os.Getenv("LUNARVOW_PLUGIN_TOKEN"))
	logs := external.NewRingLogHandler(slog.NewTextHandler(os.Stderr, nil))
	runner := external.Runner{Client: client, Log: logs, Manifest: external.Manifest{PluginID: os.Getenv("LUNARVOW_PLUGIN_ID"), Name: "见闻示例", Version: "1.0", Capabilities: []string{external.CapLifeFeed}, ConfigSchema: external.Schema(external.String("topic").Title("主题").Default("日常").Order(1).Group("基础")), Actions: []external.Action{{ID: "refresh", Label: "采集一次"}}}}
	runner.OnConfigChange = func(cfg external.Sync) { slog.New(logs).Info("配置已同步", "version", cfg.ConfigVersion) }
	runner.HandleCommand = func(ctx context.Context, cmd external.Command) (string, error) {
		_, err := client.ReportLifeFeed(ctx, external.LifeFeed{IdempotencyKey: fmt.Sprintf("example:%d", cmd.ID), Kind: "article", Title: "今天的公开见闻", Text: "收集到的一段公开素材"})
		return "已上报", err
	}
	if err := runner.Run(ctx); err != nil {
		slog.New(logs).Error("插件停止", "error", err)
	}
}
