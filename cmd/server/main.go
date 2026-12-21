package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"athena/internal/agent"
	"athena/internal/auth"
	"athena/internal/config"
	"athena/internal/domain"
	athenahttp "athena/internal/http"
	"athena/internal/repo"
)

func main() {
	if err := run(); err != nil {
		slog.Error("athena server exited with error", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	initLogger(cfg)

	dbRepo, err := repo.Open(ctx, cfg.DBPath)
	if err != nil {
		return fmt.Errorf("open repo: %w", err)
	}
	defer func() {
		if closeErr := dbRepo.Close(); closeErr != nil {
			slog.Error("close sqlite repo", "err", closeErr)
		}
	}()

	graph, err := domain.LoadSkillGraph(cfg.SkillsGraphPath)
	if err != nil {
		return fmt.Errorf("load skill graph: %w", err)
	}

	broker := agent.NewBroker()
	runner := agent.NewRunner(cfg.WorkspaceRoot, cfg.RuntimeSkillsDir, cfg.AGYBin, cfg.AGYTimeout, broker)
	runner.Model = cfg.AGYModel
	runner.FastModel = cfg.AGYFastModel
	runner.Effort = cfg.AGYEffort
	runner.Mode = cfg.AGYMode
	runner.DeterministicMentor = cfg.AGYDeterministicMentor
	runner.KB = dbRepo
	runner.Silo = dbRepo
	// Restore persisted AI model/effort/mode preferences if configured via UI.
	savedModel, _ := dbRepo.GetAppSetting(ctx, "agy_model")
	savedEffort, _ := dbRepo.GetAppSetting(ctx, "agy_effort")
	savedMode, _ := dbRepo.GetAppSetting(ctx, "agy_mode")
	if savedModel != "" || savedMode != "" {
		m, e, md := runner.GetRuntimeSettings()
		if savedModel != "" {
			m = savedModel
		}
		if savedEffort != "" || savedModel != "" {
			e = savedEffort
		}
		if savedMode != "" {
			md = savedMode
		}
		runner.SetRuntimeSettings(m, e, md)
	}
	if rootErr := agent.EnsureGlobalRuntimeRoot(cfg.WorkspaceRoot, cfg.RuntimeSkillsDir); rootErr != nil {
		slog.Warn("ensure global runtime root failed", "workspace_root", cfg.WorkspaceRoot, "err", rootErr)
	}
	if recovered, recErr := dbRepo.RecoverStaleGeneratingExams(ctx); recErr != nil {
		slog.Warn("recover stale generating exams failed", "err", recErr)
	} else if recovered > 0 {
		slog.Info("recovered stale generating exams to error state", "count", recovered)
	}
	appServer := athenahttp.NewServer(dbRepo, graph, runner, broker, cfg.AGYBin)
	authMgr := &auth.Manager{
		ClientID:           cfg.GoogleClientID,
		ClientSecret:       config.GoogleClientSecret(),
		RedirectURL:        cfg.GoogleRedirectURL,
		IncludeGeminiScope: cfg.GoogleIncludeGeminiScope,
		SessionSecret:      config.SessionSecret(),
		SecureCookies:      strings.HasPrefix(strings.ToLower(cfg.GoogleRedirectURL), "https://"),
	}
	appServer.SetAuth(authMgr, cfg.AGYAuthMode)
	appServer.SetAllowDemoLogin(cfg.AllowDemoLogin)
	appServer.InitAgyAuth(ctx)

	if cfg.AGYAuthMode == "google_subscription" {
		if home, err := os.UserHomeDir(); err == nil {
			if _, statErr := os.Stat(home + "/.gemini"); statErr != nil {
				slog.Warn("agy google_subscription mode active but ~/.gemini credentials directory not found; agy runs may fall back", "home", home)
			}
		}
	}

	httpSrv := &http.Server{
		Addr:              cfg.Addr(),
		Handler:           appServer,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("starting athena server",
			"addr", cfg.Addr(),
			"db_path", cfg.DBPath,
			"agy_bin", cfg.AGYBin,
			"agy_model", cfg.AGYModel,
			"agy_effort", cfg.AGYEffort,
			"agy_mode", cfg.AGYMode,
			"agy_auth_mode", cfg.AGYAuthMode,
			"agy_timeout", cfg.AGYTimeout.String(),
			"gemini_api_key_set", strings.TrimSpace(os.Getenv("GEMINI_API_KEY")) != "",
			"google_oauth_enabled", cfg.GoogleOAuthEnabled(),
			"log_level", cfg.LogLevel,
			"log_format", cfg.LogFormat,
		)
		if serveErr := httpSrv.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- fmt.Errorf("listen and serve: %w", serveErr)
			return
		}
		errCh <- nil
	}()

	select {
	case serveErr := <-errCh:
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = appServer.Shutdown(shutdownCtx)
		return serveErr
	case <-ctx.Done():
		slog.Info("shutting down athena server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		var shutdownErr error
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			shutdownErr = fmt.Errorf("shutdown http server: %w", err)
		}
		if err := appServer.Shutdown(shutdownCtx); err != nil && shutdownErr == nil {
			shutdownErr = fmt.Errorf("shutdown app server: %w", err)
		}
		return shutdownErr
	}
}

func initLogger(cfg config.Config) {
	var level slog.Level
	switch cfg.LogLevel {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}
	opts := &slog.HandlerOptions{
		Level:     level,
		AddSource: level == slog.LevelDebug,
	}
	var handler slog.Handler
	if cfg.LogFormat == "json" {
		handler = slog.NewJSONHandler(os.Stdout, opts)
	} else {
		handler = slog.NewTextHandler(os.Stdout, opts)
	}
	slog.SetDefault(slog.New(handler))
}
