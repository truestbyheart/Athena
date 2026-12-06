package kb

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"athena/internal/domain"
)

const (
	// DefaultMaxChunkChars is the default target upper bound for a fallback
	// Markdown chunk when maxChunkChars <= 0.
	DefaultMaxChunkChars = 2400
	maxCoreAPIsPerChunk  = 12
)

var (
	inlineBacktickRe = regexp.MustCompile("`([^`\n]{2,64})`")
	apiIdentRe       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.:<>()\[\]*&/-]{0,62}[A-Za-z0-9_)\]>]$`)
)

type mdSection struct {
	headingPath string
	leafHeading string
	lines       []string
}

type atomicBlock struct {
	text    string
	isFence bool
}

// ChunkMarkdown splits a Markdown (or HTML) RawDoc into deterministic,
// heading-aware domain.KBChunk records while preserving fenced code blocks
// intact. Every returned chunk satisfies KBChunk.Validate().
func ChunkMarkdown(src domain.KBSource, doc RawDoc, maxChunkChars int) []domain.KBChunk {
	if maxChunkChars <= 0 {
		maxChunkChars = DefaultMaxChunkChars
	}

	content := doc.Content
	if strings.Contains(strings.ToLower(doc.ContentType), "text/html") {
		content = ExtractMainText(content)
	}
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	if strings.TrimSpace(content) == "" {
		return nil
	}

	lang := domain.NormalizeLanguage(src.Language)
	if lang == "" {
		lang = "general"
	}
	chunkURL := strings.TrimSpace(doc.URL)
	if chunkURL == "" {
		chunkURL = strings.TrimSpace(src.BaseURL)
	}
	if chunkURL == "" {
		chunkURL = "https://unknown.invalid"
	}
	fallbackTitle := strings.TrimSpace(doc.Title)
	if fallbackTitle == "" {
		fallbackTitle = strings.ToUpper(lang[:1]) + lang[1:] + " Documentation"
	}

	sections := splitMarkdownSections(content, fallbackTitle)
	if len(sections) == 0 {
		return nil
	}

	chunks := make([]domain.KBChunk, 0, len(sections))
	pathCounts := make(map[string]int, len(sections))

	for _, sec := range sections {
		body := strings.TrimSpace(strings.Join(sec.lines, "\n"))
		if body == "" {
			continue
		}

		pieces := splitSectionRespectingFences(body, maxChunkChars)
		for _, piece := range pieces {
			summary := strings.TrimSpace(piece)
			if summary == "" {
				continue
			}

			headingPath := strings.TrimSpace(sec.headingPath)
			if headingPath == "" {
				headingPath = fallbackTitle
			}
			slugSource := sec.leafHeading
			if slugSource == "" {
				slugSource = headingPath
			}
			conceptSlug := slugifyConcept(slugSource)

			occurrence := pathCounts[headingPath]
			pathCounts[headingPath] = occurrence + 1

			contentHash := sha256Hex(summary)
			idInput := strings.Join([]string{
				strings.TrimSpace(src.ID),
				chunkURL,
				headingPath,
				strconv.Itoa(occurrence),
			}, "\n")
			idHash := sha256Hex(idInput)
			chunkID := fmt.Sprintf("%s-%s-%s", lang, conceptSlug, idHash[:12])

			chunk := domain.KBChunk{
				ID:          chunkID,
				SourceID:    strings.TrimSpace(src.ID),
				Language:    lang,
				Version:     strings.TrimSpace(src.Version),
				URL:         chunkURL,
				HeadingPath: headingPath,
				ConceptSlug: conceptSlug,
				SummaryMD:   summary,
				CoreAPIs:    extractCoreAPIs(summary),
				ContentHash: contentHash,
			}
			if err := chunk.Validate(); err == nil {
				chunks = append(chunks, chunk)
			}
		}
	}

	return chunks
}

func splitMarkdownSections(content, fallbackTitle string) []mdSection {
	lines := strings.Split(content, "\n")

	var (
		stack      [3]string
		sections   []mdSection
		current    mdSection
		hasCurrent bool
		hasBody    bool
		inFence    bool
		fenceChar  byte
		fenceLen   int
	)

	flush := func() {
		if !hasCurrent {
			return
		}
		if hasBody && strings.TrimSpace(strings.Join(current.lines, "\n")) != "" {
			sections = append(sections, current)
		}
		current = mdSection{}
		hasCurrent = false
		hasBody = false
	}

	for _, line := range lines {
		if ch, n, ok := parseFenceDelimiter(line); ok {
			if !inFence {
				inFence = true
				fenceChar = ch
				fenceLen = n
			} else if ch == fenceChar && n >= fenceLen && isClosingFenceLine(line, ch, n) {
				inFence = false
				fenceChar = 0
				fenceLen = 0
			}
			if !hasCurrent {
				current = mdSection{
					headingPath: fallbackTitle,
					leafHeading: fallbackTitle,
				}
				hasCurrent = true
			}
			current.lines = append(current.lines, line)
			hasBody = true
			continue
		}

		if !inFence {
			if level, title, ok := parseATXHeading(line); ok && level >= 1 && level <= 3 {
				flush()
				stack[level-1] = title
				for i := level; i < len(stack); i++ {
					stack[i] = ""
				}
				current = mdSection{
					headingPath: buildHeadingPath(stack, fallbackTitle),
					leafHeading: title,
					lines:       []string{line},
				}
				hasCurrent = true
				hasBody = false
				continue
			}
		}

		if !hasCurrent {
			if strings.TrimSpace(line) == "" {
				continue
			}
			current = mdSection{
				headingPath: fallbackTitle,
				leafHeading: fallbackTitle,
			}
			hasCurrent = true
		}
		current.lines = append(current.lines, line)
		if strings.TrimSpace(line) != "" {
			hasBody = true
		}
	}

	flush()
	return sections
}

func splitSectionRespectingFences(body string, maxChunkChars int) []string {
	if len(body) <= maxChunkChars {
		return []string{body}
	}

	blocks := parseAtomicBlocks(body)
	if len(blocks) == 0 {
		return nil
	}

	var (
		out []string
		buf strings.Builder
	)

	flushBuf := func() {
		if s := strings.TrimSpace(buf.String()); s != "" {
			out = append(out, s)
		}
		buf.Reset()
	}

	for _, blk := range blocks {
		if blk.isFence {
			// Never split a fenced code block; flush current buffer if adding
			// the fence would exceed maxChunkChars.
			if buf.Len() > 0 && buf.Len()+2+len(blk.text) > maxChunkChars {
				flushBuf()
			}
			if buf.Len() > 0 {
				buf.WriteString("\n\n")
			}
			buf.WriteString(blk.text)
			if buf.Len() >= maxChunkChars {
				flushBuf()
			}
			continue
		}

		// Non-fenced paragraph block.
		if buf.Len() > 0 && buf.Len()+2+len(blk.text) > maxChunkChars {
			flushBuf()
		}

		if len(blk.text) <= maxChunkChars {
			if buf.Len() > 0 {
				buf.WriteString("\n\n")
			}
			buf.WriteString(blk.text)
			continue
		}

		// Oversized non-fenced paragraph: split on line boundaries.
		for _, line := range strings.Split(blk.text, "\n") {
			if buf.Len() > 0 && buf.Len()+1+len(line) > maxChunkChars {
				flushBuf()
			}
			if buf.Len() > 0 {
				buf.WriteByte('\n')
			}
			buf.WriteString(line)
		}
	}

	flushBuf()
	return out
}

func parseAtomicBlocks(body string) []atomicBlock {
	lines := strings.Split(body, "\n")
	var (
		blocks    []atomicBlock
		curLines  []string
		inFence   bool
		fenceChar byte
		fenceLen  int
	)

	flushText := func() {
		if len(curLines) == 0 {
			return
		}
		text := strings.TrimSpace(strings.Join(curLines, "\n"))
		if text != "" {
			blocks = append(blocks, atomicBlock{text: text, isFence: false})
		}
		curLines = curLines[:0]
	}

	flushFence := func() {
		if len(curLines) == 0 {
			return
		}
		text := strings.TrimRight(strings.Join(curLines, "\n"), " \t\n")
		if text != "" {
			blocks = append(blocks, atomicBlock{text: text, isFence: true})
		}
		curLines = curLines[:0]
	}

	for _, line := range lines {
		if ch, n, ok := parseFenceDelimiter(line); ok {
			if !inFence {
				flushText()
				inFence = true
				fenceChar = ch
				fenceLen = n
				curLines = append(curLines, line)
				continue
			}
			if ch == fenceChar && n >= fenceLen && isClosingFenceLine(line, ch, n) {
				curLines = append(curLines, line)
				flushFence()
				inFence = false
				fenceChar = 0
				fenceLen = 0
				continue
			}
		}

		if inFence {
			curLines = append(curLines, line)
			continue
		}

		if strings.TrimSpace(line) == "" {
			flushText()
			continue
		}
		curLines = append(curLines, line)
	}

	if inFence {
		flushFence()
	} else {
		flushText()
	}

	return blocks
}

func parseFenceDelimiter(line string) (byte, int, bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 {
		return 0, 0, false
	}
	if len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	count := 0
	for count < len(trimmed) && trimmed[count] == ch {
		count++
	}
	if count < 3 {
		return 0, 0, false
	}
	// Backtick info strings cannot contain backticks per CommonMark.
	if ch == '`' && strings.ContainsRune(trimmed[count:], '`') {
		return 0, 0, false
	}
	return ch, count, true
}

func isClosingFenceLine(line string, ch byte, minLen int) bool {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) < minLen {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != ch {
			return false
		}
	}
	return true
}

func parseATXHeading(line string) (int, string, bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 {
		return 0, "", false
	}
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level < 1 || level > 6 {
		return 0, "", false
	}
	if level >= len(trimmed) || (trimmed[level] != ' ' && trimmed[level] != '\t') {
		return 0, "", false
	}
	title := strings.TrimSpace(trimmed[level:])
	title = strings.TrimRight(title, "# \t")
	if title == "" {
		return 0, "", false
	}
	return level, title, true
}

func buildHeadingPath(stack [3]string, fallback string) string {
	parts := make([]string, 0, 3)
	for _, p := range stack {
		if t := strings.TrimSpace(p); t != "" {
			parts = append(parts, t)
		}
	}
	if len(parts) == 0 {
		return fallback
	}
	return strings.Join(parts, " > ")
}

func slugifyConcept(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
		if b.Len() >= 64 {
			break
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return "overview"
	}
	return slug
}

func extractCoreAPIs(summaryMD string) []string {
	// Strip fenced code blocks before scanning inline backticks.
	stripped := stripFencedBlocks(summaryMD)
	matches := inlineBacktickRe.FindAllStringSubmatch(stripped, -1)
	if len(matches) == 0 {
		return nil
	}

	seen := make(map[string]struct{}, len(matches))
	apis := make([]string, 0, maxCoreAPIsPerChunk)
	for _, m := range matches {
		if len(apis) >= maxCoreAPIsPerChunk {
			break
		}
		cand := strings.TrimSpace(m[1])
		if !isLikelyAPI(cand) {
			continue
		}
		if _, dup := seen[cand]; dup {
			continue
		}
		seen[cand] = struct{}{}
		apis = append(apis, cand)
	}
	if len(apis) == 0 {
		return nil
	}
	return apis
}

func stripFencedBlocks(md string) string {
	lines := strings.Split(md, "\n")
	var (
		out       []string
		inFence   bool
		fenceChar byte
		fenceLen  int
	)
	for _, line := range lines {
		if ch, n, ok := parseFenceDelimiter(line); ok {
			if !inFence {
				inFence = true
				fenceChar = ch
				fenceLen = n
				continue
			}
			if ch == fenceChar && n >= fenceLen && isClosingFenceLine(line, ch, n) {
				inFence = false
				fenceChar = 0
				fenceLen = 0
				continue
			}
		}
		if !inFence {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func isLikelyAPI(s string) bool {
	if len(s) < 2 || len(s) > 64 {
		return false
	}
	if strings.ContainsAny(s, " \t\n\r") {
		return false
	}
	if !apiIdentRe.MatchString(s) {
		return false
	}
	// Require at least one API-like signal (qualifier, call parens, generic
	// brackets, snake_case, camelCase, or path separator) so plain prose words
	// in backticks are not misclassified unless they look like symbols.
	if strings.ContainsAny(s, ".:()<>_/") {
		return true
	}
	hasUpper := false
	hasLower := false
	for _, r := range s {
		if unicode.IsUpper(r) {
			hasUpper = true
		}
		if unicode.IsLower(r) {
			hasLower = true
		}
	}
	return hasUpper && hasLower
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
