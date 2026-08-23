package main

import (
	"fmt"
	"os"
	"strconv"
	"time"

	runtimepkg "github.com/xiaoqianran/mygpt-cf-tunnel-runtime/internal/runtime"
)

type config struct {
	addr    string
	token   string
	runtime runtimepkg.Config
}

func loadConfig() (config, error) {
	cfg := config{
		addr:    env("MYGPT_ADDR", "127.0.0.1:8787"),
		token:   os.Getenv("MYGPT_TOKEN"),
		runtime: runtimepkg.DefaultConfig(),
	}
	if cfg.token == "" {
		return config{}, fmt.Errorf("MYGPT_TOKEN is required")
	}

	var err error
	if cfg.runtime.ForegroundWait, err = envDuration("MYGPT_FOREGROUND_WAIT", cfg.runtime.ForegroundWait); err != nil {
		return config{}, err
	}
	if cfg.runtime.ObserveWait, err = envDuration("MYGPT_OBSERVE_WAIT", cfg.runtime.ObserveWait); err != nil {
		return config{}, err
	}
	if cfg.runtime.ExecutionLimit, err = envDuration("MYGPT_EXECUTION_LIMIT", cfg.runtime.ExecutionLimit); err != nil {
		return config{}, err
	}
	if cfg.runtime.TerminateGrace, err = envDuration("MYGPT_TERMINATE_GRACE", cfg.runtime.TerminateGrace); err != nil {
		return config{}, err
	}
	if cfg.runtime.CompletedTTL, err = envDuration("MYGPT_COMPLETED_TTL", cfg.runtime.CompletedTTL); err != nil {
		return config{}, err
	}
	if cfg.runtime.MaxTasks, err = envInt("MYGPT_MAX_TASKS", cfg.runtime.MaxTasks); err != nil {
		return config{}, err
	}
	if cfg.runtime.MaxOutputBytes, err = envInt("MYGPT_MAX_OUTPUT_BYTES", cfg.runtime.MaxOutputBytes); err != nil {
		return config{}, err
	}
	return cfg, nil
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func envDuration(key string, fallback time.Duration) (time.Duration, error) {
	value := os.Getenv(key)
	if value == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return parsed, nil
}

func envInt(key string, fallback int) (int, error) {
	value := os.Getenv(key)
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return parsed, nil
}
