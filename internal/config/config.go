package config

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// Config holds runtime settings for Athena.
// Secrets such as GEMINI_API_KEY are intentionally excluded from Config so they
// are never accidentally serialized or logged; subprocesses inherit them from
// the process environment.
type Config struct {
	Port             string
	DBPath           string
	WorkspaceRoot    string
	SkillsGraphPath  string
	RuntimeSkillsDir string
	AGYBin           string
	AGYTimeout       time.Duration
	AGYModel         string
	AGYEffort        string
	AGYMode          string
}

// Load reads runtime configuration from environment variables with
// container-friendly defaults.
func Load() (Config, error) {
	cfg := Config{
		Port:             envOr("PORT", "8080"),
		DBPath:           envOr("DB_PATH", "./data/athena.db"),
		WorkspaceRoot:    envOr("WORKSPACE_ROOT", "/tmp/workspaces"),
		SkillsGraphPath:  envOr("SKILLS_GRAPH_PATH", "./skills.json"),
		RuntimeSkillsDir: envOr("RUNTIME_SKILLS_DIR", "./runtime/skills"),
		AGYBin:           envOr("AGY_BIN", "agy"),
		AGYTimeout:       2 * time.Minute,
		AGYModel:         strings.TrimSpace(os.Getenv("AGY_MODEL")),
		AGYEffort:        strings.TrimSpace(os.Getenv("AGY_EFFORT")),
		AGYMode:          envOr("AGY_MODE", "accept-edits"),
	}

	if rawTimeout := strings.TrimSpace(os.Getenv("AGY_TIMEOUT")); rawTimeout != "" {
		d, err := time.ParseDuration(rawTimeout)
		if err != nil {
			return Config{}, fmt.Errorf("parse AGY_TIMEOUT %q: %w", rawTimeout, err)
		}
		if d <= 0 {
			return Config{}, fmt.Errorf("AGY_TIMEOUT must be positive, got %s", d)
		}
		cfg.AGYTimeout = d
	}

	return cfg, nil
}

// Addr returns the HTTP listen address (e.g. ":8080").
func (c Config) Addr() string {
	if strings.HasPrefix(c.Port, ":") {
		return c.Port
	}
	return ":" + c.Port
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
