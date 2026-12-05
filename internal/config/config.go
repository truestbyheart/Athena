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
	Port                     string
	DBPath                   string
	WorkspaceRoot            string
	SkillsGraphPath          string
	RuntimeSkillsDir         string
	AGYBin                   string
	AGYTimeout               time.Duration
	AGYModel                 string
	AGYEffort                string
	AGYMode                  string
	AGYAuthMode              string // auto | api_key | google_subscription
	GoogleClientID           string
	GoogleRedirectURL        string
	GoogleIncludeGeminiScope bool
	LogLevel                 string
	LogFormat                string
}

// Load reads runtime configuration from environment variables with
// container-friendly defaults.
func Load() (Config, error) {
	cfg := Config{
		Port:                     envOr("PORT", "8080"),
		DBPath:                   envOr("DB_PATH", "./data/athena.db"),
		WorkspaceRoot:            envOr("WORKSPACE_ROOT", "/tmp/workspaces"),
		SkillsGraphPath:          envOr("SKILLS_GRAPH_PATH", "./skills.json"),
		RuntimeSkillsDir:         envOr("RUNTIME_SKILLS_DIR", "./runtime/skills"),
		AGYBin:                   envOr("AGY_BIN", "agy"),
		AGYTimeout:               2 * time.Minute,
		AGYModel:                 envOr("AGY_MODEL", "gemini-3.8-flash-low"),
		AGYEffort:                envOr("AGY_EFFORT", "low"),
		AGYMode:                  envOr("AGY_MODE", "accept-edits"),
		AGYAuthMode:              strings.ToLower(envOr("AGY_AUTH_MODE", "auto")),
		GoogleClientID:           strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_ID")),
		GoogleRedirectURL:        envOr("GOOGLE_REDIRECT_URL", "http://localhost:8080/auth/google/callback"),
		GoogleIncludeGeminiScope: strings.ToLower(envOr("GOOGLE_INCLUDE_GEMINI_SCOPE", "true")) != "false",
		LogLevel:                 strings.ToLower(envOr("LOG_LEVEL", "info")),
		LogFormat:                strings.ToLower(envOr("LOG_FORMAT", "text")),
	}

	switch cfg.AGYAuthMode {
	case "auto", "api_key", "google_subscription":
	default:
		return Config{}, fmt.Errorf("invalid AGY_AUTH_MODE %q (must be auto, api_key, or google_subscription)", cfg.AGYAuthMode)
	}

	switch cfg.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return Config{}, fmt.Errorf("invalid LOG_LEVEL %q (must be debug, info, warn, or error)", cfg.LogLevel)
	}
	switch cfg.LogFormat {
	case "text", "json":
	default:
		return Config{}, fmt.Errorf("invalid LOG_FORMAT %q (must be text or json)", cfg.LogFormat)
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

// GoogleOAuthEnabled reports whether both Google OAuth client ID and secret are configured.
func (c Config) GoogleOAuthEnabled() bool {
	return c.GoogleClientID != "" && strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_SECRET")) != ""
}

// GoogleClientSecret reads GOOGLE_CLIENT_SECRET directly from the environment
// so the secret is never stored inside Config structs or logs.
func GoogleClientSecret() string {
	return strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_SECRET"))
}

// SessionSecret reads SESSION_SECRET directly from the environment, falling back
// to an ephemeral process-local default for local/demo runs.
func SessionSecret() string {
	if v := strings.TrimSpace(os.Getenv("SESSION_SECRET")); v != "" {
		return v
	}
	return "athena-local-dev-session-secret"
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
