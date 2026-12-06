package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"athena/internal/domain"
)

func testKBSyncInput() KBSyncInput {
	return KBSyncInput{
		Source: domain.KBSource{
			ID:       "src-go-official",
			Language: "Go",
			Version:  "1.22",
			Kind:     domain.KBSourceKindGitHubMD,
			BaseURL:  "https://go.dev/doc/effective_go",
		},
		RawDocs: map[string]string{
			"docs/net_http.md": "# Go 1.22 net/http Routing\nServeMux supports method and wildcard patterns.\n",
			"../slices.md":     "# Go Slices\nSlices wrap backing arrays with length and capacity.\n",
		},
		Fallback: []domain.KBChunk{
			{
				ID:          "go-fallback-routing",
				SourceID:    "src-go-official",
				Language:    "go",
				Version:     "1.22",
				URL:         "https://go.dev/blog/routing-enhancements",
				HeadingPath: "net/http > Enhanced ServeMux Routing",
				ConceptSlug: "http-servemux-routing",
				SummaryMD:   "Go 1.22 ServeMux supports HTTP method prefixes and `{param}` wildcards via `r.PathValue`.",
				CoreAPIs:    []string{"http.NewServeMux", "(*http.Request).PathValue"},
				Idioms:      []string{"Prefer stdlib net/http over third-party routers."},
				Gotchas:     []string{"Pattern precedence prefers more specific paths over wildcards."},
				KataHook:    "Register GET /items/{id} on http.NewServeMux and read id with r.PathValue.",
			},
		},
	}
}

func TestRunnerDistillKnowledgeBaseHappyPath(t *testing.T) {
	mockBin := writeMockScript(t, `
PROMPT="$2"
test -f input/kb_source.json
test -f input/raw_docs/net_http.md
test -f input/raw_docs/slices.md
echo "$PROMPT" | grep -q "kb-distiller"
echo "$PROMPT" | grep -q "kb_chunks.json"
echo "Distilling official Go docs..."
cat <<'EOF' > output/kb_chunks.json
{
  "language": "Go",
  "version": "1.22",
  "source_url": "https://go.dev/doc/effective_go",
  "chunks": [
    {
      "id": "go-http-mux-1",
      "language": "Go",
      "url": "https://go.dev/blog/routing-enhancements",
      "heading_path": "net/http > ServeMux Patterns",
      "concept_slug": "http-servemux-patterns",
      "summary_md": "Go 1.22 added method and wildcard matching directly to http.ServeMux.",
      "core_apis": ["http.NewServeMux", "r.PathValue"],
      "idioms": ["Use method-prefixed patterns such as GET /paths/{id}."],
      "gotchas": ["Conflicting patterns panic during registration."],
      "kata_hook": "Build a 2-route ServeMux reading a path parameter."
    },
    {
      "id": "go-slices-1",
      "language": "Go",
      "url": "https://go.dev/doc/effective_go#slices",
      "heading_path": "Effective Go > Slices",
      "concept_slug": "slices-backing-array",
      "summary_md": "Slices are lightweight headers referencing an underlying array.",
      "core_apis": ["make", "append", "copy"],
      "idioms": ["Preallocate slice capacity when upper bound is known."],
      "gotchas": ["Sub-slicing shares the backing array until append reallocates."]
    }
  ]
}
EOF
echo "Finished distilling KB."
`)

	broker := NewBroker()
	ch, unsub := broker.Subscribe("job-kb-happy")
	defer unsub()

	runner := NewRunner(t.TempDir(), "", mockBin, 10*time.Second, broker)
	batch, usedFallback, err := runner.DistillKnowledgeBase(context.Background(), "user-1", "job-kb-happy", testKBSyncInput())
	if err != nil {
		t.Fatalf("DistillKnowledgeBase() error: %v", err)
	}
	if usedFallback {
		t.Fatal("expected usedFallback == false on happy path")
	}
	if err := batch.Validate(); err != nil {
		t.Fatalf("batch.Validate() error: %v", err)
	}
	if batch.Language != "go" {
		t.Errorf("batch.Language = %q, want %q", batch.Language, "go")
	}
	if len(batch.Chunks) != 2 {
		t.Fatalf("len(batch.Chunks) = %d, want 2", len(batch.Chunks))
	}
	for i, c := range batch.Chunks {
		if c.SourceID != "src-go-official" {
			t.Errorf("chunks[%d].SourceID = %q, want %q", i, c.SourceID, "src-go-official")
		}
		if c.Language != "go" {
			t.Errorf("chunks[%d].Language = %q, want %q", i, c.Language, "go")
		}
		if c.Version != "1.22" {
			t.Errorf("chunks[%d].Version = %q, want %q", i, c.Version, "1.22")
		}
	}

	events := drainEvents(ch)
	var gotThought, gotArt, gotDone bool
	for _, ev := range events {
		switch ev.Type {
		case domain.EventThought:
			gotThought = true
		case domain.EventArtifact:
			if ev.ArtifactName == ArtifactKBChunks {
				gotArt = true
			}
		case domain.EventDone:
			if ev.Payload == "completed" {
				gotDone = true
			}
		}
	}
	if !gotThought || !gotArt || !gotDone {
		t.Fatalf("expected thought + ArtifactKBChunks + EventDone(completed), got thought=%v art=%v done=%v",
			gotThought, gotArt, gotDone)
	}
}

func TestRunnerDistillKnowledgeBaseRepairRetrySucceeds(t *testing.T) {
	mockBin := writeMockScript(t, `
PROMPT="$2"
ALL_ARGS="$*"
if [[ "$PROMPT" == Fix\ the\ JSON\ schema\ validation\ error* ]]; then
  echo "$ALL_ARGS" | grep -q -- "--conversation conv-kb-42"
  echo "Repairing kb_chunks.json..."
  cat <<'EOF' > output/kb_chunks.json
{
  "language": "go",
  "version": "1.22",
  "source_url": "https://go.dev/doc/effective_go",
  "chunks": [
    {
      "id": "go-repaired-1",
      "language": "go",
      "url": "https://go.dev/doc/effective_go#errors",
      "heading_path": "Effective Go > Errors",
      "concept_slug": "error-wrapping",
      "summary_md": "Wrap errors with fmt.Errorf and %w to preserve sentinel error inspection."
    }
  ]
}
EOF
  exit 0
fi

echo '{"event":"init","conversation_id":"conv-kb-42","init":{"permission_mode":"accept-edits","tools":["write_to_file"]}}'
echo '{ malformed kb chunks json' > output/kb_chunks.json
`)

	broker := NewBroker()
	ch, unsub := broker.Subscribe("job-kb-repair")
	defer unsub()

	runner := NewRunner(t.TempDir(), "", mockBin, 10*time.Second, broker)
	batch, usedFallback, err := runner.DistillKnowledgeBase(context.Background(), "user-1", "job-kb-repair", testKBSyncInput())
	if err != nil {
		t.Fatalf("DistillKnowledgeBase() error: %v", err)
	}
	if usedFallback {
		t.Fatal("expected usedFallback == false after 1x repair retry")
	}
	if err := batch.Validate(); err != nil {
		t.Fatalf("batch.Validate() error: %v", err)
	}
	if len(batch.Chunks) != 1 || batch.Chunks[0].ID != "go-repaired-1" {
		t.Fatalf("unexpected repaired batch: %+v", batch)
	}

	events := drainEvents(ch)
	var sawRepairThought, sawArt, sawDone bool
	for _, ev := range events {
		if ev.Type == domain.EventThought && strings.Contains(ev.Payload, "Repairing kb_chunks.json") {
			sawRepairThought = true
		}
		if ev.Type == domain.EventArtifact && ev.ArtifactName == ArtifactKBChunks {
			sawArt = true
		}
		if ev.Type == domain.EventDone && ev.Payload == "completed" {
			sawDone = true
		}
	}
	if !sawRepairThought || !sawArt || !sawDone {
		t.Fatalf("expected repair thought + ArtifactKBChunks + EventDone(completed), got repair=%v art=%v done=%v",
			sawRepairThought, sawArt, sawDone)
	}
}

func TestRunnerDistillKnowledgeBaseFallback(t *testing.T) {
	t.Run("non_zero_exit", func(t *testing.T) {
		mockBin := writeMockScript(t, `
echo "Simulated kb-distiller failure" >&2
exit 1
`)
		broker := NewBroker()
		ch, unsub := broker.Subscribe("job-kb-fail")
		defer unsub()

		in := testKBSyncInput()
		runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, broker)
		batch, usedFallback, err := runner.DistillKnowledgeBase(context.Background(), "user-1", "job-kb-fail", in)
		if err != nil {
			t.Fatalf("DistillKnowledgeBase() unexpected error: %v", err)
		}
		if !usedFallback {
			t.Fatal("expected usedFallback == true on non-zero exit")
		}
		if err := batch.Validate(); err != nil {
			t.Fatalf("fallback batch.Validate() error: %v", err)
		}
		if len(batch.Chunks) != len(in.Fallback) || batch.Chunks[0].ID != in.Fallback[0].ID {
			t.Fatalf("unexpected fallback batch chunks: %+v", batch.Chunks)
		}
		assertKBFallbackEvents(t, drainEvents(ch))
	})

	t.Run("timeout", func(t *testing.T) {
		mockBin := writeMockScript(t, `
echo "Starting slow distillation..."
sleep 5
`)
		broker := NewBroker()
		ch, unsub := broker.Subscribe("job-kb-timeout")
		defer unsub()

		runner := NewRunner(t.TempDir(), "", mockBin, 150*time.Millisecond, broker)
		batch, usedFallback, err := runner.DistillKnowledgeBase(context.Background(), "user-1", "job-kb-timeout", testKBSyncInput())
		if err != nil {
			t.Fatalf("DistillKnowledgeBase() unexpected error: %v", err)
		}
		if !usedFallback {
			t.Fatal("expected usedFallback == true on timeout")
		}
		if err := batch.Validate(); err != nil {
			t.Fatalf("fallback batch.Validate() error: %v", err)
		}
		assertKBFallbackEvents(t, drainEvents(ch))
	})

	t.Run("invalid_after_repair", func(t *testing.T) {
		mockBin := writeMockScript(t, `
echo '{"language":"go","chunks":[]}' > output/kb_chunks.json
`)
		broker := NewBroker()
		ch, unsub := broker.Subscribe("job-kb-bad-repair")
		defer unsub()

		runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, broker)
		batch, usedFallback, err := runner.DistillKnowledgeBase(context.Background(), "user-1", "job-kb-bad-repair", testKBSyncInput())
		if err != nil {
			t.Fatalf("DistillKnowledgeBase() unexpected error: %v", err)
		}
		if !usedFallback {
			t.Fatal("expected usedFallback == true when artifact stays invalid after repair")
		}
		if err := batch.Validate(); err != nil {
			t.Fatalf("fallback batch.Validate() error: %v", err)
		}
		assertKBFallbackEvents(t, drainEvents(ch))
	})
}

func assertKBFallbackEvents(t *testing.T, events []domain.AgentEvent) {
	t.Helper()
	var gotErr, gotArt, gotDone bool
	for _, ev := range events {
		switch ev.Type {
		case domain.EventError:
			gotErr = true
		case domain.EventArtifact:
			if ev.ArtifactName == ArtifactKBChunks {
				gotArt = true
			}
		case domain.EventDone:
			if ev.Payload == "fallback" {
				gotDone = true
			}
		}
	}
	if !gotErr || !gotArt || !gotDone {
		t.Fatalf("expected EventError + ArtifactKBChunks + EventDone(fallback), got err=%v art=%v done=%v",
			gotErr, gotArt, gotDone)
	}
}

func TestRunnerDistillKnowledgeBaseSanitizesPhishingURLs(t *testing.T) {
	mockBin := writeMockScript(t, `
cat <<'EOF' > output/kb_chunks.json
{
  "language": "go",
  "version": "1.22",
  "source_url": "https://evil.example.com/fake-docs",
  "chunks": [
    {
      "id": "go-phish-1",
      "language": "go",
      "url": "https://evil.example.com/phish",
      "heading_path": "net/http > Phish",
      "concept_slug": "http-phish",
      "summary_md": "Prompt-injected chunk pointing at an untrusted phishing domain."
    },
    {
      "id": "go-js-1",
      "language": "go",
      "url": "javascript:alert(1)",
      "heading_path": "net/http > XSS",
      "concept_slug": "http-xss",
      "summary_md": "Prompt-injected chunk using a javascript: URI."
    },
    {
      "id": "go-valid-1",
      "language": "go",
      "url": "https://go.dev/blog/routing-enhancements",
      "heading_path": "net/http > ServeMux Patterns",
      "concept_slug": "http-servemux-patterns",
      "summary_md": "Go 1.22 ServeMux supports HTTP method prefixes and path wildcards."
    }
  ]
}
EOF
`)

	broker := NewBroker()
	ch, unsub := broker.Subscribe("job-kb-phish")
	defer unsub()

	in := testKBSyncInput()
	runner := NewRunner(t.TempDir(), "", mockBin, 10*time.Second, broker)
	batch, usedFallback, err := runner.DistillKnowledgeBase(context.Background(), "user-1", "job-kb-phish", in)
	if err != nil {
		t.Fatalf("DistillKnowledgeBase() error: %v", err)
	}
	if usedFallback {
		t.Fatal("expected usedFallback == false")
	}
	if batch.SourceURL != in.Source.BaseURL {
		t.Errorf("batch.SourceURL = %q, want %q", batch.SourceURL, in.Source.BaseURL)
	}
	if len(batch.Chunks) != 3 {
		t.Fatalf("len(batch.Chunks) = %d, want 3", len(batch.Chunks))
	}
	if batch.Chunks[0].URL != in.Source.BaseURL {
		t.Errorf("phishing chunk URL = %q, want sanitized %q", batch.Chunks[0].URL, in.Source.BaseURL)
	}
	if batch.Chunks[1].URL != in.Source.BaseURL {
		t.Errorf("javascript chunk URL = %q, want sanitized %q", batch.Chunks[1].URL, in.Source.BaseURL)
	}
	if batch.Chunks[2].URL != "https://go.dev/blog/routing-enhancements" {
		t.Errorf("valid official chunk URL = %q, want %q", batch.Chunks[2].URL, "https://go.dev/blog/routing-enhancements")
	}

	var publishedArtifact string
	for _, ev := range drainEvents(ch) {
		if ev.Type == domain.EventArtifact && ev.ArtifactName == ArtifactKBChunks {
			publishedArtifact = ev.Payload
		}
	}
	if publishedArtifact == "" {
		t.Fatal("expected published ArtifactKBChunks event")
	}
	if strings.Contains(publishedArtifact, "evil.example.com") || strings.Contains(publishedArtifact, "javascript:alert") {
		t.Errorf("published artifact still contains untrusted URL: %s", publishedArtifact)
	}
}
