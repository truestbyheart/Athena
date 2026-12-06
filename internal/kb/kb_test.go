package kb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"athena/internal/domain"
)

func TestDefaultSourcesAndLookup(t *testing.T) {
	sources := DefaultSources()
	if len(sources) < 5 {
		t.Fatalf("expected at least 5 default sources, got %d", len(sources))
	}

	required := map[string]bool{
		"go":          false,
		"rust":        false,
		"python":      false,
		"typescript":  false,
		"antigravity": false,
	}

	for _, src := range sources {
		if err := src.Validate(); err != nil {
			t.Errorf("default source %q failed validation: %v", src.ID, err)
		}
		if !IsAllowedURL(src.BaseURL) {
			t.Errorf("default source %q base URL %q rejected by IsAllowedURL", src.ID, src.BaseURL)
		}
		if _, ok := required[src.Language]; ok {
			required[src.Language] = true
		}
	}

	for lang, found := range required {
		if !found {
			t.Errorf("missing required starter source for language %q", lang)
		}
	}

	cases := []struct {
		query    string
		wantLang string
		wantOK   bool
	}{
		{"go", "go", true},
		{"golang", "go", true},
		{"rs", "rust", true},
		{"py", "python", true},
		{"ts", "typescript", true},
		{"ANTIGRAVITY", "antigravity", true},
		{"cobol", "", false},
		{"", "", false},
	}

	for _, tc := range cases {
		src, ok := SourceForLanguage(tc.query)
		if ok != tc.wantOK {
			t.Errorf("SourceForLanguage(%q) ok=%v, want %v", tc.query, ok, tc.wantOK)
			continue
		}
		if ok && src.Language != tc.wantLang {
			t.Errorf("SourceForLanguage(%q) language=%q, want %q", tc.query, src.Language, tc.wantLang)
		}
	}
}

func TestIsAllowedURL(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want bool
	}{
		{"go official", "https://go.dev/doc/effective_go", true},
		{"go raw github", "https://raw.githubusercontent.com/golang/website/master/_content/doc/effective_go.html", true},
		{"rust raw github", "https://raw.githubusercontent.com/rust-lang/book/main/src/ch04-01-what-is-ownership.md", true},
		{"raw github attacker repo rejected", "https://raw.githubusercontent.com/attacker/repo/main/evil.md", false},
		{"raw github path traversal rejected", "https://raw.githubusercontent.com/golang/website/../../attacker/repo/main/evil.md", false},
		{"rust book", "https://doc.rust-lang.org/book/", true},
		{"python tutorial", "https://docs.python.org/3/tutorial/", true},
		{"typescript handbook", "https://www.typescriptlang.org/docs/handbook/", true},
		{"antigravity llms txt", "https://antigravity.google/llms.txt", true},
		{"explicit 443 port", "https://go.dev:443/doc/effective_go", true},
		{"http scheme rejected", "http://go.dev/doc/effective_go", false},
		{"file scheme rejected", "file:///etc/passwd", false},
		{"loopback ipv4 rejected", "https://127.0.0.1/doc", false},
		{"loopback ipv6 rejected", "https://[::1]/doc", false},
		{"private rfc1918 rejected", "https://10.0.0.1/doc", false},
		{"metadata ip rejected", "https://169.254.169.254/latest/meta-data/", false},
		{"localhost rejected", "https://localhost/admin", false},
		{"userinfo spoofing rejected", "https://go.dev@evil.example.com/doc", false},
		{"non-443 port rejected", "https://go.dev:8443/doc/effective_go", false},
		{"unlisted host rejected", "https://evil.example.com/llms.txt", false},
		{"empty rejected", "", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsAllowedURL(tc.url); got != tc.want {
				t.Errorf("IsAllowedURL(%q) = %v, want %v", tc.url, got, tc.want)
			}
		})
	}
}

func TestFetchURL_ETagAndNotModified(t *testing.T) {
	const wantETag = `"etag-v1"`
	var gotUserAgent string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUserAgent = r.Header.Get("User-Agent")
		if r.Header.Get("If-None-Match") == wantETag {
			w.Header().Set("ETag", wantETag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", wantETag)
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		_, _ = w.Write([]byte("# Effective Go\n\nUse `http.ServeMux` for routing.\n"))
	}))
	defer srv.Close()

	// Default production fetcher must block local httptest URL via SSRF guard.
	prodFetcher := NewFetcher()
	if _, _, err := prodFetcher.FetchURL(context.Background(), srv.URL+"/doc.md", ""); err == nil {
		t.Fatal("expected production Fetcher to reject local httptest URL")
	}

	// Test fetcher configured with httptest client and test allowlist.
	f := &Fetcher{
		client:       srv.Client(),
		userAgent:    "Athena-Test-Agent/1.0",
		maxBodyBytes: 1024,
		urlValidator: func(string) bool { return true },
	}

	doc, notModified, err := f.FetchURL(context.Background(), srv.URL+"/doc.md", "")
	if err != nil {
		t.Fatalf("first FetchURL failed: %v", err)
	}
	if notModified {
		t.Fatal("expected notModified=false on initial fetch")
	}
	if gotUserAgent != "Athena-Test-Agent/1.0" {
		t.Errorf("User-Agent = %q, want %q", gotUserAgent, "Athena-Test-Agent/1.0")
	}
	if doc.ETag != wantETag {
		t.Errorf("ETag = %q, want %q", doc.ETag, wantETag)
	}
	if doc.Title != "Effective Go" {
		t.Errorf("Title = %q, want %q", doc.Title, "Effective Go")
	}
	if !strings.Contains(doc.Content, "http.ServeMux") {
		t.Errorf("unexpected content: %q", doc.Content)
	}

	// Conditional request with matching ETag -> 304 Not Modified.
	doc304, notModified, err := f.FetchURL(context.Background(), srv.URL+"/doc.md", wantETag)
	if err != nil {
		t.Fatalf("conditional FetchURL failed: %v", err)
	}
	if !notModified {
		t.Fatal("expected notModified=true on 304 response")
	}
	if doc304.ETag != wantETag {
		t.Errorf("304 ETag = %q, want %q", doc304.ETag, wantETag)
	}
}

func TestFetchURL_MaxBodyBytes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", 256)))
	}))
	defer srv.Close()

	f := &Fetcher{
		client:       srv.Client(),
		maxBodyBytes: 64,
		urlValidator: func(string) bool { return true },
	}

	if _, _, err := f.FetchURL(context.Background(), srv.URL+"/big.md", ""); err == nil {
		t.Fatal("expected error when response exceeds maxBodyBytes")
	}
}

func TestFetchLLMSTxt(t *testing.T) {
	const wantETag = `"llms-etag-v1"`

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/llms.txt":
			if r.Header.Get("If-None-Match") == wantETag {
				w.Header().Set("ETag", wantETag)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", wantETag)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(strings.Join([]string{
				"# Docs Index",
				"- [Intro](/docs/intro.md)",
				"- [Duplicate Intro](/docs/intro.md#section)",
				"- [External](https://other.example.com/docs/ext.md)",
				"- [HTML Page](/docs/page.html)",
				"- [Routing](" + srv.URL + "/docs/routing.md)",
				"- [Third Page](/docs/third.md)",
			}, "\n")))
		case "/docs/intro.md":
			w.Header().Set("Content-Type", "text/markdown")
			_, _ = w.Write([]byte("# Introduction\n\nWelcome to official docs.\n"))
		case "/docs/routing.md":
			w.Header().Set("Content-Type", "text/markdown")
			_, _ = w.Write([]byte("Routing details using `http.NewServeMux`.\n"))
		case "/docs/third.md":
			w.Header().Set("Content-Type", "text/markdown")
			_, _ = w.Write([]byte("# Third\n\nShould not be fetched when maxPages=2.\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	f := NewFetcherWithClient(srv.Client(), func(string) bool { return true })

	docs, gotETag, notModified, err := f.FetchLLMSTxt(context.Background(), srv.URL+"/llms.txt", "", 2)
	if err != nil {
		t.Fatalf("FetchLLMSTxt failed: %v", err)
	}
	if notModified {
		t.Fatal("expected notModified=false on initial FetchLLMSTxt")
	}
	if gotETag != wantETag {
		t.Errorf("FetchLLMSTxt ETag = %q, want %q", gotETag, wantETag)
	}
	if len(docs) != 2 {
		t.Fatalf("got %d docs, want 2", len(docs))
	}
	if docs[0].URL != srv.URL+"/docs/intro.md" || docs[0].Title != "Introduction" {
		t.Errorf("docs[0] = %+v, want intro.md / Introduction", docs[0])
	}
	if docs[1].URL != srv.URL+"/docs/routing.md" || docs[1].Title != "Routing" {
		t.Errorf("docs[1] = %+v, want routing.md / Routing", docs[1])
	}

	// Conditional request with matching ETag -> 304 Not Modified.
	docs304, etag304, notModified304, err := f.FetchLLMSTxt(context.Background(), srv.URL+"/llms.txt", wantETag, 2)
	if err != nil {
		t.Fatalf("conditional FetchLLMSTxt failed: %v", err)
	}
	if !notModified304 {
		t.Fatal("expected notModified=true on 304 FetchLLMSTxt")
	}
	if etag304 != wantETag {
		t.Errorf("304 ETag = %q, want %q", etag304, wantETag)
	}
	if len(docs304) != 0 {
		t.Errorf("expected no docs on 304 response, got %d", len(docs304))
	}
}

func TestNewFetcherWithClient_EnforcesCheckRedirect(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, srv.URL+"/disallowed", http.StatusFound)
		case "/disallowed":
			_, _ = w.Write([]byte("secret internal data"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	f := NewFetcherWithClient(srv.Client(), func(rawURL string) bool {
		return strings.HasPrefix(rawURL, srv.URL+"/start")
	})

	_, _, err := f.FetchURL(context.Background(), srv.URL+"/start", "")
	if err == nil {
		t.Fatal("expected NewFetcherWithClient to block redirect to disallowed target")
	}
	if !strings.Contains(err.Error(), "blocked by URL allowlist") {
		t.Errorf("unexpected error for disallowed redirect: %v", err)
	}

	// Zero-value Fetcher must also configure CheckRedirect on its fallback client.
	zeroClient := (&Fetcher{}).httpClient()
	if zeroClient.CheckRedirect == nil {
		t.Fatal("expected zero-value Fetcher httpClient() to set CheckRedirect")
	}
}

func TestExtractMainText(t *testing.T) {
	sampleHTML := `<!doctype html>
<html>
<head>
  <title>Effective Go</title>
  <style>.hidden { display: none; }</style>
</head>
<body>
  <nav><a href="/">Home</a><a href="/blog">Blog</a></nav>
  <main>
    <h1>Effective Go</h1>
    <p>Use <code>http.ServeMux</code> &amp; <code>context.Context</code> for handlers.</p>
    <script>console.log("should be stripped");</script>
    <h2>Concurrency</h2>
    <ul>
      <li>Share memory by communicating.</li>
      <li>Avoid leaking goroutines.</li>
    </ul>
    <pre><code class="language-go">if x &lt; y &amp;&amp; y &gt; 0 {
    fmt.Println(x)
}</code></pre>
    <footer>Copyright footer should vanish</footer>
  </main>
</body>
</html>`

	got := ExtractMainText(sampleHTML)

	for _, forbidden := range []string{"Home", "Blog", "display: none", "should be stripped", "Copyright footer"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("ExtractMainText leaked boilerplate %q:\n%s", forbidden, got)
		}
	}
	for _, want := range []string{
		"# Effective Go",
		"Use `http.ServeMux` & `context.Context` for handlers.",
		"## Concurrency",
		"- Share memory by communicating.",
		"```go\nif x < y && y > 0 {\n    fmt.Println(x)\n}\n```",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("ExtractMainText missing %q:\n%s", want, got)
		}
	}

	// Verify <article> fallback when <main> is absent.
	articleHTML := `<body><nav>Skip</nav><article><h1>Rust Ownership</h1><p>Each value has an owner.</p></article></body>`
	articleOut := ExtractMainText(articleHTML)
	if strings.Contains(articleOut, "Skip") || !strings.Contains(articleOut, "# Rust Ownership") {
		t.Errorf("article fallback failed: %q", articleOut)
	}
}

func TestChunkMarkdown(t *testing.T) {
	src := domain.KBSource{
		ID:       "go-official",
		Language: "go",
		Version:  "1.26",
		Kind:     domain.KBSourceKindSitemapHTML,
		BaseURL:  "https://go.dev/doc/effective_go",
	}

	md := `# Effective Go

Introductory overview of idiomatic Go with ` + "`fmt.Errorf`" + `.

## Concurrency

### Channels

Use ` + "`context.Context`" + ` and ` + "`http.ServeMux`" + ` with channels cleanly.

` + "```go" + `
// # Not A Heading Inside Fence
// ## Also Not A Heading
ch := make(chan int, 1)
ch <- 42
val := <-ch
fmt.Println(val)
` + "```" + `

After the code block, wrap errors with ` + "`fmt.Errorf`" + ` and avoid ` + "`panic`" + `.

### Select

Multiplex channels with ` + "`time.After`" + ` or ` + "`context.WithTimeout`" + `.
`

	doc := RawDoc{
		URL:         "https://go.dev/doc/effective_go",
		Title:       "Effective Go",
		Content:     md,
		ContentType: "text/markdown",
	}

	// Use a small maxChunkChars to force splitting around the fenced block
	// while ensuring the fenced block itself stays completely intact.
	chunks1 := ChunkMarkdown(src, doc, 180)
	chunks2 := ChunkMarkdown(src, doc, 180)

	if len(chunks1) < 3 {
		t.Fatalf("expected at least 3 chunks, got %d", len(chunks1))
	}

	// Validate determinism.
	if len(chunks1) != len(chunks2) {
		t.Fatalf("non-deterministic chunk count: %d vs %d", len(chunks1), len(chunks2))
	}
	for i := range chunks1 {
		if chunks1[i].ID != chunks2[i].ID {
			t.Errorf("chunk[%d] ID not deterministic: %q vs %q", i, chunks1[i].ID, chunks2[i].ID)
		}
		if chunks1[i].ContentHash != chunks2[i].ContentHash {
			t.Errorf("chunk[%d] ContentHash not deterministic: %q vs %q", i, chunks1[i].ContentHash, chunks2[i].ContentHash)
		}
		if err := chunks1[i].Validate(); err != nil {
			t.Errorf("chunk[%d] failed Validate(): %v", i, err)
		}
	}

	// Validate the full batch (checks unique IDs across all chunks).
	batch := domain.KBChunkBatch{
		Language:  src.Language,
		Version:   src.Version,
		SourceURL: doc.URL,
		Chunks:    chunks1,
	}
	if err := batch.Validate(); err != nil {
		t.Fatalf("KBChunkBatch.Validate() failed: %v", err)
	}

	// Verify heading breadcrumbs, intact fenced code block, no fake headings
	// from fence comments, and CoreAPIs extraction.
	var foundChannelsBreadcrumb, foundIntactFence, foundCoreAPI bool
	for _, c := range chunks1 {
		if strings.Contains(c.HeadingPath, "Not A Heading") {
			t.Errorf("comment inside fenced code block created heading: %q", c.HeadingPath)
		}
		if c.HeadingPath == "Effective Go > Concurrency > Channels" {
			foundChannelsBreadcrumb = true
		}
		if strings.Contains(c.SummaryMD, "ch := make(chan int, 1)") {
			if strings.Count(c.SummaryMD, "```") != 2 {
				t.Errorf("fenced code block was split across chunks:\n%s", c.SummaryMD)
			}
			foundIntactFence = true
		}
		for _, api := range c.CoreAPIs {
			if api == "http.ServeMux" || api == "context.Context" || api == "fmt.Errorf" {
				foundCoreAPI = true
			}
		}
	}

	if !foundChannelsBreadcrumb {
		t.Error("expected breadcrumb 'Effective Go > Concurrency > Channels'")
	}
	if !foundIntactFence {
		t.Error("expected intact fenced code block in chunks")
	}
	if !foundCoreAPI {
		t.Error("expected heuristic CoreAPIs extraction to find backticked APIs")
	}
}

func TestExtractMainText_UnicodeCaseFolding(t *testing.T) {
	// U+0130 ('İ') expands from 2 bytes to 3 bytes under strings.ToLower, and
	// U+212A ('K') shrinks from 3 bytes to 1 byte. Placing them before <main>
	// and <script> must not panic or corrupt slice offsets.
	sampleHTML := "<html><head><title>\u0130stanbul \u212Aelvin</title></head>" +
		"<body><nav>\u0130\u0130\u212A\u212A nav boilerplate</nav>" +
		"<MAIN>" +
		"<h1>\u0130diomatic Docs</h1>" +
		"<p>Temperature in \u212Aelvin and \u0130stanbul.</p>" +
		"<SCRIPT>var secret = 'drop-me';</SCRIPT>" +
		"<p>After script content.</p>" +
		"</MAIN></body></html>"

	got := ExtractMainText(sampleHTML)
	if strings.Contains(got, "drop-me") || strings.Contains(got, "nav boilerplate") {
		t.Errorf("ExtractMainText leaked stripped content:\n%s", got)
	}
	for _, want := range []string{
		"# \u0130diomatic Docs",
		"Temperature in \u212Aelvin and \u0130stanbul.",
		"After script content.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("ExtractMainText missing %q:\n%s", want, got)
		}
	}
}

func TestExtractMainTextToChunkMarkdown_PreservesGenericsAndIndentation(t *testing.T) {
	sampleHTML := `<html><body><main>
<h1>Rust Collections</h1>
<p>Return <code>Result&lt;T, E&gt;</code> when building a <code>Vec&lt;T&gt;</code>.</p>
<pre><code class="language-rust">fn build() -> Result&lt;Vec&lt;i32&gt;, String&gt; {
    let mut items: Vec&lt;i32&gt; = Vec::new();
    items.push(42);
    Ok(items)
}</code></pre>
</main></body></html>`

	md := ExtractMainText(sampleHTML)
	src := domain.KBSource{
		ID:       "rust-official",
		Language: "rust",
		Version:  "2024",
		Kind:     domain.KBSourceKindSitemapHTML,
		BaseURL:  "https://doc.rust-lang.org/book/",
	}
	doc := RawDoc{
		URL:         "https://doc.rust-lang.org/book/ch08-01-vectors.html",
		Title:       "Rust Collections",
		Content:     md,
		ContentType: "text/markdown",
	}

	chunks := ChunkMarkdown(src, doc, 0)
	if len(chunks) == 0 {
		t.Fatal("expected at least 1 chunk from extracted markdown")
	}

	var combined strings.Builder
	for _, c := range chunks {
		combined.WriteString(c.SummaryMD)
		combined.WriteByte('\n')
	}
	out := combined.String()
	for _, want := range []string{
		"`Vec<T>`",
		"`Result<T, E>`",
		"    let mut items: Vec<i32> = Vec::new();",
		"    items.push(42);",
		"    Ok(items)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("ChunkMarkdown output missing %q:\n%s", want, out)
		}
	}
}
