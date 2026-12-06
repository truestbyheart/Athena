package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"athena/internal/agent"
	"athena/internal/domain"
	athenahttp "athena/internal/http"
	"athena/internal/kb"
	"athena/internal/repo"
)

func TestKBEndpointsEndToEnd(t *testing.T) {
	ctx := context.Background()
	dbRepo, err := repo.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open sqlite repo: %v", err)
	}
	defer func() { _ = dbRepo.Close() }()

	docServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/markdown")
		w.Header().Set("ETag", `"go-doc-v1"`)
		_, _ = w.Write([]byte(`# Go HTTP Routing

## ServeMux Patterns

Go 1.22+ supports method and path wildcard patterns via ` + "`http.NewServeMux`" + ` and ` + "`r.PathValue`" + `.

` + "```go" + `
mux := http.NewServeMux()
mux.HandleFunc("GET /items/{id}", handleItem)
` + "```" + `

## Error Wrapping

Wrap propagated errors with ` + "`fmt.Errorf`" + ` and ` + "`%w`" + `.
`))
	}))
	defer docServer.Close()

	broker := agent.NewBroker()
	runner := agent.NewRunner(t.TempDir(), "../../runtime/skills", "nonexistent-agy-bin", 0, broker)
	runner.KB = dbRepo

	srv := athenahttp.NewServer(dbRepo, domain.NewSkillGraph(nil), runner, broker, "nonexistent-agy-bin")
	srv.SetKBOverrides(
		kb.NewFetcherWithClient(docServer.Client(), func(string) bool { return true }),
		func(lang string) (domain.KBSource, bool) {
			if domain.NormalizeLanguage(lang) == "go" {
				return domain.KBSource{
					ID:       "go-official",
					Language: "go",
					Version:  "1.26",
					Kind:     domain.KBSourceKindSitemapHTML,
					BaseURL:  docServer.URL + "/doc/effective_go",
				}, true
			}
			return domain.KBSource{}, false
		},
	)

	// 1. POST /api/kb/sync (JSON, no_agy=true for deterministic offline sync)
	syncReq := httptest.NewRequest(http.MethodPost, "/api/kb/sync", bytes.NewBufferString(`{"language":"go","no_agy":true}`))
	syncReq.Header.Set("Content-Type", "application/json")
	syncRec := httptest.NewRecorder()
	srv.ServeHTTP(syncRec, syncReq)
	if syncRec.Code != http.StatusOK {
		t.Fatalf("POST /api/kb/sync status = %d, body = %s", syncRec.Code, syncRec.Body.String())
	}

	var syncResp struct {
		Source       domain.KBSource `json:"source"`
		ChunksSaved  int             `json:"chunks_saved"`
		UsedFallback bool            `json:"used_fallback"`
	}
	if err := json.Unmarshal(syncRec.Body.Bytes(), &syncResp); err != nil {
		t.Fatalf("decode sync response: %v", err)
	}
	if syncResp.Source.ID != "go-official" || syncResp.ChunksSaved < 2 {
		t.Fatalf("unexpected sync response: %+v", syncResp)
	}

	// 2. GET /api/kb/sources (JSON)
	srcReq := httptest.NewRequest(http.MethodGet, "/api/kb/sources", nil)
	srcRec := httptest.NewRecorder()
	srv.ServeHTTP(srcRec, srcReq)
	if srcRec.Code != http.StatusOK {
		t.Fatalf("GET /api/kb/sources status = %d, body = %s", srcRec.Code, srcRec.Body.String())
	}
	if !strings.Contains(srcRec.Body.String(), `"go-official"`) {
		t.Fatalf("expected go-official in sources response: %s", srcRec.Body.String())
	}

	// 3. GET /api/kb/sources (HTMX partial)
	htmxSrcReq := httptest.NewRequest(http.MethodGet, "/api/kb/sources", nil)
	htmxSrcReq.Header.Set("HX-Request", "true")
	htmxSrcRec := httptest.NewRecorder()
	srv.ServeHTTP(htmxSrcRec, htmxSrcReq)
	if htmxSrcRec.Code != http.StatusOK || !strings.Contains(htmxSrcRec.Body.String(), "Official Docs Knowledge Base") {
		t.Fatalf("expected HTMX KBSourcesPanel HTML, got status=%d body=%s", htmxSrcRec.Code, htmxSrcRec.Body.String())
	}

	// 4. GET /api/kb/search?lang=go&q=ServeMux (JSON)
	searchReq := httptest.NewRequest(http.MethodGet, "/api/kb/search?lang=go&q=ServeMux", nil)
	searchRec := httptest.NewRecorder()
	srv.ServeHTTP(searchRec, searchReq)
	if searchRec.Code != http.StatusOK {
		t.Fatalf("GET /api/kb/search status = %d, body = %s", searchRec.Code, searchRec.Body.String())
	}
	var searchResp struct {
		Count   int                     `json:"count"`
		Results []domain.KBSearchResult `json:"results"`
	}
	if err := json.Unmarshal(searchRec.Body.Bytes(), &searchResp); err != nil {
		t.Fatalf("decode search response: %v", err)
	}
	if searchResp.Count == 0 || !strings.Contains(searchResp.Results[0].Chunk.HeadingPath, "ServeMux") {
		t.Fatalf("expected ServeMux match, got %+v", searchResp)
	}

	// 5. Runner.UnblockFriction with KB wired should cite official doc URL even on agy fallback
	hint, usedFallback, err := runner.UnblockFriction(ctx, "u1", domain.LearningStep{
		ID:    "step-1",
		Title: "ServeMux Routing",
	}, "how do I read path params in ServeMux?")
	if err != nil {
		t.Fatalf("UnblockFriction error: %v", err)
	}
	if !usedFallback {
		t.Fatalf("expected fallback with nonexistent agy binary")
	}
	if !strings.Contains(hint, docServer.URL+"/doc/effective_go") {
		t.Fatalf("expected fallback hint to include official doc URL, got %q", hint)
	}
}
