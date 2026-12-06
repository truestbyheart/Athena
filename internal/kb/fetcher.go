package kb

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
)

const (
	// DefaultFetchTimeout bounds a single documentation HTTP request.
	DefaultFetchTimeout = 20 * time.Second
	// DefaultMaxBodyBytes caps downloaded response size at 4 MiB.
	DefaultMaxBodyBytes int64 = 4 << 20
	// DefaultUserAgent identifies Athena when fetching official docs.
	DefaultUserAgent = "Athena-KB-Fetcher/1.0"
	// DefaultMaxLLMSPages caps the number of pages fetched from an llms.txt index.
	DefaultMaxLLMSPages = 20
	maxRedirects        = 5
)

var (
	mdLinkRe       = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
	htmlTitleRe    = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	htmlCommentRe  = regexp.MustCompile(`(?s)<!--.*?-->`)
	htmlPreRe      = regexp.MustCompile(`(?is)<pre\b[^>]*>(.*?)</pre>`)
	htmlCodeLangRe = regexp.MustCompile(`(?i)\b(?:language|lang)-([a-z0-9_+#.-]+)`)
	htmlHeadingRe  = regexp.MustCompile(`(?is)<h([1-6])\b[^>]*>(.*?)</h[1-6]>`)
	htmlInlineCode = regexp.MustCompile(`(?is)<code\b[^>]*>(.*?)</code>`)
	htmlListItemRe = regexp.MustCompile(`(?is)<li\b[^>]*>(.*?)</li>`)
	htmlBlockEndRe = regexp.MustCompile(`(?i)</(?:p|div|section|blockquote|tr|table|ul|ol|dl|dd|dt)>|<br\s*/?>`)
	htmlTagRe      = regexp.MustCompile(`<[^>]+>`)
	multiBlankRe   = regexp.MustCompile(`\n{3,}`)
	multiSpaceRe   = regexp.MustCompile(`[ \t]{2,}`)
)

// Fetcher downloads official documentation pages with bounded size, timeouts,
// ETag conditional requests, and SSRF allowlist checks.
type Fetcher struct {
	client       *http.Client
	userAgent    string
	maxBodyBytes int64
	urlValidator func(string) bool
}

// NewFetcher constructs a production Fetcher enforcing IsAllowedURL on initial
// requests and HTTP redirects, plus dial-time IP validation against private or
// local network addresses.
func NewFetcher() *Fetcher {
	f := &Fetcher{
		userAgent:    DefaultUserAgent,
		maxBodyBytes: DefaultMaxBodyBytes,
		urlValidator: IsAllowedURL,
	}
	f.client = &http.Client{
		Timeout:       DefaultFetchTimeout,
		Transport:     newSafeTransport(),
		CheckRedirect: f.checkRedirect,
	}
	return f
}

// NewFetcherWithClient constructs a Fetcher with a custom HTTP client and URL
// validator (useful for offline tests or custom internal doc mirrors).
// The provided client is shallow-copied and its CheckRedirect is wrapped with
// f.checkRedirect so redirect allowlist enforcement is never dropped.
func NewFetcherWithClient(client *http.Client, validator func(string) bool) *Fetcher {
	f := NewFetcher()
	if validator != nil {
		f.urlValidator = validator
	}
	if client != nil {
		cp := *client
		prevCheck := cp.CheckRedirect
		cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if err := f.checkRedirect(req, via); err != nil {
				return err
			}
			if prevCheck != nil {
				return prevCheck(req, via)
			}
			return nil
		}
		f.client = &cp
	}
	return f
}

func (f *Fetcher) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	if !f.isAllowed(req.URL.String()) {
		return fmt.Errorf("redirect target %q blocked by URL allowlist", req.URL.String())
	}
	return nil
}

func newSafeTransport() *http.Transport {
	var tr *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = dt.Clone()
	} else {
		tr = &http.Transport{}
	}
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("parse dial address %q: %w", addr, err)
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("resolve host %q: %w", host, err)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("resolve host %q: no IP addresses found", host)
		}
		for _, ipAddr := range ips {
			if isDisallowedIP(ipAddr.IP) {
				return nil, fmt.Errorf("dial %q blocked: resolved to disallowed IP %s", host, ipAddr.IP.String())
			}
		}
		var lastErr error
		for _, ipAddr := range ips {
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, fmt.Errorf("dial %q: %w", addr, lastErr)
	}
	return tr
}

func isDisallowedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	return ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() ||
		ip.IsMulticast() ||
		ip.IsInterfaceLocalMulticast()
}

func (f *Fetcher) isAllowed(rawURL string) bool {
	if f != nil && f.urlValidator != nil {
		return f.urlValidator(rawURL)
	}
	return IsAllowedURL(rawURL)
}

func (f *Fetcher) httpClient() *http.Client {
	if f != nil && f.client != nil {
		return f.client
	}
	return &http.Client{
		Timeout:       DefaultFetchTimeout,
		CheckRedirect: f.checkRedirect,
	}
}

func (f *Fetcher) bodyLimit() int64 {
	if f != nil && f.maxBodyBytes > 0 {
		return f.maxBodyBytes
	}
	return DefaultMaxBodyBytes
}

func (f *Fetcher) agentHeader() string {
	if f != nil && strings.TrimSpace(f.userAgent) != "" {
		return f.userAgent
	}
	return DefaultUserAgent
}

// FetchURL retrieves rawURL with optional ETag conditional validation.
// When the server responds with 304 Not Modified, notModified is true and err is nil.
func (f *Fetcher) FetchURL(ctx context.Context, rawURL, etag string) (RawDoc, bool, error) {
	if !f.isAllowed(rawURL) {
		return RawDoc{}, false, fmt.Errorf("fetch %q: URL rejected by official docs allowlist", rawURL)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return RawDoc{}, false, fmt.Errorf("create request for %q: %w", rawURL, err)
	}
	req.Header.Set("User-Agent", f.agentHeader())
	req.Header.Set("Accept", "text/markdown, text/plain, text/html;q=0.9, */*;q=0.1")
	if trimmedETag := strings.TrimSpace(etag); trimmedETag != "" {
		req.Header.Set("If-None-Match", trimmedETag)
	}

	resp, err := f.httpClient().Do(req)
	if err != nil {
		return RawDoc{}, false, fmt.Errorf("http get %q: %w", rawURL, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	respETag := strings.TrimSpace(resp.Header.Get("ETag"))
	if resp.StatusCode == http.StatusNotModified {
		if respETag == "" {
			respETag = strings.TrimSpace(etag)
		}
		return RawDoc{
			URL:  rawURL,
			ETag: respETag,
		}, true, nil
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return RawDoc{}, false, fmt.Errorf("fetch %q: unexpected status %d %s", rawURL, resp.StatusCode, resp.Status)
	}

	limit := f.bodyLimit()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return RawDoc{}, false, fmt.Errorf("read response body for %q: %w", rawURL, err)
	}
	if int64(len(body)) > limit {
		return RawDoc{}, false, fmt.Errorf("fetch %q: response body exceeds %d byte limit", rawURL, limit)
	}

	contentType := resp.Header.Get("Content-Type")
	content := string(body)
	title := extractDocTitle(rawURL, content, contentType)

	return RawDoc{
		URL:         rawURL,
		Title:       title,
		Content:     content,
		ContentType: contentType,
		ETag:        respETag,
	}, false, nil
}

// FetchLLMSTxt fetches an llms.txt index with optional ETag conditional
// validation, extracts Markdown links to .md files on the same host, and
// fetches up to maxPages official documents. When the index responds with
// 304 Not Modified, notModified is true and err is nil.
func (f *Fetcher) FetchLLMSTxt(ctx context.Context, indexURL, etag string, maxPages int) ([]RawDoc, string, bool, error) {
	if maxPages <= 0 {
		maxPages = DefaultMaxLLMSPages
	}

	indexDoc, notModified, err := f.FetchURL(ctx, indexURL, etag)
	if err != nil {
		return nil, "", false, fmt.Errorf("fetch llms.txt index %q: %w", indexURL, err)
	}
	if notModified {
		return nil, indexDoc.ETag, true, nil
	}

	baseURL, err := url.Parse(indexURL)
	if err != nil {
		return nil, "", false, fmt.Errorf("parse llms.txt index url %q: %w", indexURL, err)
	}
	baseHost := strings.ToLower(baseURL.Hostname())

	type linkCandidate struct {
		url   string
		title string
	}

	matches := mdLinkRe.FindAllStringSubmatch(indexDoc.Content, -1)
	seen := make(map[string]struct{}, len(matches))
	seen[indexURL] = struct{}{}
	candidates := make([]linkCandidate, 0, maxPages)

	for _, m := range matches {
		if len(candidates) >= maxPages {
			break
		}
		label := strings.TrimSpace(m[1])
		rawHref := strings.TrimSpace(m[2])
		if rawHref == "" {
			continue
		}
		ref, parseErr := url.Parse(rawHref)
		if parseErr != nil {
			continue
		}
		resolved := baseURL.ResolveReference(ref)
		resolved.Fragment = ""

		if !strings.EqualFold(resolved.Hostname(), baseHost) {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(resolved.Path), ".md") {
			continue
		}
		resolvedStr := resolved.String()
		if _, dup := seen[resolvedStr]; dup {
			continue
		}
		if !f.isAllowed(resolvedStr) {
			continue
		}
		seen[resolvedStr] = struct{}{}
		candidates = append(candidates, linkCandidate{
			url:   resolvedStr,
			title: label,
		})
	}

	if len(candidates) == 0 {
		return nil, indexDoc.ETag, false, nil
	}

	docs := make([]RawDoc, 0, len(candidates))
	var lastErr error
	for _, cand := range candidates {
		doc, _, fetchErr := f.FetchURL(ctx, cand.url, "")
		if fetchErr != nil {
			if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, "", false, fmt.Errorf("fetch llms.txt page %q: %w", cand.url, fetchErr)
			}
			lastErr = fetchErr
			continue
		}
		if cand.title != "" && extractContentTitle(doc.Content, doc.ContentType) == "" {
			doc.Title = cand.title
		}
		docs = append(docs, doc)
	}

	if len(docs) == 0 && lastErr != nil {
		return nil, "", false, fmt.Errorf("fetch llms.txt pages from %q: %w", indexURL, lastErr)
	}
	return docs, indexDoc.ETag, false, nil
}

// ExtractMainText converts HTML into clean Markdown/plain text by focusing on
// <main> or <article>, stripping boilerplate tags (<script>, <style>, <nav>,
// <footer>), and preserving headings and fenced code blocks.
func ExtractMainText(rawHTML string) string {
	s := strings.ReplaceAll(rawHTML, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	if strings.TrimSpace(s) == "" {
		return ""
	}

	if mainContent, ok := extractTagBlock(s, "main"); ok {
		s = mainContent
	} else if articleContent, ok := extractTagBlock(s, "article"); ok {
		s = articleContent
	} else if bodyContent, ok := extractTagBlock(s, "body"); ok {
		s = bodyContent
	}

	s = htmlCommentRe.ReplaceAllString(s, "")
	for _, tag := range []string{"script", "style", "nav", "footer", "noscript", "svg"} {
		s = stripTagBlocks(s, tag)
	}

	// Preserve <pre> code blocks verbatim behind placeholders so later
	// whitespace normalization does not corrupt indentation.
	var codeBlocks []string
	s = htmlPreRe.ReplaceAllStringFunc(s, func(match string) string {
		lang := ""
		if lm := htmlCodeLangRe.FindStringSubmatch(match); len(lm) == 2 {
			lang = strings.ToLower(lm[1])
		}
		sub := htmlPreRe.FindStringSubmatch(match)
		inner := ""
		if len(sub) == 2 {
			inner = sub[1]
		}
		inner = htmlTagRe.ReplaceAllString(inner, "")
		inner = html.UnescapeString(inner)
		inner = strings.Trim(inner, "\n")

		placeholder := fmt.Sprintf("\n\nATHENA_CODE_BLOCK_%d_PLACEHOLDER\n\n", len(codeBlocks))
		fenced := fmt.Sprintf("```%s\n%s\n```", lang, inner)
		codeBlocks = append(codeBlocks, fenced)
		return placeholder
	})

	// Convert headings h1-h6 to ATX Markdown headings.
	s = htmlHeadingRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := htmlHeadingRe.FindStringSubmatch(match)
		if len(sub) != 3 {
			return match
		}
		level := int(sub[1][0] - '0')
		if level < 1 || level > 6 {
			level = 2
		}
		text := cleanInlineHTML(sub[2])
		if text == "" {
			return ""
		}
		return "\n\n" + strings.Repeat("#", level) + " " + text + "\n\n"
	})

	// Convert inline <code> spans to backticked code behind placeholders so
	// later tag stripping does not eat generic type parameters like Vec<T>.
	var inlineCodes []string
	s = htmlInlineCode.ReplaceAllStringFunc(s, func(match string) string {
		sub := htmlInlineCode.FindStringSubmatch(match)
		if len(sub) != 2 {
			return match
		}
		text := htmlTagRe.ReplaceAllString(sub[1], "")
		text = html.UnescapeString(text)
		text = strings.TrimSpace(text)
		if text == "" {
			return ""
		}
		placeholder := fmt.Sprintf("ATHENA_INLINE_CODE_%d_PLACEHOLDER", len(inlineCodes))
		inlineCodes = append(inlineCodes, "`"+text+"`")
		return placeholder
	})

	// Convert list items.
	s = htmlListItemRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := htmlListItemRe.FindStringSubmatch(match)
		if len(sub) != 2 {
			return match
		}
		text := cleanInlineHTML(sub[1])
		if text == "" {
			return ""
		}
		return "\n- " + text
	})

	// Turn closing block tags and <br> into paragraph/line breaks.
	s = htmlBlockEndRe.ReplaceAllString(s, "\n\n")
	s = htmlTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)

	// Normalize non-code whitespace line by line.
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		trimmed = multiSpaceRe.ReplaceAllString(trimmed, " ")
		lines[i] = trimmed
	}
	s = strings.Join(lines, "\n")
	s = multiBlankRe.ReplaceAllString(s, "\n\n")

	// Restore inline code spans and fenced code blocks verbatim.
	for i, span := range inlineCodes {
		placeholder := fmt.Sprintf("ATHENA_INLINE_CODE_%d_PLACEHOLDER", i)
		s = strings.ReplaceAll(s, placeholder, span)
	}
	for i, block := range codeBlocks {
		placeholder := fmt.Sprintf("ATHENA_CODE_BLOCK_%d_PLACEHOLDER", i)
		s = strings.Replace(s, placeholder, block, 1)
	}

	return strings.TrimSpace(s)
}

func cleanInlineHTML(fragment string) string {
	text := htmlTagRe.ReplaceAllString(fragment, "")
	text = html.UnescapeString(text)
	text = strings.Join(strings.Fields(text), " ")
	return strings.TrimSpace(text)
}

func extractDocTitle(rawURL, content, contentType string) string {
	if title := extractContentTitle(content, contentType); title != "" {
		return title
	}
	if u, err := url.Parse(rawURL); err == nil {
		base := path.Base(strings.TrimSuffix(u.Path, "/"))
		if base != "" && base != "/" && base != "." {
			return strings.TrimSuffix(base, path.Ext(base))
		}
	}
	return ""
}

func extractContentTitle(content, contentType string) string {
	if strings.Contains(strings.ToLower(contentType), "text/html") || strings.Contains(strings.ToLower(content), "<html") {
		if m := htmlTitleRe.FindStringSubmatch(content); len(m) == 2 {
			if title := cleanInlineHTML(m[1]); title != "" {
				return title
			}
		}
	}
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "# ") {
			if title := strings.TrimSpace(strings.TrimPrefix(trimmed, "# ")); title != "" {
				return title
			}
		}
	}
	return ""
}

// asciiToLower lowercases only ASCII A-Z bytes, preserving exact 1:1 byte
// length and offsets with s so slicing s with indices computed on the lowercased
// copy never panics on multi-byte Unicode case-folding (e.g. U+0130, U+212A).
func asciiToLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// extractTagBlock returns the inner HTML of the first balanced <tag>...</tag>
// element found (case-insensitive).
func extractTagBlock(s, tag string) (string, bool) {
	lower := asciiToLower(s)
	openPrefix := "<" + asciiToLower(tag)
	closePrefix := "</" + asciiToLower(tag)

	startIdx := findTagStart(lower, openPrefix, 0)
	if startIdx < 0 {
		return "", false
	}
	openEnd := strings.IndexByte(s[startIdx:], '>')
	if openEnd < 0 {
		return "", false
	}
	contentStart := startIdx + openEnd + 1

	depth := 1
	pos := contentStart
	for pos < len(lower) {
		nextOpen := findTagStart(lower, openPrefix, pos)
		nextClose := findTagStart(lower, closePrefix, pos)
		if nextClose < 0 {
			return "", false
		}
		if nextOpen >= 0 && nextOpen < nextClose {
			end := strings.IndexByte(lower[nextOpen:], '>')
			if end < 0 {
				return "", false
			}
			depth++
			pos = nextOpen + end + 1
			continue
		}
		depth--
		if depth == 0 {
			return s[contentStart:nextClose], true
		}
		end := strings.IndexByte(lower[nextClose:], '>')
		if end < 0 {
			return "", false
		}
		pos = nextClose + end + 1
	}
	return "", false
}

// stripTagBlocks removes all balanced <tag>...</tag> blocks (case-insensitive).
func stripTagBlocks(s, tag string) string {
	openPrefix := "<" + asciiToLower(tag)
	closePrefix := "</" + asciiToLower(tag)

	var out strings.Builder
	out.Grow(len(s))

	lower := asciiToLower(s)
	pos := 0
	for pos < len(s) {
		startIdx := findTagStart(lower, openPrefix, pos)
		if startIdx < 0 {
			out.WriteString(s[pos:])
			break
		}
		out.WriteString(s[pos:startIdx])

		openEnd := strings.IndexByte(lower[startIdx:], '>')
		if openEnd < 0 {
			break
		}
		scan := startIdx + openEnd + 1
		depth := 1
		for scan < len(lower) && depth > 0 {
			nextOpen := findTagStart(lower, openPrefix, scan)
			nextClose := findTagStart(lower, closePrefix, scan)
			if nextClose < 0 {
				scan = len(lower)
				break
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				end := strings.IndexByte(lower[nextOpen:], '>')
				if end < 0 {
					scan = len(lower)
					break
				}
				depth++
				scan = nextOpen + end + 1
				continue
			}
			end := strings.IndexByte(lower[nextClose:], '>')
			if end < 0 {
				scan = len(lower)
				break
			}
			depth--
			scan = nextClose + end + 1
		}
		pos = scan
	}
	return out.String()
}

func findTagStart(lower, prefix string, from int) int {
	for {
		idx := strings.Index(lower[from:], prefix)
		if idx < 0 {
			return -1
		}
		abs := from + idx
		after := abs + len(prefix)
		if after >= len(lower) {
			return -1
		}
		ch := lower[after]
		if ch == '>' || ch == ' ' || ch == '\t' || ch == '\n' || ch == '/' {
			return abs
		}
		from = after
	}
}
