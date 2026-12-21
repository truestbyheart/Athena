package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("PORT", "")
	t.Setenv("DB_PATH", "")
	t.Setenv("WORKSPACE_ROOT", "")
	t.Setenv("SKILLS_GRAPH_PATH", "")
	t.Setenv("RUNTIME_SKILLS_DIR", "")
	t.Setenv("AGY_BIN", "")
	t.Setenv("AGY_TIMEOUT", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.Addr() != ":8080" {
		t.Errorf("Addr() = %q, want :8080", cfg.Addr())
	}
	if cfg.DBPath != "./data/athena.db" {
		t.Errorf("DBPath = %q, want ./data/athena.db", cfg.DBPath)
	}
	if cfg.WorkspaceRoot != "./data/workspaces" {
		t.Errorf("WorkspaceRoot = %q, want ./data/workspaces", cfg.WorkspaceRoot)
	}
	if cfg.RuntimeSkillsDir != "./runtime/skills" {
		t.Errorf("RuntimeSkillsDir = %q, want ./runtime/skills", cfg.RuntimeSkillsDir)
	}
	if cfg.AGYTimeout != DefaultAGYTimeout {
		t.Errorf("AGYTimeout = %s, want %s", cfg.AGYTimeout, DefaultAGYTimeout)
	}
}

func TestLoadOverridesAndValidation(t *testing.T) {
	t.Setenv("PORT", "9090")
	t.Setenv("DB_PATH", "/data/athena.db")
	t.Setenv("AGY_TIMEOUT", "45s")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.Addr() != ":9090" {
		t.Errorf("Addr() = %q, want :9090", cfg.Addr())
	}
	if cfg.DBPath != "/data/athena.db" {
		t.Errorf("DBPath = %q, want /data/athena.db", cfg.DBPath)
	}
	if cfg.AGYTimeout != 45*time.Second {
		t.Errorf("AGYTimeout = %s, want 45s", cfg.AGYTimeout)
	}

	// Explicit 0 / 0s opts into indefinite (no deadline).
	for _, rawZero := range []string{"0", "0s"} {
		t.Setenv("AGY_TIMEOUT", rawZero)
		zeroCfg, err := Load()
		if err != nil {
			t.Fatalf("Load() with AGY_TIMEOUT=%q unexpected error: %v", rawZero, err)
		}
		if zeroCfg.AGYTimeout != 0 {
			t.Errorf("AGY_TIMEOUT=%q -> AGYTimeout = %s, want 0s", rawZero, zeroCfg.AGYTimeout)
		}
	}

	t.Setenv("AGY_TIMEOUT", "not-a-duration")
	if _, err := Load(); err == nil {
		t.Fatal("Load() expected error for invalid AGY_TIMEOUT, got nil")
	}

	t.Setenv("AGY_TIMEOUT", "-5s")
	if _, err := Load(); err == nil {
		t.Fatal("Load() expected error for negative AGY_TIMEOUT, got nil")
	}

	t.Setenv("AGY_TIMEOUT", "30s")
	t.Setenv("AGY_AUTH_MODE", "google_subscription")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() unexpected error for google_subscription: %v", err)
	}
	if cfg.AGYAuthMode != "google_subscription" {
		t.Errorf("AGYAuthMode = %q, want google_subscription", cfg.AGYAuthMode)
	}

	t.Setenv("AGY_AUTH_MODE", "invalid_mode")
	if _, err := Load(); err == nil {
		t.Fatal("Load() expected error for invalid AGY_AUTH_MODE, got nil")
	}
}

func TestDisableDeveloperLoginEnv(t *testing.T) {
	t.Setenv("GOOGLE_CLIENT_ID", "")
	t.Setenv("GOOGLE_CLIENT_SECRET", "")
	t.Setenv("ALLOW_DEMO_LOGIN", "")
	t.Setenv("DISABLE_DEVELOPER_LOGIN", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() default: %v", err)
	}
	if !cfg.AllowDemoLogin {
		t.Fatalf("expected AllowDemoLogin=true by default when Google OAuth is unset")
	}

	// Setting DISABLE_DEVELOPER_LOGIN=true removes developer login even if ALLOW_DEMO_LOGIN=true.
	t.Setenv("ALLOW_DEMO_LOGIN", "true")
	t.Setenv("DISABLE_DEVELOPER_LOGIN", "true")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() with DISABLE_DEVELOPER_LOGIN=true: %v", err)
	}
	if cfg.AllowDemoLogin {
		t.Fatalf("expected AllowDemoLogin=false when DISABLE_DEVELOPER_LOGIN=true")
	}

	t.Setenv("DISABLE_DEVELOPER_LOGIN", "1")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() with DISABLE_DEVELOPER_LOGIN=1: %v", err)
	}
	if cfg.AllowDemoLogin {
		t.Fatalf("expected AllowDemoLogin=false when DISABLE_DEVELOPER_LOGIN=1")
	}
}
