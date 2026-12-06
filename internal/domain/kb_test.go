package domain

import (
	"strings"
	"testing"
)

func TestNormalizeLanguage(t *testing.T) {
	cases := map[string]string{
		"Go":         "go",
		"golang":     "go",
		"  Python3 ": "python",
		"PY":         "python",
		"ts":         "typescript",
		"JS":         "javascript",
		"rs":         "rust",
		"Rust":       "rust",
		"":           "",
	}
	for in, want := range cases {
		if got := NormalizeLanguage(in); got != want {
			t.Errorf("NormalizeLanguage(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestKBSourceValidate(t *testing.T) {
	valid := KBSource{
		ID:       "go-official",
		Language: "go",
		Version:  "1.26",
		Kind:     KBSourceKindGitHubMD,
		BaseURL:  "https://go.dev/doc/",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid KBSource, got %v", err)
	}

	invalidKind := valid
	invalidKind.Kind = "ftp"
	if err := invalidKind.Validate(); err == nil {
		t.Fatal("expected error for invalid source kind")
	}

	missingURL := valid
	missingURL.BaseURL = " "
	if err := missingURL.Validate(); err == nil {
		t.Fatal("expected error for missing base_url")
	}
}

func TestKBChunkBatchValidate(t *testing.T) {
	chunk := KBChunk{
		ID:          "go-http-mux",
		Language:    "go",
		Version:     "1.26",
		URL:         "https://pkg.go.dev/net/http#ServeMux",
		HeadingPath: "Go 1.26 > net/http > ServeMux Routing",
		ConceptSlug: "http-routing",
		SummaryMD:   "Use method and path patterns like GET /paths/{id} with http.NewServeMux().",
		CoreAPIs:    []string{"http.NewServeMux", "(*http.Request).PathValue"},
	}

	batch := KBChunkBatch{
		Language:  "go",
		Version:   "1.26",
		SourceURL: "https://go.dev/doc/",
		Chunks:    []KBChunk{chunk},
	}
	if err := batch.Validate(); err != nil {
		t.Fatalf("expected valid KBChunkBatch, got %v", err)
	}

	dupBatch := batch
	dupBatch.Chunks = []KBChunk{chunk, chunk}
	if err := dupBatch.Validate(); err == nil {
		t.Fatal("expected duplicate chunk id error")
	}

	emptyBatch := batch
	emptyBatch.Chunks = nil
	if err := emptyBatch.Validate(); err == nil {
		t.Fatal("expected empty chunks error")
	}
}

func TestKBSearchQueryNormalize(t *testing.T) {
	q := (KBSearchQuery{Language: "  Golang ", Query: "  ServeMux  ", Limit: 0}).Normalize()
	if q.Language != "go" {
		t.Errorf("Language = %q, want go", q.Language)
	}
	if q.Query != "ServeMux" {
		t.Errorf("Query = %q, want ServeMux", q.Query)
	}
	if q.Limit != DefaultKBSearchLimit {
		t.Errorf("Limit = %d, want %d", q.Limit, DefaultKBSearchLimit)
	}

	capped := (KBSearchQuery{Language: "rust", Limit: 500}).Normalize()
	if capped.Limit != MaxKBSearchLimit {
		t.Errorf("capped Limit = %d, want %d", capped.Limit, MaxKBSearchLimit)
	}
}

func TestFormatKBContextMarkdown(t *testing.T) {
	if got := FormatKBContextMarkdown(nil, 1024); got != "" {
		t.Fatalf("expected empty string for empty chunks, got %q", got)
	}

	chunks := []KBChunk{
		{
			ID:          "c1",
			Language:    "go",
			Version:     "1.26",
			URL:         "https://pkg.go.dev/net/http#ServeMux",
			HeadingPath: "net/http > ServeMux",
			ConceptSlug: "http-routing",
			SummaryMD:   "Method and wildcard patterns are supported natively.",
			CoreAPIs:    []string{"http.NewServeMux", "r.PathValue"},
			Idioms:      []string{"Register method-qualified patterns"},
			Gotchas:     []string{"Conflicting wildcard patterns panic at registration"},
			KataHook:    "Build a 2-route REST handler using PathValue",
		},
		{
			ID:          "c2",
			Language:    "go",
			Version:     "1.26",
			URL:         "https://go.dev/doc/effective_go#errors",
			HeadingPath: "Effective Go > Errors",
			ConceptSlug: "error-handling",
			SummaryMD:   "Wrap errors with fmt.Errorf and %w.",
		},
	}

	md := FormatKBContextMarkdown(chunks, 4096)
	for _, want := range []string{
		"net/http > ServeMux (1.26)",
		"https://pkg.go.dev/net/http#ServeMux",
		"`http-routing`",
		"http.NewServeMux, r.PathValue",
		"Kata Hook:",
		"Effective Go > Errors",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("expected rendered markdown to contain %q\n---\n%s", want, md)
		}
	}

	// Budget enforcement: tight budget should include first chunk and drop second.
	tight := FormatKBContextMarkdown(chunks, 600)
	if !strings.Contains(tight, "net/http > ServeMux") {
		t.Errorf("expected tight markdown to contain first chunk")
	}
	if strings.Contains(tight, "Effective Go > Errors") {
		t.Errorf("expected tight markdown to drop second chunk when over budget")
	}
}
