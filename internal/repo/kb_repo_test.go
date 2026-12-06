package repo_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"athena/internal/domain"
	"athena/internal/repo"
)

func openMemoryKBRepo(t *testing.T) *repo.Repo {
	t.Helper()
	r, err := repo.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatalf("repo.Open(:memory:) failed: %v", err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Errorf("repo.Close failed: %v", err)
		}
	})
	return r
}

func sampleKBSource(id, lang string) domain.KBSource {
	return domain.KBSource{
		ID:       id,
		Language: lang,
		Version:  "1.22",
		Kind:     domain.KBSourceKindGitHubMD,
		BaseURL:  "https://go.dev/doc/",
		ETag:     `"etag-v1"`,
		SyncedAt: time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC),
	}
}

func sampleKBChunk(id, lang, slug, heading, summary string, apis []string, updatedAt time.Time) domain.KBChunk {
	return domain.KBChunk{
		ID:          id,
		Language:    lang,
		Version:     "1.22",
		URL:         "https://go.dev/doc/" + slug,
		HeadingPath: heading,
		ConceptSlug: slug,
		SummaryMD:   summary,
		CoreAPIs:    apis,
		Idioms:      []string{"Prefer standard library primitives"},
		Gotchas:     []string{"Always check returned errors"},
		KataHook:    "Implement a minimal working example",
		ContentHash: "hash-" + id,
		UpdatedAt:   updatedAt,
	}
}

func TestKBSourceCRUD(t *testing.T) {
	ctx := context.Background()
	r := openMemoryKBRepo(t)

	// Re-running Migrate must be idempotent for KB tables, FTS5, and triggers.
	if err := repo.Migrate(ctx, r.DB()); err != nil {
		t.Fatalf("idempotent repo.Migrate failed: %v", err)
	}

	// Missing source returns ErrNotFound.
	if _, err := r.GetKBSource(ctx, "missing-src"); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// Invalid source fails validation.
	if err := r.UpsertKBSource(ctx, domain.KBSource{ID: "bad"}); err == nil {
		t.Fatalf("expected validation error for invalid KBSource")
	}

	goSrc := sampleKBSource("go-official", "Golang")
	rustSrc := domain.KBSource{
		ID:       "rust-book",
		Language: "rs",
		Version:  "1.80",
		Kind:     domain.KBSourceKindLLMSTxt,
		BaseURL:  "https://doc.rust-lang.org/book/",
		ETag:     `"rust-v1"`,
	}

	if err := r.UpsertKBSource(ctx, goSrc); err != nil {
		t.Fatalf("UpsertKBSource go-official: %v", err)
	}
	if err := r.UpsertKBSource(ctx, rustSrc); err != nil {
		t.Fatalf("UpsertKBSource rust-book: %v", err)
	}

	got, err := r.GetKBSource(ctx, "go-official")
	if err != nil {
		t.Fatalf("GetKBSource go-official: %v", err)
	}
	if got.Language != "go" {
		t.Fatalf("expected normalized language 'go', got %q", got.Language)
	}
	if got.ETag != `"etag-v1"` || got.Version != "1.22" {
		t.Fatalf("unexpected source fields: %+v", got)
	}

	// Update existing source metadata without clobbering chunk_count.
	goSrc.ETag = `"etag-v2"`
	goSrc.Version = "1.23"
	goSrc.ChunkCount = 5
	if err := r.UpsertKBSource(ctx, goSrc); err != nil {
		t.Fatalf("UpsertKBSource update: %v", err)
	}
	goSrc.ChunkCount = 0
	goSrc.ETag = `"etag-v3"`
	if err := r.UpsertKBSource(ctx, goSrc); err != nil {
		t.Fatalf("UpsertKBSource metadata-only update: %v", err)
	}

	got, err = r.GetKBSource(ctx, "go-official")
	if err != nil {
		t.Fatalf("GetKBSource after update: %v", err)
	}
	if got.ETag != `"etag-v3"` || got.Version != "1.23" || got.ChunkCount != 5 {
		t.Fatalf("expected etag-v3, version 1.23, preserved chunk_count 5; got %+v", got)
	}

	sources, err := r.ListKBSources(ctx)
	if err != nil {
		t.Fatalf("ListKBSources: %v", err)
	}
	if len(sources) != 2 {
		t.Fatalf("expected 2 sources, got %d", len(sources))
	}
	if sources[0].ID != "go-official" || sources[1].ID != "rust-book" {
		t.Fatalf("unexpected source ordering: [%s, %s]", sources[0].ID, sources[1].ID)
	}
	if sources[1].Language != "rust" {
		t.Fatalf("expected normalized language 'rust', got %q", sources[1].Language)
	}
}

func TestKBChunksUpsertResyncDedupAndTransactionRollback(t *testing.T) {
	ctx := context.Background()
	r := openMemoryKBRepo(t)

	if err := r.UpsertKBSource(ctx, sampleKBSource("go-official", "go")); err != nil {
		t.Fatalf("UpsertKBSource: %v", err)
	}

	t1 := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)

	initial := []domain.KBChunk{
		sampleKBChunk("chunk-http", "golang", "http-routing", "net/http > ServeMux", "Use http.NewServeMux for method routing.", []string{"http.ServeMux"}, t1),
		sampleKBChunk("chunk-err", "go", "error-handling", "Errors > Wrapping", "Use fmt.Errorf with %w to wrap sentinel errors.", []string{"fmt.Errorf", "errors.Is"}, t2),
	}

	if err := r.UpsertKBChunks(ctx, "go-official", initial); err != nil {
		t.Fatalf("UpsertKBChunks initial: %v", err)
	}

	src, err := r.GetKBSource(ctx, "go-official")
	if err != nil {
		t.Fatalf("GetKBSource: %v", err)
	}
	if src.ChunkCount != 2 {
		t.Fatalf("expected chunk_count=2, got %d", src.ChunkCount)
	}

	// Re-sync with same chunk ID updates content and FTS5 index without duplicating rows.
	updated := []domain.KBChunk{
		sampleKBChunk("chunk-http", "go", "http-routing", "net/http > PathValue", "Extract path parameters via r.PathValue in Go 1.22.", []string{"http.Request.PathValue"}, t2.Add(time.Minute)),
	}
	if err := r.UpsertKBChunks(ctx, "go-official", updated); err != nil {
		t.Fatalf("UpsertKBChunks re-sync: %v", err)
	}

	src, err = r.GetKBSource(ctx, "go-official")
	if err != nil {
		t.Fatalf("GetKBSource after re-sync: %v", err)
	}
	if src.ChunkCount != 2 {
		t.Fatalf("expected chunk_count to stay 2 after idempotent re-sync, got %d", src.ChunkCount)
	}

	// Old term ("NewServeMux") must no longer match chunk-http in FTS5; new term ("PathValue") must match.
	oldRes, err := r.SearchKB(ctx, domain.KBSearchQuery{Language: "go", Query: "NewServeMux"})
	if err != nil {
		t.Fatalf("SearchKB old term: %v", err)
	}
	if len(oldRes) != 0 {
		t.Fatalf("expected 0 results for replaced text, got %d", len(oldRes))
	}

	newRes, err := r.SearchKB(ctx, domain.KBSearchQuery{Language: "go", Query: "PathValue"})
	if err != nil {
		t.Fatalf("SearchKB new term: %v", err)
	}
	if len(newRes) != 1 || newRes[0].Chunk.ID != "chunk-http" {
		t.Fatalf("expected chunk-http for updated FTS5 text, got %+v", newRes)
	}

	// Invalid chunk in batch rolls back the entire transaction.
	badBatch := []domain.KBChunk{
		sampleKBChunk("chunk-new", "go", "concurrency", "Goroutines", "Lightweight threads.", nil, t2),
		{ID: "chunk-invalid", Language: "go"}, // missing URL, HeadingPath, ConceptSlug, SummaryMD
	}
	if err := r.UpsertKBChunks(ctx, "go-official", badBatch); err == nil {
		t.Fatalf("expected error for invalid chunk in batch")
	}
	src, err = r.GetKBSource(ctx, "go-official")
	if err != nil {
		t.Fatalf("GetKBSource after rollback: %v", err)
	}
	if src.ChunkCount != 2 {
		t.Fatalf("expected chunk_count=2 after rollback, got %d", src.ChunkCount)
	}

	// Upserting for non-existent source returns ErrNotFound.
	if err := r.UpsertKBChunks(ctx, "does-not-exist", nil); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing source, got %v", err)
	}
}

func TestDeleteStaleKBChunks(t *testing.T) {
	ctx := context.Background()
	r := openMemoryKBRepo(t)

	if err := r.UpsertKBSource(ctx, sampleKBSource("go-official", "go")); err != nil {
		t.Fatalf("UpsertKBSource go: %v", err)
	}
	if err := r.UpsertKBSource(ctx, sampleKBSource("rust-book", "rust")); err != nil {
		t.Fatalf("UpsertKBSource rust: %v", err)
	}

	now := time.Date(2026, 4, 1, 14, 0, 0, 0, time.UTC)
	if err := r.UpsertKBChunks(ctx, "go-official", []domain.KBChunk{
		sampleKBChunk("go-1", "go", "slices", "Slices", "Dynamic views over arrays.", nil, now),
		sampleKBChunk("go-2", "go", "maps", "Maps", "Hash tables with unique lookup semantics.", nil, now.Add(time.Second)),
		sampleKBChunk("go-3", "go", "channels", "Channels", "Typed conduits for goroutine synchronization.", nil, now.Add(2*time.Second)),
	}); err != nil {
		t.Fatalf("UpsertKBChunks go: %v", err)
	}
	if err := r.UpsertKBChunks(ctx, "rust-book", []domain.KBChunk{
		sampleKBChunk("rust-1", "rust", "ownership", "Ownership", "Borrow checker enforces memory safety.", nil, now),
	}); err != nil {
		t.Fatalf("UpsertKBChunks rust: %v", err)
	}

	// Keep only go-1 and go-3; go-2 should be deleted.
	deleted, err := r.DeleteStaleKBChunks(ctx, "go-official", []string{"go-1", "go-3"})
	if err != nil {
		t.Fatalf("DeleteStaleKBChunks: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 deleted chunk, got %d", deleted)
	}

	src, err := r.GetKBSource(ctx, "go-official")
	if err != nil {
		t.Fatalf("GetKBSource go-official: %v", err)
	}
	if src.ChunkCount != 2 {
		t.Fatalf("expected chunk_count=2 after stale delete, got %d", src.ChunkCount)
	}

	// Deleted chunk must also be gone from FTS5 index.
	res, err := r.SearchKB(ctx, domain.KBSearchQuery{Language: "go", Query: "Hash tables"})
	if err != nil {
		t.Fatalf("SearchKB deleted chunk: %v", err)
	}
	if len(res) != 0 {
		t.Fatalf("expected 0 results for deleted chunk, got %d", len(res))
	}

	// Empty keepIDs removes all remaining chunks for go-official, leaving rust-book untouched.
	deleted, err = r.DeleteStaleKBChunks(ctx, "go-official", nil)
	if err != nil {
		t.Fatalf("DeleteStaleKBChunks empty keep: %v", err)
	}
	if deleted != 2 {
		t.Fatalf("expected 2 deleted chunks, got %d", deleted)
	}

	rustRes, err := r.SearchKB(ctx, domain.KBSearchQuery{Language: "rust"})
	if err != nil {
		t.Fatalf("SearchKB rust: %v", err)
	}
	if len(rustRes) != 1 || rustRes[0].Chunk.ID != "rust-1" {
		t.Fatalf("expected rust-1 untouched, got %+v", rustRes)
	}
}

func TestSearchKB_FTS5RankingPunctuationConceptsAndEmptyQuery(t *testing.T) {
	ctx := context.Background()
	r := openMemoryKBRepo(t)

	if err := r.UpsertKBSource(ctx, sampleKBSource("go-official", "go")); err != nil {
		t.Fatalf("UpsertKBSource go: %v", err)
	}
	if err := r.UpsertKBSource(ctx, sampleKBSource("cpp-ref", "cpp")); err != nil {
		t.Fatalf("UpsertKBSource cpp: %v", err)
	}

	base := time.Date(2026, 4, 2, 10, 0, 0, 0, time.UTC)
	if err := r.UpsertKBChunks(ctx, "go-official", []domain.KBChunk{
		sampleKBChunk(
			"go-http",
			"go",
			"http-routing",
			"Standard Library > net/http",
			"Build HTTP servers with net/http ServeMux and quoted header parsing.",
			[]string{"net/http", "http.ServeMux"},
			base,
		),
		sampleKBChunk(
			"go-errors",
			"go",
			"error-handling",
			"Errors > fmt.Errorf Wrapping",
			"Wrap errors with fmt.Errorf and inspect chains with errors.Is and errors.As.",
			[]string{"fmt.Errorf", "errors.Is", "errors.As"},
			base.Add(time.Minute),
		),
		sampleKBChunk(
			"go-context",
			"go",
			"context-cancellation",
			"Concurrency > context.Context",
			"Propagate deadlines and cancellation across net/http requests and database calls.",
			[]string{"context.Context", "context.WithTimeout"},
			base.Add(2*time.Minute),
		),
	}); err != nil {
		t.Fatalf("UpsertKBChunks go: %v", err)
	}

	if err := r.UpsertKBChunks(ctx, "cpp-ref", []domain.KBChunk{
		sampleKBChunk(
			"cpp-raii",
			"cpp",
			"raii",
			"C++ Memory > RAII",
			"C++ uses deterministic destructors for resource acquisition is initialization.",
			[]string{"std::unique_ptr"},
			base.Add(3*time.Minute),
		),
	}); err != nil {
		t.Fatalf("UpsertKBChunks cpp: %v", err)
	}

	// Tricky punctuation & FTS5 operator queries must never error and must rank accurately.
	trickyCases := []struct {
		name      string
		language  string
		query     string
		wantTopID string
	}{
		{name: "slash net/http", language: "go", query: "net/http", wantTopID: "go-http"},
		{name: "dot fmt.Errorf", language: "go", query: "fmt.Errorf", wantTopID: "go-errors"},
		{name: "plus signs C++", language: "cpp", query: "C++", wantTopID: "cpp-raii"},
		{name: "double quotes", language: "go", query: `"quoted"`, wantTopID: "go-http"},
		{name: "colon and star", language: "cpp", query: "std::unique_ptr*", wantTopID: "cpp-raii"},
		{name: "hyphen and operators", language: "go", query: "context-cancellation NOT OR AND -deadlines", wantTopID: "go-context"},
	}

	for _, tc := range trickyCases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := r.SearchKB(ctx, domain.KBSearchQuery{
				Language: tc.language,
				Query:    tc.query,
			})
			if err != nil {
				t.Fatalf("SearchKB(%q) returned unexpected error: %v", tc.query, err)
			}
			if len(res) == 0 {
				t.Fatalf("SearchKB(%q) returned 0 results", tc.query)
			}
			if res[0].Chunk.ID != tc.wantTopID {
				t.Fatalf("SearchKB(%q): expected top result %q, got %q (all=%+v)", tc.query, tc.wantTopID, res[0].Chunk.ID, res)
			}
			if res[0].Score <= 0 {
				t.Fatalf("SearchKB(%q): expected positive BM25 score, got %f", tc.query, res[0].Score)
			}
		})
	}

	// Punctuation-only query gracefully falls back to ordered listing without FTS5 syntax error.
	punctRes, err := r.SearchKB(ctx, domain.KBSearchQuery{
		Language: "go",
		Query:    `--- /// ::: *** ""`,
	})
	if err != nil {
		t.Fatalf("SearchKB punctuation-only query failed: %v", err)
	}
	if len(punctRes) != 3 {
		t.Fatalf("expected 3 go chunks on punctuation-only fallback, got %d", len(punctRes))
	}

	// Concept filtering combined with FTS5 query (case-insensitive).
	conceptFTS, err := r.SearchKB(ctx, domain.KBSearchQuery{
		Language: "go",
		Query:    "net/http",
		Concepts: []string{"CONTEXT-CANCELLATION"},
	})
	if err != nil {
		t.Fatalf("SearchKB with concept filter: %v", err)
	}
	if len(conceptFTS) != 1 || conceptFTS[0].Chunk.ID != "go-context" {
		t.Fatalf("expected only go-context with concept filter, got %+v", conceptFTS)
	}

	// Empty query listing returns ordered chunks (newest updated_at first) and respects limit.
	listed, err := r.SearchKB(ctx, domain.KBSearchQuery{
		Language: "golang", // normalized to "go"
		Limit:    2,
	})
	if err != nil {
		t.Fatalf("SearchKB empty query: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("expected 2 chunks with limit=2, got %d", len(listed))
	}
	if listed[0].Chunk.ID != "go-context" || listed[1].Chunk.ID != "go-errors" {
		t.Fatalf("expected newest-first [go-context, go-errors], got [%s, %s]", listed[0].Chunk.ID, listed[1].Chunk.ID)
	}
	if listed[0].Score != 0 {
		t.Fatalf("expected Score=0 for empty-query fallback, got %f", listed[0].Score)
	}

	// Empty query with concept filter.
	conceptList, err := r.SearchKB(ctx, domain.KBSearchQuery{
		Language: "go",
		Concepts: []string{"http-routing", "error-handling"},
	})
	if err != nil {
		t.Fatalf("SearchKB empty query + concepts: %v", err)
	}
	if len(conceptList) != 2 {
		t.Fatalf("expected 2 chunks for concept list, got %d", len(conceptList))
	}
}
