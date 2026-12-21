package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

// DefaultAGYTimeout is the default per-call deadline for agy subprocesses.
// Set AGY_TIMEOUT=0 explicitly to opt into indefinite runs.
const DefaultAGYTimeout = 2 * time.Minute

var (
	ephemeralSecretOnce sync.Once
	ephemeralSecret     string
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
	AGYFastModel             string
	AGYEffort                string
	AGYMode                  string
	AGYAuthMode              string // auto | api_key | google_subscription
	AGYDeterministicMentor   bool
	GoogleClientID           string
	GoogleRedirectURL        string
	GoogleIncludeGeminiScope bool
	AllowDemoLogin           bool
	LogLevel                 string
	LogFormat                string
}

// Load reads runtime configuration from environment variables with
// container-friendly defaults.
func Load() (Config, error) {
	cfg := Config{
		Port:                     envOr("PORT", "8080"),
		DBPath:                   envOr("DB_PATH", "./data/athena.db"),
		WorkspaceRoot:            envOr("WORKSPACE_ROOT", "./data/workspaces"),
		SkillsGraphPath:          envOr("SKILLS_GRAPH_PATH", "./skills.json"),
		RuntimeSkillsDir:         envOr("RUNTIME_SKILLS_DIR", "./runtime/skills"),
		AGYBin:                   envOr("AGY_BIN", "agy"),
		AGYTimeout:               DefaultAGYTimeout, // 0 = indefinite (explicit opt-in)
		AGYModel:                 envOr("AGY_MODEL", "gemini-4-neon-medium"),
		AGYFastModel:             envOr("AGY_FAST_MODEL", "gemini-3.8-flash-low"),
		AGYEffort:                envOr("AGY_EFFORT", ""),
		AGYMode:                  envOr("AGY_MODE", "accept-edits"),
		AGYAuthMode:              strings.ToLower(envOr("AGY_AUTH_MODE", "auto")),
		AGYDeterministicMentor:   isTruthyEnv(os.Getenv("AGY_DETERMINISTIC_MENTOR")),
		GoogleClientID:           strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_ID")),
		GoogleRedirectURL:        envOr("GOOGLE_REDIRECT_URL", "http://localhost:8080/auth/google/callback"),
		GoogleIncludeGeminiScope: strings.ToLower(envOr("GOOGLE_INCLUDE_GEMINI_SCOPE", "true")) != "false",
		LogLevel:                 strings.ToLower(envOr("LOG_LEVEL", "info")),
		LogFormat:                strings.ToLower(envOr("LOG_FORMAT", "text")),
	}

	if isTruthyEnv(os.Getenv("DISABLE_DEVELOPER_LOGIN")) {
		cfg.AllowDemoLogin = false
	} else if rawDemo := strings.TrimSpace(os.Getenv("ALLOW_DEMO_LOGIN")); rawDemo != "" {
		cfg.AllowDemoLogin = strings.EqualFold(rawDemo, "true") || rawDemo == "1"
	} else {
		// Default demo login ON only when Google OAuth is not configured.
		cfg.AllowDemoLogin = !cfg.GoogleOAuthEnabled()
	}

	if cfg.GoogleOAuthEnabled() && strings.TrimSpace(os.Getenv("SESSION_SECRET")) == "" {
		return Config{}, fmt.Errorf("SESSION_SECRET is required when Google OAuth is enabled")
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
		if d < 0 {
			return Config{}, fmt.Errorf("AGY_TIMEOUT must be >= 0 (0 = indefinite), got %s", d)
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
// to a cryptographically random ephemeral secret generated once per process.
func SessionSecret() string {
	if v := strings.TrimSpace(os.Getenv("SESSION_SECRET")); v != "" {
		return v
	}
	ephemeralSecretOnce.Do(func() {
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			ephemeralSecret = fmt.Sprintf("ephemeral-%d", time.Now().UnixNano())
			return
		}
		ephemeralSecret = hex.EncodeToString(b[:])
	})
	return ephemeralSecret
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func isTruthyEnv(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
