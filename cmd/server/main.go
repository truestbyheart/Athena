package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"athena/internal/agent"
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
	runner.Effort = cfg.AGYEffort
	runner.Mode = cfg.AGYMode
	appServer := athenahttp.NewServer(dbRepo, graph, runner, broker, cfg.AGYBin)

	httpSrv := &http.Server{
		Addr:              cfg.Addr(),
		Handler:           appServer,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("starting athena server", "addr", cfg.Addr(), "db_path", cfg.DBPath)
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
