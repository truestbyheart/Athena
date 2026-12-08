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

const maxAllowedLLMSPages = 50

type kbSyncRequest struct {
	Language string `json:"language"`
	NoAgy    bool   `json:"no_agy,omitempty"`
	MaxPages int    `json:"max_pages,omitempty"`
}

func (s *Server) handleKnowledgeGroundPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	sources, err := s.repo.ListKBSources(r.Context())
	if err != nil {
		slog.Error("list kb sources for page failed", "request_id", RequestIDFromContext(r.Context()), "err", err)
		stdhttp.Error(w, "failed to load knowledge base sources", stdhttp.StatusInternalServerError)
		return
	}

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.KnowledgeGroundPage(s.currentUser(r), sources))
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
				if len(concepts) >= domain.MaxKBSearchConcepts {
					break
				}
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
	if s.currentUser(r) == nil {
		stdhttp.Error(w, "authentication required", stdhttp.StatusUnauthorized)
		return
	}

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

	if !req.NoAgy {
		if !s.requireAgyLogin(w, r) {
			return
		}
	}

	if strings.TrimSpace(req.Language) == "" {
		req.Language = "go"
	}
	if req.MaxPages <= 0 {
		req.MaxPages = kb.DefaultMaxLLMSPages
	}
	if req.MaxPages > maxAllowedLLMSPages {
		req.MaxPages = maxAllowedLLMSPages
	}

	src, ok := s.resolveKBSource(req.Language)
	if !ok {
		stdhttp.Error(w, fmt.Sprintf("unsupported language %q", req.Language), stdhttp.StatusBadRequest)
		return
	}

	if !s.acquireJobSlot() {
		stdhttp.Error(w, "too many concurrent jobs; please retry shortly", stdhttp.StatusTooManyRequests)
		return
	}
	defer s.releaseJobSlot()

	if !s.acquireKBSync(src.ID) {
		stdhttp.Error(w, fmt.Sprintf("knowledge base sync already in progress for %s", src.Language), stdhttp.StatusConflict)
		return
	}
	defer s.releaseKBSync(src.ID)

	var existing domain.KBSource
	var hasExisting bool
	if loaded, err := s.repo.GetKBSource(r.Context(), src.ID); err == nil {
		existing = loaded
		hasExisting = true
	}

	fetcher := s.kbFetcher
	if fetcher == nil {
		fetcher = kb.NewFetcher()
	}

	var docs []kb.RawDoc
	var notModified bool
	switch src.Kind {
	case domain.KBSourceKindLLMSTxt:
		fetched, indexETag, unchanged, err := fetcher.FetchLLMSTxt(r.Context(), src.BaseURL, existing.ETag, req.MaxPages)
		if err != nil {
			slog.Warn("kb sync fetch llms.txt failed", "source_id", src.ID, "err", err)
			stdhttp.Error(w, "failed to fetch official documentation", stdhttp.StatusBadGateway)
			return
		}
		notModified = unchanged
		if indexETag != "" {
			src.ETag = indexETag
		}
		docs = fetched
	default:
		doc, unchanged, err := fetcher.FetchURL(r.Context(), src.BaseURL, existing.ETag)
		if err != nil {
			slog.Warn("kb sync fetch url failed", "source_id", src.ID, "err", err)
			stdhttp.Error(w, "failed to fetch official documentation", stdhttp.StatusBadGateway)
			return
		}
		notModified = unchanged
		if !unchanged {
			if strings.Contains(strings.ToLower(doc.ContentType), "html") {
				doc.Content = kb.ExtractMainText(doc.Content)
				doc.ContentType = "text/markdown"
			}
			if doc.ETag != "" {
				src.ETag = doc.ETag
			}
			docs = []kb.RawDoc{doc}
		}
	}

	if notModified {
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true") {
			sources, err := s.repo.ListKBSources(r.Context())
			if err != nil {
				slog.Error("list kb sources failed", "source_id", src.ID, "err", err)
				stdhttp.Error(w, "failed to load knowledge base sources", stdhttp.StatusInternalServerError)
				return
			}
			renderComponent(r.Context(), w, stdhttp.StatusOK, ui.KBSourcesPanel(sources))
			return
		}
		respSrc := src
		if hasExisting {
			respSrc = existing
		}
		writeKBJSON(w, stdhttp.StatusOK, map[string]any{
			"source":       respSrc,
			"not_modified": true,
		})
		return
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

	if len(chunks) == 0 {
		slog.Warn("kb sync yielded zero chunks; refusing to wipe existing KB", "source_id", src.ID)
		stdhttp.Error(w, "official documentation fetch produced zero chunks", stdhttp.StatusBadGateway)
		return
	}

	src.SyncedAt = time.Now().UTC()
	src.ChunkCount = len(chunks)
	deleted, err := s.repo.SyncKBSource(r.Context(), src, chunks)
	if err != nil {
		slog.Error("kb sync persist failed", "source_id", src.ID, "err", err)
		stdhttp.Error(w, "failed to persist knowledge base sync", stdhttp.StatusInternalServerError)
		return
	}

	if strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true") {
		sources, err := s.repo.ListKBSources(r.Context())
		if err != nil {
			slog.Error("list kb sources failed", "source_id", src.ID, "err", err)
			stdhttp.Error(w, "failed to load knowledge base sources", stdhttp.StatusInternalServerError)
			return
		}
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
