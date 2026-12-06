package http

import (
	"encoding/json"
	"fmt"
	"log/slog"
	stdhttp "net/http"
	"strconv"
	"strings"
	"time"

	"athena/internal/agent"
	"athena/internal/domain"
	"athena/internal/kb"
	"athena/internal/ui"
)

type kbSyncRequest struct {
	Language string `json:"language"`
	NoAgy    bool   `json:"no_agy,omitempty"`
	MaxPages int    `json:"max_pages,omitempty"`
}

func (s *Server) handleKBSources(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	sources, err := s.repo.ListKBSources(r.Context())
	if err != nil {
		slog.Error("list kb sources failed", "request_id", RequestIDFromContext(r.Context()), "err", err)
		stdhttp.Error(w, "failed to load knowledge base sources", stdhttp.StatusInternalServerError)
		return
	}

	if strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true") {
		renderComponent(r.Context(), w, stdhttp.StatusOK, ui.KBSourcesPanel(sources))
		return
	}

	writeKBJSON(w, stdhttp.StatusOK, map[string]any{
		"sources": sources,
		"count":   len(sources),
	})
}

func (s *Server) handleKBSearch(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	lang := strings.TrimSpace(r.URL.Query().Get("lang"))
	if lang == "" {
		lang = strings.TrimSpace(r.URL.Query().Get("language"))
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	limit := domain.DefaultKBSearchLimit
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		if parsed, err := strconv.Atoi(rawLimit); err == nil && parsed > 0 {
			limit = parsed
		}
	}

	var concepts []string
	if rawConcepts := strings.TrimSpace(r.URL.Query().Get("concepts")); rawConcepts != "" {
		for _, part := range strings.Split(rawConcepts, ",") {
			if c := strings.TrimSpace(part); c != "" {
				concepts = append(concepts, c)
			}
		}
	}

	searchQuery := domain.KBSearchQuery{
		Language: lang,
		Query:    query,
		Concepts: concepts,
		Limit:    limit,
	}.Normalize()

	results, err := s.repo.SearchKB(r.Context(), searchQuery)
	if err != nil {
		slog.Error("kb search failed", "request_id", RequestIDFromContext(r.Context()), "language", searchQuery.Language, "err", err)
		stdhttp.Error(w, "failed to search knowledge base", stdhttp.StatusInternalServerError)
		return
	}

	if strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true") {
		chunks := make([]domain.KBChunk, 0, len(results))
		for _, res := range results {
			chunks = append(chunks, res.Chunk)
		}
		renderComponent(r.Context(), w, stdhttp.StatusOK, ui.KBCitationBadges(chunks))
		return
	}

	writeKBJSON(w, stdhttp.StatusOK, map[string]any{
		"query":   searchQuery,
		"count":   len(results),
		"results": results,
	})
}

func (s *Server) handleKBSync(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxFormBodyBytes)

	var req kbSyncRequest
	contentType := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(contentType, "application/json") {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			stdhttp.Error(w, "invalid JSON payload", stdhttp.StatusBadRequest)
			return
		}
	} else {
		if err := r.ParseForm(); err != nil {
			stdhttp.Error(w, "invalid form payload", stdhttp.StatusBadRequest)
			return
		}
		req.Language = strings.TrimSpace(r.FormValue("language"))
		if req.Language == "" {
			req.Language = strings.TrimSpace(r.FormValue("lang"))
		}
		req.NoAgy = strings.EqualFold(strings.TrimSpace(r.FormValue("no_agy")), "true") || r.FormValue("no_agy") == "1"
		if rawMax := strings.TrimSpace(r.FormValue("max_pages")); rawMax != "" {
			if parsed, err := strconv.Atoi(rawMax); err == nil && parsed > 0 {
				req.MaxPages = parsed
			}
		}
	}

	if strings.TrimSpace(req.Language) == "" {
		req.Language = "go"
	}
	if req.MaxPages <= 0 {
		req.MaxPages = kb.DefaultMaxLLMSPages
	}

	src, ok := s.resolveKBSource(req.Language)
	if !ok {
		stdhttp.Error(w, fmt.Sprintf("unsupported language %q", req.Language), stdhttp.StatusBadRequest)
		return
	}

	var existingETag string
	if existing, err := s.repo.GetKBSource(r.Context(), src.ID); err == nil {
		existingETag = existing.ETag
	}

	fetcher := s.kbFetcher
	if fetcher == nil {
		fetcher = kb.NewFetcher()
	}

	var docs []kb.RawDoc
	switch src.Kind {
	case domain.KBSourceKindLLMSTxt:
		fetched, err := fetcher.FetchLLMSTxt(r.Context(), src.BaseURL, req.MaxPages)
		if err != nil {
			slog.Warn("kb sync fetch llms.txt failed", "source_id", src.ID, "err", err)
			stdhttp.Error(w, "failed to fetch official documentation", stdhttp.StatusBadGateway)
			return
		}
		docs = fetched
	default:
		doc, notModified, err := fetcher.FetchURL(r.Context(), src.BaseURL, existingETag)
		if err != nil {
			slog.Warn("kb sync fetch url failed", "source_id", src.ID, "err", err)
			stdhttp.Error(w, "failed to fetch official documentation", stdhttp.StatusBadGateway)
			return
		}
		if notModified {
			if strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true") {
				sources, _ := s.repo.ListKBSources(r.Context())
				renderComponent(r.Context(), w, stdhttp.StatusOK, ui.KBSourcesPanel(sources))
				return
			}
			writeKBJSON(w, stdhttp.StatusOK, map[string]any{
				"source":       src,
				"not_modified": true,
			})
			return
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
		rawMap[fmt.Sprintf("doc_%02d.md", i+1)] = fmt.Sprintf("<!-- source_url: %s -->\n\n%s\n", doc.URL, doc.Content)
		fallbackChunks = append(fallbackChunks, kb.ChunkMarkdown(src, doc, 0)...)
	}

	chunks := fallbackChunks
	usedFallback := true
	if !req.NoAgy && s.runner != nil {
		jobID := fmt.Sprintf("kb-sync-%s-%d", src.Language, time.Now().UTC().UnixNano())
		batch, fb, err := s.runner.DistillKnowledgeBase(r.Context(), "kb-sync", jobID, agent.KBSyncInput{
			Source:   src,
			RawDocs:  rawMap,
			Fallback: fallbackChunks,
		})
		if err == nil && len(batch.Chunks) > 0 {
			chunks = batch.Chunks
			usedFallback = fb
		}
	}

	src.SyncedAt = time.Now().UTC()
	src.ChunkCount = len(chunks)
	if err := s.repo.UpsertKBSource(r.Context(), src); err != nil {
		slog.Error("kb sync upsert source failed", "source_id", src.ID, "err", err)
		stdhttp.Error(w, "failed to persist knowledge base source", stdhttp.StatusInternalServerError)
		return
	}
	if err := s.repo.UpsertKBChunks(r.Context(), src.ID, chunks); err != nil {
		slog.Error("kb sync upsert chunks failed", "source_id", src.ID, "err", err)
		stdhttp.Error(w, "failed to persist knowledge base chunks", stdhttp.StatusInternalServerError)
		return
	}
	keepIDs := make([]string, 0, len(chunks))
	for _, c := range chunks {
		keepIDs = append(keepIDs, c.ID)
	}
	deleted, err := s.repo.DeleteStaleKBChunks(r.Context(), src.ID, keepIDs)
	if err != nil {
		slog.Error("kb sync delete stale chunks failed", "source_id", src.ID, "err", err)
		stdhttp.Error(w, "failed to prune stale knowledge base chunks", stdhttp.StatusInternalServerError)
		return
	}

	if strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true") {
		sources, _ := s.repo.ListKBSources(r.Context())
		renderComponent(r.Context(), w, stdhttp.StatusOK, ui.KBSourcesPanel(sources))
		return
	}

	writeKBJSON(w, stdhttp.StatusOK, map[string]any{
		"source":        src,
		"chunks_saved":  len(chunks),
		"stale_deleted": deleted,
		"used_fallback": usedFallback,
	})
}

func (s *Server) resolveKBSource(lang string) (domain.KBSource, bool) {
	if s.kbSourceLookup != nil {
		return s.kbSourceLookup(lang)
	}
	return kb.SourceForLanguage(lang)
}

func writeKBJSON(w stdhttp.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
