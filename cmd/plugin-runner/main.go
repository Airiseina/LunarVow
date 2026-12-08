package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"lunarvow/internal/pluginrunner"
)

func main() {
	if err := run(); err != nil {
		slog.Error("plugin runner stopped", "error", err)
		os.Exit(1)
	}
}
func run() error {
	addr := os.Getenv("LUNARVOW_RUNNER_LISTEN")
	if addr == "" {
		addr = "0.0.0.0:8099"
	}
	dir := os.Getenv("LUNARVOW_RUNNER_DATA_DIR")
	if dir == "" {
		dir = "/data/plugins"
	}
	m, err := pluginrunner.New(dir, os.Getenv("LUNARVOW_PLUGIN_RUNNER_TOKEN"))
	if err != nil {
		return err
	}
	defer m.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := &http.Server{Addr: addr, Handler: m, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Minute, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe() }()
	go m.Restore(ctx)
	select {
	case err = <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	childrenDone := make(chan struct{})
	go func() { m.Close(); close(childrenDone) }()
	if err = server.Shutdown(shutdown); err != nil {
		_ = server.Close()
	}
	<-childrenDone
	return err
}
