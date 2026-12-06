package kb

import (
	"net"
	"net/url"
	"path"
	"strings"

	"athena/internal/domain"
)

// RawDoc holds a fetched official documentation document prior to chunking or
// LLM distillation.
type RawDoc struct {
	URL         string
	Title       string
	Content     string
	ContentType string
	ETag        string
}

// allowedHosts enumerates official documentation hosts permitted by IsAllowedURL.
var allowedHosts = map[string]struct{}{
	"go.dev":                 {},
	"pkg.go.dev":             {},
	"doc.rust-lang.org":      {},
	"docs.python.org":        {},
	"www.typescriptlang.org": {},
	"antigravity.google":     {},
	"developer.mozilla.org":  {},
	"react.dev":              {},
}

// allowedRawGitHubPrefixes restricts raw.githubusercontent.com fetches to
// explicit official documentation repository prefixes.
var allowedRawGitHubPrefixes = []string{
	"/golang/website/",
	"/rust-lang/book/",
	"/python/cpython/",
	"/microsoft/TypeScript-Website/",
}

// DefaultSources returns the curated starter registry of official language and
// platform documentation sources.
func DefaultSources() []domain.KBSource {
	return []domain.KBSource{
		{
			ID:       "go-official",
			Language: "go",
			Version:  "1.26",
			Kind:     domain.KBSourceKindSitemapHTML,
			BaseURL:  "https://go.dev/doc/effective_go",
		},
		{
			ID:       "rust-official",
			Language: "rust",
			Version:  "2024",
			Kind:     domain.KBSourceKindSitemapHTML,
			BaseURL:  "https://doc.rust-lang.org/book/",
		},
		{
			ID:       "python-official",
			Language: "python",
			Version:  "3.13",
			Kind:     domain.KBSourceKindSitemapHTML,
			BaseURL:  "https://docs.python.org/3/tutorial/",
		},
		{
			ID:       "typescript-official",
			Language: "typescript",
			Version:  "5.x",
			Kind:     domain.KBSourceKindSitemapHTML,
			BaseURL:  "https://www.typescriptlang.org/docs/handbook/",
		},
		{
			ID:       "antigravity-official",
			Language: "antigravity",
			Version:  "latest",
			Kind:     domain.KBSourceKindLLMSTxt,
			BaseURL:  "https://antigravity.google/llms.txt",
		},
	}
}

// SourceForLanguage looks up the default official documentation source for a
// language name or alias (e.g. "golang", "py", "ts", "rs").
func SourceForLanguage(lang string) (domain.KBSource, bool) {
	norm := domain.NormalizeLanguage(lang)
	if norm == "" {
		return domain.KBSource{}, false
	}
	for _, src := range DefaultSources() {
		if domain.NormalizeLanguage(src.Language) == norm {
			return src, true
		}
	}
	return domain.KBSource{}, false
}

// IsAllowedURL enforces strict SSRF protection for official documentation
// fetches: HTTPS only, no embedded credentials, no IP literals or local hosts,
// default HTTPS port only, and an explicit allowlisted documentation host.
func IsAllowedURL(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	if u.User != nil {
		return false
	}
	if port := u.Port(); port != "" && port != "443" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return false
	}
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return false
	}
	if host == "raw.githubusercontent.com" {
		cleanPath := path.Clean(u.Path)
		for _, prefix := range allowedRawGitHubPrefixes {
			if strings.HasPrefix(cleanPath, prefix) {
				return true
			}
		}
		return false
	}
	_, ok := allowedHosts[host]
	return ok
}
