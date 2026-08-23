package main

import (
	"testing"
	"time"
)

func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"MYGPT_ADDR",
		"MYGPT_TOKEN",
		"MYGPT_FOREGROUND_WAIT",
		"MYGPT_OBSERVE_WAIT",
		"MYGPT_EXECUTION_LIMIT",
		"MYGPT_TERMINATE_GRACE",
		"MYGPT_COMPLETED_TTL",
		"MYGPT_MAX_TASKS",
		"MYGPT_MAX_OUTPUT_BYTES",
	} {
		t.Setenv(key, "")
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("MYGPT_TOKEN", "secret")

	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.addr != "127.0.0.1:8787" {
		t.Fatalf("addr = %q", cfg.addr)
	}
	if cfg.runtime.ForegroundWait != 8*time.Second || cfg.runtime.MaxTasks != 128 {
		t.Fatalf("unexpected runtime defaults: %+v", cfg.runtime)
	}
}

func TestLoadConfigOverridesRuntimePolicy(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("MYGPT_TOKEN", "secret")
	t.Setenv("MYGPT_FOREGROUND_WAIT", "3s")
	t.Setenv("MYGPT_MAX_TASKS", "32")

	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.runtime.ForegroundWait != 3*time.Second || cfg.runtime.MaxTasks != 32 {
		t.Fatalf("unexpected runtime config: %+v", cfg.runtime)
	}
}

func TestLoadConfigRejectsInvalidEnvironmentValue(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("MYGPT_TOKEN", "secret")
	t.Setenv("MYGPT_EXECUTION_LIMIT", "later")
	if _, err := loadConfig(); err == nil {
		t.Fatal("loadConfig accepted invalid duration")
	}
}

func TestLoadConfigRequiresToken(t *testing.T) {
	clearConfigEnv(t)
	if _, err := loadConfig(); err == nil {
		t.Fatal("loadConfig accepted empty token")
	}
}
