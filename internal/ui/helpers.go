package ui

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"athena/internal/domain"
)

type agyAuthStateKey struct{}

// AgyAuthViewState carries the current Antigravity CLI login status into templ
// components via context.Context so navigation bars, banners, and action buttons
// can reflect whether AI activities are unlocked.
type AgyAuthViewState struct {
	Required  bool
	Connected bool
}

// WithAgyAuthState attaches the current Antigravity login state to ctx.
func WithAgyAuthState(ctx context.Context, required, connected bool) context.Context {
	return context.WithValue(ctx, agyAuthStateKey{}, AgyAuthViewState{
		Required:  required,
		Connected: connected,
	})
}

// AgyAuthStateFromContext reads the Antigravity login state from ctx.
func AgyAuthStateFromContext(ctx context.Context) (AgyAuthViewState, bool) {
	if ctx == nil {
		return AgyAuthViewState{}, false
	}
	st, ok := ctx.Value(agyAuthStateKey{}).(AgyAuthViewState)
	return st, ok
}

// AgyAuthBlocked reports whether AI activities are currently locked because
// Antigravity CLI login is required and not yet active.
func AgyAuthBlocked(ctx context.Context) bool {
	st, ok := AgyAuthStateFromContext(ctx)
	return ok && st.Required && !st.Connected
}

// AgyAuthConnected reports whether Antigravity CLI is currently connected.
func AgyAuthConnected(ctx context.Context) bool {
	st, ok := AgyAuthStateFromContext(ctx)
	return ok && st.Connected
}

func conceptBadgeClass(status domain.ConceptStatus) string {
	switch status {
	case domain.ConceptStatusSkip:
		return "bg-emerald-500/15 text-emerald-300 border-emerald-500/30"
	case domain.ConceptStatusDiff:
		return "bg-amber-500/15 text-amber-300 border-amber-500/30"
	case domain.ConceptStatusLearn:
		return "bg-indigo-500/15 text-indigo-300 border-indigo-500/30"
	default:
		return "bg-slate-800 text-slate-300 border-slate-700"
	}
}

func stepTypeBadgeClass(t domain.StepType) string {
	switch t {
	case domain.StepTypeDiff:
		return "bg-amber-500/15 text-amber-300 border-amber-500/30"
	case domain.StepTypeKata:
		return "bg-cyan-500/15 text-cyan-300 border-cyan-500/30"
	case domain.StepTypeTest:
		return "bg-violet-500/15 text-violet-300 border-violet-500/30"
	case domain.StepTypeCapstone:
		return "bg-indigo-500/15 text-indigo-300 border-indigo-500/30"
	case domain.StepTypeRefresh:
		return "bg-sky-500/15 text-sky-300 border-sky-500/30"
	default:
		return "bg-slate-800 text-slate-300 border-slate-700"
	}
}

func stepStatusBadgeClass(s domain.StepStatus) string {
	switch s {
	case domain.StepCompleted:
		return "bg-emerald-500/15 text-emerald-300 border-emerald-500/30"
	case domain.StepInProgress:
		return "bg-cyan-500/15 text-cyan-300 border-cyan-500/30"
	case domain.StepSkipped:
		return "bg-slate-800 text-slate-400 border-slate-700 line-through"
	default:
		return "bg-slate-800 text-slate-300 border-slate-700"
	}
}

func riskBadgeClass(risk string) string {
	switch strings.ToLower(strings.TrimSpace(risk)) {
	case "high":
		return "bg-rose-500/15 text-rose-300 border-rose-500/30"
	case "medium":
		return "bg-amber-500/15 text-amber-300 border-amber-500/30"
	default:
		return "bg-emerald-500/15 text-emerald-300 border-emerald-500/30"
	}
}

func reorderedStepIDsCSV(steps []domain.LearningStep, i, j int) string {
	if len(steps) == 0 {
		return ""
	}
	ids := make([]string, len(steps))
	for idx, s := range steps {
		ids[idx] = s.ID
	}
	if i >= 0 && i < len(ids) && j >= 0 && j < len(ids) {
		ids[i], ids[j] = ids[j], ids[i]
	}
	return strings.Join(ids, ",")
}

func completedStepCount(steps []domain.LearningStep) int {
	n := 0
	for _, s := range steps {
		if s.Status == domain.StepCompleted {
			n++
		}
	}
	return n
}

func preStandupTotalMins(steps []domain.LearningStep) int {
	total := 0
	for _, s := range steps {
		total += s.DurationMins
	}
	return total
}

// PromptBlock represents either a prose paragraph or a fenced code block parsed
// safely from an AI-generated question prompt, choice, or feedback string.
type PromptBlock struct {
	Kind    string // "text" | "code"
	Lang    string
	Content string
}

// InlineSpan represents a plain text fragment or inline `code` span inside prose.
type InlineSpan struct {
	Code bool
	Text string
}

// parseRichPromptBlocks splits raw text into alternating prose and fenced
// Markdown code blocks (```lang ... ```) without ever emitting unescaped HTML.
func parseRichPromptBlocks(raw string) []PromptBlock {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	var (
		blocks   []PromptBlock
		buf      []string
		inCode   bool
		codeLang string
	)
	flushText := func() {
		joined := strings.TrimSpace(strings.Join(buf, "\n"))
		buf = nil
		if joined != "" {
			blocks = append(blocks, PromptBlock{Kind: "text", Content: joined})
		}
	}
	flushCode := func() {
		joined := strings.TrimRight(strings.Join(buf, "\n"), "\n")
		buf = nil
		if strings.TrimSpace(joined) != "" {
			blocks = append(blocks, PromptBlock{Kind: "code", Lang: sanitizeCodeLang(codeLang), Content: joined})
		}
		codeLang = ""
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if !inCode {
				flushText()
				inCode = true
				codeLang = strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
			} else {
				flushCode()
				inCode = false
			}
			continue
		}
		buf = append(buf, line)
	}
	if inCode {
		flushCode()
	} else {
		flushText()
	}
	return blocks
}

// parseInlineCodeSpans splits prose on backtick-delimited inline code spans.
// Unmatched trailing backticks are preserved literally as plain text.
func parseInlineCodeSpans(raw string) []InlineSpan {
	if raw == "" {
		return nil
	}
	var spans []InlineSpan
	i := 0
	for i < len(raw) {
		openIdx := strings.IndexByte(raw[i:], '`')
		if openIdx < 0 {
			spans = append(spans, InlineSpan{Text: raw[i:]})
			break
		}
		openPos := i + openIdx
		closeIdx := strings.IndexByte(raw[openPos+1:], '`')
		if closeIdx < 0 {
			spans = append(spans, InlineSpan{Text: raw[i:]})
			break
		}
		closePos := openPos + 1 + closeIdx
		if openPos > i {
			spans = append(spans, InlineSpan{Text: raw[i:openPos]})
		}
		codeText := raw[openPos+1 : closePos]
		if codeText != "" {
			spans = append(spans, InlineSpan{Code: true, Text: codeText})
		}
		i = closePos + 1
	}
	return spans
}

func sanitizeCodeLang(lang string) string {
	trimmed := strings.TrimSpace(lang)
	if fields := strings.Fields(trimmed); len(fields) > 0 {
		trimmed = fields[0]
	}
	var b strings.Builder
	for _, r := range strings.ToLower(trimmed) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '+' || r == '#' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if out == "" {
		return "plaintext"
	}
	return out
}

func examHasAudioQuestions(exam domain.DiagnosticExam) bool {
	for _, q := range exam.Questions {
		if q.EffectiveQuestionType() == domain.QuestionTypeAudio {
			return true
		}
	}
	return false
}

// ReportDonutMetrics computes SVG stroke-dasharray / stroke-dashoffset values
// for the Path-to-100% Proficiency Donut (r=44, circumference ≈ 276.46).
type ReportDonutMetrics struct {
	MasteredPct      int
	PartialPct       int
	GapPct           int
	MasteredDash     string
	PartialDash      string
	PartialOffset    string
	GapDash          string
	GapOffset        string
	ChaptersNeeded   int
	EstimatedEstMins int
}

func computeReportDonut(result domain.ExamResult, mastered, partial, missing []domain.ConceptMastery) ReportDonutMetrics {
	const circ = 276.46
	score := result.OverallScore
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	gapPct := 100 - score
	totalConcepts := len(mastered) + len(partial) + len(missing)

	var masteredPct, partialPct int
	if totalConcepts > 0 && score > 0 {
		// Split earned score proportionally between mastered and partial concepts.
		mWeight := len(mastered) * 2
		pWeight := len(partial)
		if mWeight+pWeight > 0 {
			masteredPct = (score * mWeight) / (mWeight + pWeight)
			partialPct = score - masteredPct
		} else if len(missing) > 0 {
			partialPct = score
		} else {
			masteredPct = score
		}
	} else {
		masteredPct = score
	}

	mLen := circ * float64(masteredPct) / 100.0
	pLen := circ * float64(partialPct) / 100.0
	gLen := circ * float64(gapPct) / 100.0

	chapters := len(missing) + len(partial)
	if chapters == 0 && gapPct > 0 {
		chapters = 1
	}

	return ReportDonutMetrics{
		MasteredPct:      masteredPct,
		PartialPct:       partialPct,
		GapPct:           gapPct,
		MasteredDash:     fmt.Sprintf("%.2f %.2f", mLen, circ),
		PartialDash:      fmt.Sprintf("%.2f %.2f", pLen, circ),
		PartialOffset:    fmt.Sprintf("%.2f", -mLen),
		GapDash:          fmt.Sprintf("%.2f %.2f", gLen, circ),
		GapOffset:        fmt.Sprintf("%.2f", -(mLen + pLen)),
		ChaptersNeeded:   chapters,
		EstimatedEstMins: chapters * domain.DefaultChapterStudyMins,
	}
}

func reportConceptScore(cm domain.ConceptMastery) int {
	if cm.Score > 0 {
		if cm.Score > 100 {
			return 100
		}
		return cm.Score
	}
	switch cm.Level {
	case domain.MasteryMastered:
		return 90
	case domain.MasteryPartial:
		return 50
	default:
		return 0
	}
}

// reportAllConceptsOrdered returns all tested concepts ordered from highest to lowest score
// so the Concept Mastery Horizontal Bar Chart clearly separates strengths from gaps.
func reportAllConceptsOrdered(mastered, partial, missing []domain.ConceptMastery) []domain.ConceptMastery {
	out := make([]domain.ConceptMastery, 0, len(mastered)+len(partial)+len(missing))
	out = append(out, mastered...)
	out = append(out, partial...)
	out = append(out, missing...)
	return out
}

// reportGapConceptsOrdered returns missing concepts first, followed by partial concepts,
// matching the prioritized 20-minute chapter roadmap to reach 100% proficiency.
func reportGapConceptsOrdered(partial, missing []domain.ConceptMastery) []domain.ConceptMastery {
	out := make([]domain.ConceptMastery, 0, len(missing)+len(partial))
	out = append(out, missing...)
	out = append(out, partial...)
	return out
}

func reportBarFillClass(level domain.MasteryLevel, score int) string {
	if level == domain.MasteryMastered || score >= 80 {
		return "bg-secondary"
	}
	if level == domain.MasteryPartial || score >= 50 {
		return "bg-tertiary-fixed-dim"
	}
	return "bg-error"
}

func reportBarTextClass(level domain.MasteryLevel, score int) string {
	if level == domain.MasteryMastered || score >= 80 {
		return "text-secondary"
	}
	if level == domain.MasteryPartial || score >= 50 {
		return "text-tertiary"
	}
	return "text-error"
}

func reportPassedQuestionCount(items []domain.QuestionFeedback) int {
	n := 0
	for _, q := range items {
		if q.Passed {
			n++
		}
	}
	return n
}

func formatSecsMMSS(secs int) string {
	if secs < 0 {
		secs = 0
	}
	m := secs / 60
	s := secs % 60
	return fmt.Sprintf("%02d:%02d", m, s)
}

func chapterURL(pathID, stepID, suffix string) string {
	return fmt.Sprintf("/paths/%s/chapters/%s%s", url.PathEscape(pathID), url.PathEscape(stepID), suffix)
}

func chapterSubmitURL(pathID, stepID string) string {
	return fmt.Sprintf("/api/paths/%s/chapters/%s/submit", url.PathEscape(pathID), url.PathEscape(stepID))
}

func chapterCodeFileName(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "go", "golang":
		return "solution.go"
	case "python", "py":
		return "solution.py"
	case "typescript", "ts":
		return "solution.ts"
	case "javascript", "js":
		return "solution.js"
	case "php":
		return "solution.php"
	case "rust", "rs":
		return "solution.rs"
	case "java":
		return "Solution.java"
	case "c++", "cpp":
		return "solution.cpp"
	case "c#", "csharp", "cs":
		return "Solution.cs"
	case "ruby", "rb":
		return "solution.rb"
	default:
		ext := sanitizeCodeLang(lang)
		if ext == "plaintext" {
			return "solution.txt"
		}
		return "solution." + ext
	}
}

func chapterInitialProgressPct(sectionCount int) int {
	if sectionCount <= 0 {
		return 100
	}
	pct := 100 / sectionCount
	if pct < 5 {
		return 5
	}
	return pct
}

func isPresetAgyModel(model string) bool {
	switch strings.TrimSpace(model) {
	case "gemini-4-neon-medium",
		"gemini-4-neon-low",
		"gemini-4-neon-high",
		"gemini-4-carbon-medium",
		"gemini-4-hydrogen-medium",
		"claude-sonnet-5-5-medium",
		"claude-opus-5-5-medium":
		return true
	default:
		return false
	}
}
