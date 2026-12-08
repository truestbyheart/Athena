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

func loginDemoCookie(t *testing.T, srv *athenahttp.Server) *http.Cookie {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/auth/demo", strings.NewReader("name=Dev&email=dev@example.com"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if c.Name == "athena_session" {
			return c
		}
	}
	t.Fatalf("expected athena_session cookie from /auth/demo, status=%d", rec.Code)
	return nil
}

func TestKBEndpointsEndToEnd(t *testing.T) {
	ctx := context.Background()
	dbRepo, err := repo.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open sqlite repo: %v", err)
	}
	defer func() { _ = dbRepo.Close() }()

	docServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"go-doc-v1"` {
			w.Header().Set("ETag", `"go-doc-v1"`)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("ETag", `"go-doc-v1"`)
		_, _ = w.Write([]byte(`<!doctype html><html><body><main>
<h1>Go HTTP Routing</h1>
<h2>ServeMux Patterns</h2>
<p>Go 1.22+ supports method and path wildcard patterns via <code>http.NewServeMux</code>, <code>r.PathValue</code>, and generics like <code>Result&lt;T, E&gt;</code>.</p>
<pre><code class="language-go">func handleItem() {
    mux := http.NewServeMux()
    mux.HandleFunc("GET /items/{id}", nil)
}</code></pre>
<h2>Error Wrapping</h2>
<p>Wrap propagated errors with <code>fmt.Errorf</code> and <code>%w</code>.</p>
</main></body></html>`))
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

	// 0. Unauthenticated POST /api/kb/sync must fail closed with 401
	unauthReq := httptest.NewRequest(http.MethodPost, "/api/kb/sync", bytes.NewBufferString(`{"language":"go","no_agy":true}`))
	unauthReq.Header.Set("Content-Type", "application/json")
	unauthRec := httptest.NewRecorder()
	srv.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/kb/sync status = %d, want 401", unauthRec.Code)
	}

	sessionCookie := loginDemoCookie(t, srv)

	// 1. Authenticated POST /api/kb/sync (HTML source -> single ExtractMainText preserves generics & indentation)
	syncReq := httptest.NewRequest(http.MethodPost, "/api/kb/sync", bytes.NewBufferString(`{"language":"go","no_agy":true,"max_pages":99999}`))
	syncReq.Header.Set("Content-Type", "application/json")
	syncReq.AddCookie(sessionCookie)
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

	// 1b. Second sync with same ETag returns 304 Not Modified with persisted source metadata (non-zero ChunkCount)
	syncReq2 := httptest.NewRequest(http.MethodPost, "/api/kb/sync", bytes.NewBufferString(`{"language":"go","no_agy":true}`))
	syncReq2.Header.Set("Content-Type", "application/json")
	syncReq2.AddCookie(sessionCookie)
	syncRec2 := httptest.NewRecorder()
	srv.ServeHTTP(syncRec2, syncReq2)
	if syncRec2.Code != http.StatusOK {
		t.Fatalf("second POST /api/kb/sync status = %d, body = %s", syncRec2.Code, syncRec2.Body.String())
	}
	var notModResp struct {
		Source      domain.KBSource `json:"source"`
		NotModified bool            `json:"not_modified"`
	}
	if err := json.Unmarshal(syncRec2.Body.Bytes(), &notModResp); err != nil {
		t.Fatalf("decode 304 sync response: %v", err)
	}
	if !notModResp.NotModified || notModResp.Source.ChunkCount < 2 {
		t.Fatalf("expected persisted source with ChunkCount >= 2 on 304, got %+v", notModResp)
	}

	// 2. GET /api/kb/sources (JSON)
	srcReq := httptest.NewRequest(http.MethodGet, "/api/kb/sources", nil)
	srcReq.AddCookie(sessionCookie)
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
	htmxSrcReq.AddCookie(sessionCookie)
	htmxSrcRec := httptest.NewRecorder()
	srv.ServeHTTP(htmxSrcRec, htmxSrcReq)
	if htmxSrcRec.Code != http.StatusOK || !strings.Contains(htmxSrcRec.Body.String(), "Official Docs Knowledge Base") {
		t.Fatalf("expected HTMX KBSourcesPanel HTML, got status=%d body=%s", htmxSrcRec.Code, htmxSrcRec.Body.String())
	}

	// 4. GET /api/kb/search?lang=go&q=ServeMux (JSON) — verify generics & indentation survived HTML extraction
	searchReq := httptest.NewRequest(http.MethodGet, "/api/kb/search?lang=go&q=ServeMux", nil)
	searchReq.AddCookie(sessionCookie)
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
	if !strings.Contains(searchResp.Results[0].Chunk.SummaryMD, "Result<T, E>") {
		t.Fatalf("expected generic type Result<T, E> to survive HTML extraction, got: %s", searchResp.Results[0].Chunk.SummaryMD)
	}
	if !strings.Contains(searchResp.Results[0].Chunk.SummaryMD, "    mux := http.NewServeMux()") {
		t.Fatalf("expected 4-space code indentation to survive HTML extraction, got: %s", searchResp.Results[0].Chunk.SummaryMD)
	}

	// 5. Runner.UnblockFrictionForLanguage with KB wired should cite official doc URL even on agy fallback
	hint, usedFallback, err := runner.UnblockFrictionForLanguage(ctx, "u1", "go", domain.LearningStep{
		ID:    "step-1",
		Title: "ServeMux Routing",
	}, "how do I read path params in ServeMux?")
	if err != nil {
		t.Fatalf("UnblockFrictionForLanguage error: %v", err)
	}
	if !usedFallback {
		t.Fatalf("expected fallback with nonexistent agy binary")
	}
	if !strings.Contains(hint, docServer.URL+"/doc/effective_go") {
		t.Fatalf("expected fallback hint to include official doc URL, got %q", hint)
	}
}
