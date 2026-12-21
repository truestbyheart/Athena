package domain

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// ConceptStatus classifies a concept during gap analysis.
type ConceptStatus string

const (
	ConceptStatusSkip  ConceptStatus = "skip"
	ConceptStatusDiff  ConceptStatus = "diff"
	ConceptStatusLearn ConceptStatus = "learn"
)

// StepType classifies an atomic learning step.
type StepType string

const (
	StepTypeDiff     StepType = "diff"
	StepTypeKata     StepType = "kata"
	StepTypeTest     StepType = "test"
	StepTypeCapstone StepType = "capstone"
	StepTypeRefresh  StepType = "refresh"
)

// StepStatus tracks progress on a learning step.
type StepStatus string

const (
	StepPending    StepStatus = "pending"
	StepInProgress StepStatus = "in_progress"
	StepCompleted  StepStatus = "completed"
	StepSkipped    StepStatus = "skipped"
)

// User represents an authenticated Athena developer account (via Google OAuth
// or local demo sign-in).
type User struct {
	ID           string    `json:"id"`
	GoogleSub    string    `json:"google_sub,omitempty"`
	Name         string    `json:"name"`
	Email        string    `json:"email"`
	AvatarURL    string    `json:"avatar_url,omitempty"`
	GeminiAccess bool      `json:"gemini_access,omitempty"`
	CreatedAt    time.Time `json:"created_at,omitempty"`
	UpdatedAt    time.Time `json:"updated_at,omitempty"`
}

// Validate checks required User fields.
func (u User) Validate() error {
	if strings.TrimSpace(u.ID) == "" {
		return errors.New("user id is required")
	}
	if strings.TrimSpace(u.Name) == "" {
		return errors.New("user name is required")
	}
	if strings.TrimSpace(u.Email) == "" {
		return errors.New("user email is required")
	}
	return nil
}

const (
	// DefaultExamDurationMins is used when ExamDurationMins is unset.
	DefaultExamDurationMins = 60
	// MinExamDurationMins is the shortest configurable diagnostic exam.
	MinExamDurationMins = 15
	// MaxExamDurationMins is the longest configurable diagnostic exam (90 min).
	MaxExamDurationMins = 90
	// MaxLanguageExperienceEntries bounds LanguageExperience entries on a SkillProfile.
	MaxLanguageExperienceEntries = 25
	// MaxCurrentStackEntries bounds CurrentStack entries on a SkillProfile.
	MaxCurrentStackEntries = 50
)

// NormalizeExamDuration bounds an exam duration to [15, 90] minutes.
func NormalizeExamDuration(mins int) int {
	if mins <= 0 {
		return DefaultExamDurationMins
	}
	if mins < MinExamDurationMins {
		return MinExamDurationMins
	}
	if mins > MaxExamDurationMins {
		return MaxExamDurationMins
	}
	return mins
}

// LanguageExperience records a programming language a developer has used and
// how long they have used it.
type LanguageExperience struct {
	Language    string  `json:"language"`
	YearsUsed   float64 `json:"years_used"`
	Proficiency string  `json:"proficiency,omitempty"` // foundational | working | production | expert
}

// Validate checks LanguageExperience fields.
func (le LanguageExperience) Validate() error {
	if strings.TrimSpace(le.Language) == "" {
		return errors.New("language_experience language is required")
	}
	if math.IsNaN(le.YearsUsed) || math.IsInf(le.YearsUsed, 0) {
		return fmt.Errorf("language_experience %q years_used must be a finite number", le.Language)
	}
	if le.YearsUsed < 0 || le.YearsUsed > 60 {
		return fmt.Errorf("language_experience %q years_used must be 0..60, got %.1f", le.Language, le.YearsUsed)
	}
	switch strings.ToLower(strings.TrimSpace(le.Proficiency)) {
	case "", "foundational", "working", "production", "expert":
	default:
		return fmt.Errorf("language_experience %q has invalid proficiency %q (must be foundational, working, production, or expert)", le.Language, le.Proficiency)
	}
	return nil
}

// SkillProfile captures a developer's identity, background, starting skills,
// per-language duration, experience in years, and target language/goal.
type SkillProfile struct {
	ID                 string               `json:"id"`
	UserID             string               `json:"user_id,omitempty"`
	Name               string               `json:"name,omitempty"`
	Email              string               `json:"email,omitempty"`
	FocusField         string               `json:"focus_field,omitempty"`
	Industry           string               `json:"industry,omitempty"`
	TargetLanguage     string               `json:"target_language,omitempty"`
	CurrentStack       []string             `json:"current_stack"`
	LanguageExperience []LanguageExperience `json:"language_experience,omitempty"`
	SkillLevels        map[string]string    `json:"skill_levels,omitempty"`
	Experience         string               `json:"experience"`
	ExperienceYears    int                  `json:"experience_years,omitempty"`
	ExamDurationMins   int                  `json:"exam_duration_mins,omitempty"`
	TargetGoal         string               `json:"target_goal"`
	TargetDocs         string               `json:"target_docs,omitempty"`
	CreatedAt          time.Time            `json:"created_at,omitempty"`
	UpdatedAt          time.Time            `json:"updated_at,omitempty"`
}

// Validate checks required SkillProfile fields.
func (p SkillProfile) Validate() error {
	if len(p.CurrentStack) == 0 && len(p.LanguageExperience) == 0 {
		return errors.New("current_stack or language_experience must contain at least one skill")
	}
	if len(p.CurrentStack) > MaxCurrentStackEntries {
		return fmt.Errorf("current_stack exceeds maximum of %d entries, got %d", MaxCurrentStackEntries, len(p.CurrentStack))
	}
	if len(p.LanguageExperience) > MaxLanguageExperienceEntries {
		return fmt.Errorf("language_experience exceeds maximum of %d entries, got %d", MaxLanguageExperienceEntries, len(p.LanguageExperience))
	}
	for i, le := range p.LanguageExperience {
		if err := le.Validate(); err != nil {
			return fmt.Errorf("language_experience[%d]: %w", i, err)
		}
	}
	if p.ExperienceYears < 0 || p.ExperienceYears > 60 {
		return fmt.Errorf("experience_years must be 0..60, got %d", p.ExperienceYears)
	}
	if strings.TrimSpace(p.Experience) == "" && p.ExperienceYears <= 0 {
		return errors.New("experience or experience_years is required")
	}
	if strings.TrimSpace(p.TargetGoal) == "" {
		return errors.New("target_goal is required")
	}
	return nil
}

// ConceptDiff represents one concept evaluated during gap analysis.
type ConceptDiff struct {
	Concept       string        `json:"concept"`
	Status        ConceptStatus `json:"status"`
	MappedFrom    string        `json:"mapped_from,omitempty"`
	Reason        string        `json:"reason"`
	EstimatedMins int           `json:"estimated_mins"`
	Manual        bool          `json:"manual,omitempty"`
}

// Validate checks required ConceptDiff fields and allowed status values.
func (c ConceptDiff) Validate() error {
	if strings.TrimSpace(c.Concept) == "" {
		return errors.New("concept is required")
	}
	switch c.Status {
	case ConceptStatusSkip, ConceptStatusDiff, ConceptStatusLearn:
	default:
		return fmt.Errorf("invalid concept status %q (must be skip, diff, or learn)", c.Status)
	}
	if strings.TrimSpace(c.Reason) == "" {
		return fmt.Errorf("reason is required for concept %q", c.Concept)
	}
	if c.EstimatedMins < 0 {
		return fmt.Errorf("estimated_mins must be non-negative for concept %q", c.Concept)
	}
	return nil
}

// GapAnalysis matches the structured output contract for 01_gaps.json.
type GapAnalysis struct {
	SkippedCount int           `json:"skipped_count"`
	DiffCount    int           `json:"diff_count"`
	LearnCount   int           `json:"learn_count"`
	Items        []ConceptDiff `json:"items"`
}

// Validate verifies all items in a GapAnalysis.
func (g GapAnalysis) Validate() error {
	if len(g.Items) == 0 {
		return errors.New("gap analysis must contain at least one item")
	}
	for i, item := range g.Items {
		if err := item.Validate(); err != nil {
			return fmt.Errorf("items[%d]: %w", i, err)
		}
	}
	return nil
}

// RecalculateCounts synchronizes SkippedCount, DiffCount, and LearnCount with Items.
func (g *GapAnalysis) RecalculateCounts() {
	var skipped, diff, learn int
	for _, item := range g.Items {
		switch item.Status {
		case ConceptStatusSkip:
			skipped++
		case ConceptStatusDiff:
			diff++
		case ConceptStatusLearn:
			learn++
		}
	}
	g.SkippedCount = skipped
	g.DiffCount = diff
	g.LearnCount = learn
}

// AddSkill appends or updates a skill item in the gap analysis (case-insensitive)
// and recalculates summary counts.
func (g *GapAnalysis) AddSkill(item ConceptDiff) error {
	if err := item.Validate(); err != nil {
		return fmt.Errorf("add skill: %w", err)
	}
	needle := strings.ToLower(strings.TrimSpace(item.Concept))
	for i := range g.Items {
		if strings.ToLower(strings.TrimSpace(g.Items[i].Concept)) == needle {
			g.Items[i] = item
			g.RecalculateCounts()
			return nil
		}
	}
	g.Items = append(g.Items, item)
	g.RecalculateCounts()
	return nil
}

// RemoveSkill deletes a skill from the gap analysis by concept name (case-insensitive)
// and recalculates summary counts.
func (g *GapAnalysis) RemoveSkill(concept string) bool {
	needle := strings.ToLower(strings.TrimSpace(concept))
	for i := range g.Items {
		if strings.ToLower(strings.TrimSpace(g.Items[i].Concept)) == needle {
			g.Items = append(g.Items[:i], g.Items[i+1:]...)
			g.RecalculateCounts()
			return true
		}
	}
	return false
}

// LearningStep represents an atomic <=25-minute micro-sprint chapter.
type LearningStep struct {
	ID               string            `json:"id"`
	Order            int               `json:"order"`
	Title            string            `json:"title"`
	DurationMins     int               `json:"duration_mins"`
	Type             StepType          `json:"type"`
	Prerequisites    []string          `json:"prerequisites"`
	MentalModelNote  string            `json:"mental_model_note"`
	KataPrompt       string            `json:"kata_prompt"`
	FeynmanQuestion  string            `json:"feynman_question"`
	Status           StepStatus        `json:"status"`
	StudySections    []ChapterSection  `json:"study_sections,omitempty"`
	MasteryQuestions []ChapterQuestion `json:"mastery_questions,omitempty"`
}

// Validate verifies required LearningStep fields and constraints.
func (s LearningStep) Validate() error {
	if strings.TrimSpace(s.ID) == "" {
		return errors.New("step id is required")
	}
	if s.Order < 1 {
		return fmt.Errorf("step %q order must be >= 1", s.ID)
	}
	if strings.TrimSpace(s.Title) == "" {
		return fmt.Errorf("step %q title is required", s.ID)
	}
	if s.DurationMins < 1 || s.DurationMins > 25 {
		return fmt.Errorf("step %q duration_mins must be between 1 and 25, got %d", s.ID, s.DurationMins)
	}
	switch s.Type {
	case StepTypeDiff, StepTypeKata, StepTypeTest, StepTypeCapstone, StepTypeRefresh:
	default:
		return fmt.Errorf("step %q has invalid type %q", s.ID, s.Type)
	}
	if strings.TrimSpace(s.KataPrompt) == "" {
		return fmt.Errorf("step %q kata_prompt is required", s.ID)
	}
	if strings.TrimSpace(s.FeynmanQuestion) == "" {
		return fmt.Errorf("step %q feynman_question is required", s.ID)
	}
	switch s.Status {
	case StepPending, StepInProgress, StepCompleted, StepSkipped:
	default:
		return fmt.Errorf("step %q has invalid status %q", s.ID, s.Status)
	}
	for i, sec := range s.StudySections {
		if err := sec.Validate(); err != nil {
			return fmt.Errorf("step %q study_sections[%d]: %w", s.ID, i, err)
		}
	}
	seenQ := make(map[string]struct{}, len(s.MasteryQuestions))
	for i, q := range s.MasteryQuestions {
		if err := q.Validate(); err != nil {
			return fmt.Errorf("step %q mastery_questions[%d]: %w", s.ID, i, err)
		}
		if qid := strings.TrimSpace(q.ID); qid != "" {
			if _, dup := seenQ[qid]; dup {
				return fmt.Errorf("step %q duplicate mastery_question id %q", s.ID, qid)
			}
			seenQ[qid] = struct{}{}
		}
	}
	return nil
}

// LearningPath matches the structured output contract for 02_learning_path.json.
type LearningPath struct {
	ID              string         `json:"id"`
	ProfileID       string         `json:"profile_id,omitempty"`
	CapstoneProject string         `json:"capstone_project"`
	TotalMins       int            `json:"total_mins"`
	Steps           []LearningStep `json:"steps"`
	CreatedAt       time.Time      `json:"created_at,omitempty"`
	UpdatedAt       time.Time      `json:"updated_at,omitempty"`
}

// Validate checks required LearningPath fields, validates every step, and
// ensures prerequisites reference valid, non-self step IDs.
func (lp LearningPath) Validate() error {
	if strings.TrimSpace(lp.CapstoneProject) == "" {
		return errors.New("capstone_project is required")
	}
	if len(lp.Steps) == 0 {
		return errors.New("learning path must contain at least one step")
	}
	seenIDs := make(map[string]struct{}, len(lp.Steps))
	for i, step := range lp.Steps {
		if err := step.Validate(); err != nil {
			return fmt.Errorf("steps[%d]: %w", i, err)
		}
		if _, dup := seenIDs[step.ID]; dup {
			return fmt.Errorf("duplicate step id %q", step.ID)
		}
		seenIDs[step.ID] = struct{}{}
	}
	for _, step := range lp.Steps {
		for _, prereq := range step.Prerequisites {
			prereq = strings.TrimSpace(prereq)
			if prereq == "" {
				continue
			}
			if prereq == step.ID {
				return fmt.Errorf("step %q cannot list itself as a prerequisite", step.ID)
			}
			if _, exists := seenIDs[prereq]; !exists {
				return fmt.Errorf("step %q references unknown prerequisite %q", step.ID, prereq)
			}
		}
	}
	return nil
}

// ValidatePrerequisiteOrder verifies that every prerequisite of a step appears
// earlier in the persisted step order (sorted by Order ASC, ID ASC to match
// SQLite reload order), rejecting forward references and cycles.
func (lp LearningPath) ValidatePrerequisiteOrder() error {
	if err := lp.Validate(); err != nil {
		return err
	}
	ordered := make([]LearningStep, len(lp.Steps))
	copy(ordered, lp.Steps)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Order != ordered[j].Order {
			return ordered[i].Order < ordered[j].Order
		}
		return ordered[i].ID < ordered[j].ID
	})

	indexByID := make(map[string]int, len(ordered))
	for i, step := range ordered {
		indexByID[step.ID] = i
	}
	for i, step := range ordered {
		for _, prereq := range step.Prerequisites {
			prereq = strings.TrimSpace(prereq)
			if prereq == "" {
				continue
			}
			prereqIdx, ok := indexByID[prereq]
			if !ok {
				return fmt.Errorf("step %q references unknown prerequisite %q", step.ID, prereq)
			}
			if prereqIdx >= i {
				return fmt.Errorf("step %q prerequisite %q must appear earlier in the learning path", step.ID, prereq)
			}
		}
	}
	return nil
}

// MissingLearnConcepts returns the concepts marked ConceptStatusLearn in gaps
// that are not covered by any non-skipped step in lp.
func (lp LearningPath) MissingLearnConcepts(gaps GapAnalysis) []string {
	var missing []string
	for _, item := range gaps.Items {
		if item.Status != ConceptStatusLearn {
			continue
		}
		if !conceptCoveredBySteps(item.Concept, lp.Steps) {
			missing = append(missing, item.Concept)
		}
	}
	return missing
}

// MissingActiveGapConcepts returns concepts marked Learn or Diff in gaps that
// are not covered by any non-skipped step in lp.
func (lp LearningPath) MissingActiveGapConcepts(gaps GapAnalysis) []string {
	var missing []string
	for _, item := range gaps.Items {
		if item.Status != ConceptStatusLearn && item.Status != ConceptStatusDiff {
			continue
		}
		if !conceptCoveredBySteps(item.Concept, lp.Steps) {
			missing = append(missing, item.Concept)
		}
	}
	return missing
}

// ValidateGapCoverage verifies that every skill marked ConceptStatusLearn in
// gaps is represented in at least one non-skipped step of the learning path.
func (lp LearningPath) ValidateGapCoverage(gaps GapAnalysis) error {
	missing := lp.MissingLearnConcepts(gaps)
	if len(missing) > 0 {
		return fmt.Errorf("learning path is missing required learn concepts: %s", strings.Join(missing, ", "))
	}
	return nil
}

func conceptCoveredBySteps(concept string, steps []LearningStep) bool {
	needle := strings.ToLower(strings.TrimSpace(concept))
	if needle == "" {
		return true
	}
	tokens := significantConceptTokens(needle)
	for _, step := range steps {
		if step.Status == StepSkipped {
			continue
		}
		haystack := strings.ToLower(strings.Join([]string{
			step.ID,
			step.Title,
			step.MentalModelNote,
			step.KataPrompt,
			step.FeynmanQuestion,
		}, " "))
		if containsWholeTerm(haystack, needle) {
			return true
		}
		if len(tokens) > 0 && allTokensPresent(haystack, tokens) {
			return true
		}
	}
	return false
}

func significantConceptTokens(normalized string) []string {
	raw := strings.FieldsFunc(normalized, func(r rune) bool {
		return !isAlphaNum(r)
	})
	out := make([]string, 0, len(raw))
	for _, tok := range raw {
		if len(tok) >= 2 {
			out = append(out, tok)
		}
	}
	return out
}

func allTokensPresent(haystack string, tokens []string) bool {
	for _, tok := range tokens {
		if !containsWholeTerm(haystack, tok) {
			return false
		}
	}
	return true
}

func containsWholeTerm(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	offset := 0
	for {
		idx := strings.Index(haystack[offset:], needle)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(needle)
		leftOK := start == 0 || !isAlphaNum(rune(haystack[start-1]))
		rightOK := end == len(haystack) || !isAlphaNum(rune(haystack[end]))
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func isAlphaNum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
}

// RecalculateTotalMins updates TotalMins from the sum of non-skipped steps.
func (lp *LearningPath) RecalculateTotalMins() {
	total := 0
	for _, step := range lp.Steps {
		if step.Status != StepSkipped {
			total += step.DurationMins
		}
	}
	lp.TotalMins = total
}

// FrictionLog records a learner blocker and Athena's targeted unblock hint.
type FrictionLog struct {
	ID        string    `json:"id"`
	PathID    string    `json:"path_id"`
	StepID    string    `json:"step_id"`
	Blocker   string    `json:"blocker"`
	Hint      string    `json:"hint,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// ReorderViolation identifies a step whose prerequisite is bypassed in a proposed order.
type ReorderViolation struct {
	StepID         string   `json:"step_id"`
	StepTitle      string   `json:"step_title,omitempty"`
	MissingPrereqs []string `json:"missing_prereqs"`
}

// CheckReorderPrerequisites deterministically checks whether proposedOrder
// violates any step prerequisite in lp (either a prerequisite scheduled later
// in proposedOrder or an uncompleted prerequisite omitted from proposedOrder).
func (lp LearningPath) CheckReorderPrerequisites(proposedOrder []string) []ReorderViolation {
	stepByID := make(map[string]LearningStep, len(lp.Steps))
	for _, s := range lp.Steps {
		stepByID[s.ID] = s
	}

	pos := make(map[string]int, len(proposedOrder))
	for idx, id := range proposedOrder {
		if _, exists := pos[id]; !exists {
			pos[id] = idx
		}
	}

	var violations []ReorderViolation
	for idx, stepID := range proposedOrder {
		step, ok := stepByID[stepID]
		if !ok || step.Status == StepCompleted {
			continue
		}
		var missing []string
		seen := make(map[string]struct{})
		for _, prereqID := range step.Prerequisites {
			prereqID = strings.TrimSpace(prereqID)
			if prereqID == "" {
				continue
			}
			prereqPos, inOrder := pos[prereqID]
			prereqStep, prereqExists := stepByID[prereqID]
			if prereqExists && prereqStep.Status == StepCompleted {
				continue
			}

			violated := false
			if inOrder && prereqPos > idx {
				violated = true
			} else if !inOrder {
				violated = true
			}
			if violated {
				if _, dup := seen[prereqID]; !dup {
					seen[prereqID] = struct{}{}
					missing = append(missing, prereqID)
				}
			}
		}
		if len(missing) > 0 {
			violations = append(violations, ReorderViolation{
				StepID:         step.ID,
				StepTitle:      step.Title,
				MissingPrereqs: missing,
			})
		}
	}
	return violations
}

// MentorDebateResult represents Athena's response when a learner proposes reordering steps.
type MentorDebateResult struct {
	Approved        bool     `json:"approved"`
	RiskLevel       string   `json:"risk_level"` // low | medium | high
	ViolatingStepID string   `json:"violating_step_id,omitempty"`
	Argument        string   `json:"argument"`
	Compromise      string   `json:"compromise,omitempty"`
	MissingPrereqs  []string `json:"missing_prereqs,omitempty"`
}

// ValidateForPath checks that MentorDebateResult has valid fields and that any
// named violating step or missing prerequisites match real steps in lp.
func (m MentorDebateResult) ValidateForPath(lp LearningPath) error {
	risk := strings.ToLower(strings.TrimSpace(m.RiskLevel))
	switch risk {
	case "low", "medium", "high":
	default:
		return fmt.Errorf("invalid risk_level %q", m.RiskLevel)
	}
	if strings.TrimSpace(m.Argument) == "" {
		return errors.New("mentor debate argument is required")
	}

	stepIDs := make(map[string]struct{}, len(lp.Steps))
	for _, s := range lp.Steps {
		stepIDs[s.ID] = struct{}{}
	}

	violating := strings.TrimSpace(m.ViolatingStepID)
	if m.Approved {
		if violating != "" || len(m.MissingPrereqs) > 0 {
			return errors.New("approved mentor debate must not list violating_step_id or missing_prereqs")
		}
		return nil
	}

	if violating == "" {
		return errors.New("violating_step_id is required when reorder is refused")
	}
	if _, ok := stepIDs[violating]; !ok {
		return fmt.Errorf("violating_step_id %q does not match any step in the learning path", violating)
	}
	if len(m.MissingPrereqs) == 0 {
		return errors.New("missing_prereqs is required when reorder is refused")
	}
	for _, prereqID := range m.MissingPrereqs {
		pid := strings.TrimSpace(prereqID)
		if pid == "" {
			return errors.New("missing_prereqs contains an empty step id")
		}
		if _, ok := stepIDs[pid]; !ok {
			return fmt.Errorf("missing_prereqs entry %q does not match any step in the learning path", pid)
		}
	}
	if strings.TrimSpace(m.Compromise) == "" {
		return errors.New("compromise is required when reorder is refused")
	}
	return nil
}

// ValidateForViolations extends ValidateForPath by ensuring a refusal cites
// an actual violating step and actual missing prerequisite(s) from violations.
func (m MentorDebateResult) ValidateForViolations(lp LearningPath, violations []ReorderViolation) error {
	if err := m.ValidateForPath(lp); err != nil {
		return err
	}
	if len(violations) == 0 || m.Approved {
		return nil
	}
	validSteps := make(map[string]map[string]struct{}, len(violations))
	for _, v := range violations {
		mp := make(map[string]struct{}, len(v.MissingPrereqs))
		for _, pid := range v.MissingPrereqs {
			mp[pid] = struct{}{}
		}
		validSteps[v.StepID] = mp
	}
	violating := strings.TrimSpace(m.ViolatingStepID)
	expectedPrereqs, ok := validSteps[violating]
	if !ok {
		return fmt.Errorf("violating_step_id %q is not among the actual prerequisite violations", violating)
	}
	matchedAny := false
	for _, pid := range m.MissingPrereqs {
		if _, match := expectedPrereqs[strings.TrimSpace(pid)]; match {
			matchedAny = true
			break
		}
	}
	if !matchedAny {
		return fmt.Errorf("missing_prereqs %v does not match actual broken prerequisites for %q", m.MissingPrereqs, violating)
	}
	return nil
}

// SkillTestResult represents grading output for a kata or 2-sentence Feynman check.
type SkillTestResult struct {
	Passed   bool   `json:"passed"`
	Feedback string `json:"feedback"`
	Hint     string `json:"hint,omitempty"`
}

// Validate checks that SkillTestResult contains substantive feedback and, when
// failed, a distinct non-empty hint.
func (s SkillTestResult) Validate() error {
	fb := strings.TrimSpace(s.Feedback)
	if fb == "" {
		return errors.New("skill test feedback is required")
	}
	if len(fb) < 10 {
		return fmt.Errorf("skill test feedback is too brief (%d chars, minimum 10)", len(fb))
	}
	if !s.Passed {
		hint := strings.TrimSpace(s.Hint)
		if hint == "" {
			return errors.New("skill test hint is required when passed is false")
		}
		if strings.EqualFold(hint, fb) {
			return errors.New("skill test hint must be distinct from feedback")
		}
	}
	return nil
}

// AgentEventType categorizes SSE events broadcast from the agent runtime.
type AgentEventType string

const (
	EventThought  AgentEventType = "thought"
	EventArtifact AgentEventType = "artifact"
	EventError    AgentEventType = "error"
	EventDone     AgentEventType = "done"
)

// AgentEvent is fanned out by the SSE broker to connected HTMX clients.
type AgentEvent struct {
	JobID        string         `json:"job_id"`
	Type         AgentEventType `json:"type"`
	ArtifactName string         `json:"artifact_name,omitempty"`
	Payload      string         `json:"payload"`
	Timestamp    time.Time      `json:"timestamp"`
}
