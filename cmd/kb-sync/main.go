package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"athena/internal/agent"
	"athena/internal/config"
	"athena/internal/domain"
	"athena/internal/kb"
	"athena/internal/repo"
)

func main() {
	if err := run(); err != nil {
		slog.Error("kb-sync exited with error", "err", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		lang     string
		dbPath   string
		maxPages int
		dryRun   bool
		noAgy    bool
	)
	flag.StringVar(&lang, "lang", "go", "official language source to sync (e.g. go, rust, python, typescript, antigravity, or all)")
	flag.StringVar(&dbPath, "db", "", "path to SQLite database (defaults to ATHENA_DB_PATH / config default)")
	flag.IntVar(&maxPages, "max-pages", kb.DefaultMaxLLMSPages, "maximum pages to fetch for llms.txt sources")
	flag.BoolVar(&dryRun, "dry-run", false, "fetch and chunk without writing to SQLite")
	flag.BoolVar(&noAgy, "no-agy", false, "skip agy distillation and use deterministic heading-aware chunking only")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if strings.TrimSpace(dbPath) != "" {
		cfg.DBPath = dbPath
	}

	sources, err := resolveSources(lang)
	if err != nil {
		return err
	}

	var dbRepo *repo.Repo
	if !dryRun {
		dbRepo, err = repo.Open(ctx, cfg.DBPath)
		if err != nil {
			return fmt.Errorf("open sqlite repo %q: %w", cfg.DBPath, err)
		}
		defer func() {
			if closeErr := dbRepo.Close(); closeErr != nil {
				slog.Error("close sqlite repo", "err", closeErr)
			}
		}()
	}

	fetcher := kb.NewFetcher()
	var runner *agent.Runner
	if !noAgy {
		broker := agent.NewBroker()
		runner = agent.NewRunner(cfg.WorkspaceRoot, cfg.RuntimeSkillsDir, cfg.AGYBin, cfg.AGYTimeout, broker)
		runner.Model = cfg.AGYModel
		runner.Effort = cfg.AGYEffort
		runner.Mode = cfg.AGYMode
	}

	for _, src := range sources {
		if err := syncSource(ctx, src, fetcher, runner, dbRepo, maxPages, dryRun); err != nil {
			return fmt.Errorf("sync source %s: %w", src.ID, err)
		}
	}
	return nil
}

func resolveSources(lang string) ([]domain.KBSource, error) {
	trimmed := strings.ToLower(strings.TrimSpace(lang))
	if trimmed == "" || trimmed == "all" {
		return kb.DefaultSources(), nil
	}
	src, ok := kb.SourceForLanguage(trimmed)
	if !ok {
		return nil, fmt.Errorf("unknown language %q (available: go, rust, python, typescript, antigravity, all)", lang)
	}
	return []domain.KBSource{src}, nil
}

func syncSource(
	ctx context.Context,
	src domain.KBSource,
	fetcher *kb.Fetcher,
	runner *agent.Runner,
	dbRepo *repo.Repo,
	maxPages int,
	dryRun bool,
) error {
	var existingETag string
	if dbRepo != nil {
		if existing, err := dbRepo.GetKBSource(ctx, src.ID); err == nil {
			existingETag = existing.ETag
		}
	}

	slog.Info("fetching official docs", "source_id", src.ID, "language", src.Language, "kind", src.Kind, "url", src.BaseURL)

	var docs []kb.RawDoc
	switch src.Kind {
	case domain.KBSourceKindLLMSTxt:
		fetched, err := fetcher.FetchLLMSTxt(ctx, src.BaseURL, maxPages)
		if err != nil {
			return fmt.Errorf("fetch llms.txt %q: %w", src.BaseURL, err)
		}
		docs = fetched
	default:
		doc, notModified, err := fetcher.FetchURL(ctx, src.BaseURL, existingETag)
		if err != nil {
			return fmt.Errorf("fetch %q: %w", src.BaseURL, err)
		}
		if notModified {
			slog.Info("source unchanged (304 Not Modified)", "source_id", src.ID, "etag", doc.ETag)
			return nil
		}
		if strings.Contains(strings.ToLower(doc.ContentType), "html") {
			doc.Content = kb.ExtractMainText(doc.Content)
		}
		if doc.ETag != "" {
			src.ETag = doc.ETag
		}
		docs = []kb.RawDoc{doc}
	}

	rawMap := make(map[string]string, len(docs))
	var fallbackChunks []domain.KBChunk
	for i, doc := range docs {
		filename := fmt.Sprintf("doc_%02d.md", i+1)
		rawMap[filename] = fmt.Sprintf("<!-- source_url: %s -->\n\n%s\n", doc.URL, doc.Content)
		chunks := kb.ChunkMarkdown(src, doc, 0)
		fallbackChunks = append(fallbackChunks, chunks...)
	}

	chunks := fallbackChunks
	usedFallback := true
	if runner != nil {
		jobID := fmt.Sprintf("kb-sync-%s-%d", src.Language, time.Now().UTC().Unix())
		batch, fb, err := runner.DistillKnowledgeBase(ctx, "kb-sync", jobID, agent.KBSyncInput{
			Source:   src,
			RawDocs:  rawMap,
			Fallback: fallbackChunks,
		})
		if err != nil {
			slog.Warn("agy distillation failed, keeping deterministic chunks", "source_id", src.ID, "err", err)
		} else {
			chunks = batch.Chunks
			usedFallback = fb
		}
	}

	slog.Info("prepared kb chunks",
		"source_id", src.ID,
		"docs_fetched", len(docs),
		"chunks", len(chunks),
		"used_fallback", usedFallback,
		"dry_run", dryRun,
	)

	if dryRun || dbRepo == nil {
		return nil
	}

	src.SyncedAt = time.Now().UTC()
	src.ChunkCount = len(chunks)
	if err := dbRepo.UpsertKBSource(ctx, src); err != nil {
		return fmt.Errorf("upsert kb source: %w", err)
	}
	if err := dbRepo.UpsertKBChunks(ctx, src.ID, chunks); err != nil {
		return fmt.Errorf("upsert kb chunks: %w", err)
	}
	keepIDs := make([]string, 0, len(chunks))
	for _, c := range chunks {
		keepIDs = append(keepIDs, c.ID)
	}
	deleted, err := dbRepo.DeleteStaleKBChunks(ctx, src.ID, keepIDs)
	if err != nil {
		return fmt.Errorf("delete stale kb chunks: %w", err)
	}
	slog.Info("kb sync complete", "source_id", src.ID, "chunks_saved", len(chunks), "stale_deleted", deleted)
	return nil
}
