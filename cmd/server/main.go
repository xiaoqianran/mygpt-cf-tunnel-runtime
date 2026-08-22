package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/xiaoqianran/mygpt-cf-tunnel-runtime/internal/api"
	runtimepkg "github.com/xiaoqianran/mygpt-cf-tunnel-runtime/internal/runtime"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	addr := env("MYGPT_ADDR", "127.0.0.1:8787")
	token := os.Getenv("MYGPT_TOKEN")
	if token == "" {
		logger.Error("MYGPT_TOKEN is required")
		os.Exit(1)
	}

	rt := runtimepkg.New(runtimepkg.DefaultConfig())
	server := &http.Server{
		Addr:              addr,
		Handler:           api.New(rt, token, logger).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		rt.Close()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			logger.Error("shutdown server", "error", err)
		}
	}()

	logger.Info("runtime listening", "addr", addr)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
