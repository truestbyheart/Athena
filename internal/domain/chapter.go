package domain

import (
	"fmt"
	"strings"
)

const (
	// DefaultChapterStudyMins is the target study duration for a focused chapter.
	DefaultChapterStudyMins = 20
	// MaxChapterMCQSecs enforces the 30-second max timer for rapid chapter MCQs.
	MaxChapterMCQSecs = 30
	// DefaultChapterCodingSecs is the baseline adaptive timer for chapter coding tasks.
	DefaultChapterCodingSecs = 300
	// MinChapterCodingSecs is the shortest adaptive timer for a coding question.
	MinChapterCodingSecs = 180
	// MaxChapterCodingSecs is the longest adaptive timer for a coding question.
	MaxChapterCodingSecs = 480
	// ChapterPassThresholdPct is the minimum score required to pass a chapter mastery test.
	ChapterPassThresholdPct = 80
)

// ChapterSection represents one structured knowledge section inside a 20-minute chapter.
type ChapterSection struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	EstimatedMins int    `json:"estimated_mins,omitempty"`
	Body          string `json:"body"`
	SourceLang    string `json:"source_lang,omitempty"`
	SourceCode    string `json:"source_code,omitempty"`
	TargetLang    string `json:"target_lang,omitempty"`
	TargetCode    string `json:"target_code,omitempty"`
	Pitfall       string `json:"pitfall,omitempty"`
}

// ChapterQuestionType identifies whether a chapter mastery test item is a 30s MCQ or adaptive coding task.
type ChapterQuestionType string

const (
	ChapterQuestionMCQ    ChapterQuestionType = "mcq"
	ChapterQuestionCoding ChapterQuestionType = "coding"
)

// ChapterQuestion represents one timed question in a full-screen chapter mastery test.
type ChapterQuestion struct {
	ID            string              `json:"id"`
	Type          ChapterQuestionType `json:"type"`
	Concept       string              `json:"concept"`
	Prompt        string              `json:"prompt"`
	CodeSnippet   string              `json:"code_snippet,omitempty"`
	CodeLang      string              `json:"code_lang,omitempty"`
	Choices       []ExamChoice        `json:"choices,omitempty"`
	CorrectChoice string              `json:"correct_choice,omitempty"`
	StarterCode   string              `json:"starter_code,omitempty"`
	Constraints   []string            `json:"constraints,omitempty"`
	TimeLimitSecs int                 `json:"time_limit_secs"`
	Explanation   string              `json:"explanation,omitempty"`
}

// EffectiveType returns the normalized question type (defaulting to MCQ).
func (q ChapterQuestion) EffectiveType() ChapterQuestionType {
	if strings.EqualFold(strings.TrimSpace(string(q.Type)), string(ChapterQuestionCoding)) {
		return ChapterQuestionCoding
	}
	return ChapterQuestionMCQ
}

// EffectiveChoices returns MCQ choices with backfilled A/B/C/D labels when omitted.
func (q ChapterQuestion) EffectiveChoices() []ExamChoice {
	if len(q.Choices) == 0 {
		return nil
	}
	out := make([]ExamChoice, len(q.Choices))
	for i, ch := range q.Choices {
		if strings.TrimSpace(ch.Label) == "" {
			ch.Label = string(rune('A' + i))
		}
		if strings.TrimSpace(ch.ID) == "" {
			ch.ID = strings.ToLower(ch.Label)
		}
		out[i] = ch
	}
	return out
}

// Validate checks a ChapterSection's required fields.
func (sec ChapterSection) Validate() error {
	if strings.TrimSpace(sec.Title) == "" {
		return fmt.Errorf("study_section title is required")
	}
	if strings.TrimSpace(sec.Body) == "" {
		return fmt.Errorf("study_section %q body is required", sec.Title)
	}
	return nil
}

// Validate checks a ChapterQuestion's required fields and MCQ contract.
func (q ChapterQuestion) Validate() error {
	if strings.TrimSpace(q.Prompt) == "" {
		return fmt.Errorf("mastery_question %q prompt is required", q.ID)
	}
	if q.EffectiveType() == ChapterQuestionMCQ {
		choices := q.EffectiveChoices()
		if len(choices) < 2 {
			return fmt.Errorf("mastery_question %q mcq requires at least 2 choices", q.ID)
		}
		expected := strings.TrimSpace(q.CorrectChoice)
		if expected == "" {
			return fmt.Errorf("mastery_question %q mcq requires correct_choice", q.ID)
		}
		matched := false
		for _, ch := range choices {
			if strings.EqualFold(strings.TrimSpace(ch.Label), expected) ||
				strings.EqualFold(strings.TrimSpace(ch.ID), expected) ||
				strings.EqualFold(strings.TrimSpace(ch.Text), expected) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("mastery_question %q correct_choice %q does not match any choice", q.ID, expected)
		}
	}
	return nil
}

// EffectiveTimeLimitSecs enforces <=30s for MCQ questions and adaptive 180..480s for coding tasks.
func (q ChapterQuestion) EffectiveTimeLimitSecs() int {
	if q.EffectiveType() == ChapterQuestionCoding {
		secs := q.TimeLimitSecs
		if secs <= 0 {
			// Scale adaptively based on constraint count / prompt length.
			secs = DefaultChapterCodingSecs
			if len(q.Constraints) >= 3 || len(q.Prompt) > 260 {
				secs = 420
			} else if len(q.Constraints) <= 1 && len(q.Prompt) < 140 {
				secs = 240
			}
		}
		if secs < MinChapterCodingSecs {
			return MinChapterCodingSecs
		}
		if secs > MaxChapterCodingSecs {
			return MaxChapterCodingSecs
		}
		return secs
	}
	if q.TimeLimitSecs <= 0 || q.TimeLimitSecs > MaxChapterMCQSecs {
		return MaxChapterMCQSecs
	}
	return q.TimeLimitSecs
}

// ChapterTestAnswer holds one learner answer from the timed chapter mastery test.
type ChapterTestAnswer struct {
	QuestionID string `json:"question_id"`
	Choice     string `json:"choice,omitempty"`
	Code       string `json:"code,omitempty"`
	TimedOut   bool   `json:"timed_out,omitempty"`
}

// ChapterQuestionResult captures per-question grading feedback for a chapter test.
type ChapterQuestionResult struct {
	QuestionID  string              `json:"question_id"`
	Type        ChapterQuestionType `json:"type"`
	Concept     string              `json:"concept"`
	Passed      bool                `json:"passed"`
	TimedOut    bool                `json:"timed_out,omitempty"`
	Score       int                 `json:"score"`
	Feedback    string              `json:"feedback"`
	Explanation string              `json:"explanation,omitempty"`
}

// ChapterTestResult summarizes the outcome of a full-screen timed chapter mastery test.
type ChapterTestResult struct {
	PathID      string                  `json:"path_id"`
	StepID      string                  `json:"step_id"`
	ChapterNum  int                     `json:"chapter_num"`
	Title       string                  `json:"title"`
	Score       int                     `json:"score"`
	Passed      bool                    `json:"passed"`
	PassedCount int                     `json:"passed_count"`
	TotalCount  int                     `json:"total_count"`
	NextStepID  string                  `json:"next_step_id,omitempty"`
	Items       []ChapterQuestionResult `json:"items"`
}

// IsStepIndexUnlocked reports whether the lesson at idx in lp.Steps is unlocked.
// Strict sequential gating applies: step 0 is always unlocked, and step idx > 0
// is unlocked only when every preceding step (0..idx-1) has Status == StepCompleted.
// When locked, the second return value is the earliest incomplete blocking step.
func (lp LearningPath) IsStepIndexUnlocked(idx int) (bool, *LearningStep) {
	if idx < 0 || idx >= len(lp.Steps) {
		return false, nil
	}
	for i := 0; i < idx; i++ {
		if lp.Steps[i].Status != StepCompleted {
			blocker := lp.Steps[i]
			return false, &blocker
		}
	}
	return true, nil
}

// IsStepUnlocked reports whether the lesson with stepID is unlocked in lp.
// If stepID is not found or a prior lesson is incomplete, it returns false and
// (when locked) the earliest incomplete blocking step.
func (lp LearningPath) IsStepUnlocked(stepID string) (bool, *LearningStep) {
	for idx, s := range lp.Steps {
		if s.ID == stepID {
			return lp.IsStepIndexUnlocked(idx)
		}
	}
	return false, nil
}

// FirstIncompleteStepIndex returns the index of the earliest step whose status
// is not StepCompleted, or -1 if every step in the path is completed.
func (lp LearningPath) FirstIncompleteStepIndex() int {
	for i, s := range lp.Steps {
		if s.Status != StepCompleted {
			return i
		}
	}
	return -1
}

// IsAllStepsCompleted reports whether the learning path has at least one step
// and every step has Status == StepCompleted.
func (lp LearningPath) IsAllStepsCompleted() bool {
	return len(lp.Steps) > 0 && lp.FirstIncompleteStepIndex() == -1
}

// EffectiveStudyMins returns the study budget in minutes (defaults to 20 minutes).
func (s LearningStep) EffectiveStudyMins() int {
	if s.DurationMins <= 0 {
		return DefaultChapterStudyMins
	}
	return s.DurationMins
}

// EffectiveStudySections returns the chapter's study sections, synthesizing structured
// fallback sections from MentalModelNote/KataPrompt/FeynmanQuestion for legacy steps.
func (s LearningStep) EffectiveStudySections(targetLang string) []ChapterSection {
	if len(s.StudySections) > 0 {
		out := make([]ChapterSection, len(s.StudySections))
		for i, sec := range s.StudySections {
			if strings.TrimSpace(sec.ID) == "" {
				sec.ID = fmt.Sprintf("sec-%d", i+1)
			}
			if sec.EstimatedMins <= 0 {
				sec.EstimatedMins = 5
			}
			if sec.TargetLang == "" && targetLang != "" {
				sec.TargetLang = targetLang
			}
			out[i] = sec
		}
		return out
	}

	lang := strings.TrimSpace(targetLang)
	if lang == "" {
		lang = "Target Stack"
	}

	sections := []ChapterSection{
		{
			ID:            "sec-1",
			Title:         "Mental-Model Delta",
			EstimatedMins: 7,
			Body:          strings.TrimSpace(s.MentalModelNote),
			TargetLang:    lang,
			Pitfall:       "Avoid translating syntax line-by-line from your previous stack; focus on the runtime semantics and idiomatic guarantees highlighted above.",
		},
		{
			ID:            "sec-2",
			Title:         "Applied Pattern & Implementation Brief",
			EstimatedMins: 8,
			Body:          strings.TrimSpace(s.KataPrompt),
			TargetLang:    lang,
		},
		{
			ID:            "sec-3",
			Title:         "Core Mechanism Checkpoint",
			EstimatedMins: 5,
			Body:          fmt.Sprintf("Before starting the timed mastery test, make sure you can clearly answer this mechanism check in two sentences:\n\n%s", strings.TrimSpace(s.FeynmanQuestion)),
			TargetLang:    lang,
		},
	}
	return sections
}

// EffectiveMasteryQuestions returns the chapter's timed mastery test questions,
// guaranteeing 30s max for MCQs, adaptive timers for coding tasks, and unique IDs.
func (s LearningStep) EffectiveMasteryQuestions(targetLang string) []ChapterQuestion {
	if len(s.MasteryQuestions) > 0 {
		out := make([]ChapterQuestion, len(s.MasteryQuestions))
		seen := make(map[string]int, len(s.MasteryQuestions))
		for i, q := range s.MasteryQuestions {
			qid := strings.TrimSpace(q.ID)
			if qid == "" {
				qid = fmt.Sprintf("%s-q%d", s.ID, i+1)
			}
			if seen[qid] > 0 {
				qid = fmt.Sprintf("%s-%d", qid, i+1)
			}
			seen[qid]++
			q.ID = qid
			q.Type = q.EffectiveType()
			q.TimeLimitSecs = q.EffectiveTimeLimitSecs()
			if q.Type == ChapterQuestionMCQ {
				q.Choices = q.EffectiveChoices()
			}
			if q.CodeLang == "" && targetLang != "" {
				q.CodeLang = strings.ToLower(strings.TrimSpace(targetLang))
			}
			out[i] = q
		}
		return out
	}

	lang := strings.TrimSpace(targetLang)
	if lang == "" {
		lang = "Go"
	}

	return []ChapterQuestion{
		{
			ID:      fmt.Sprintf("%s-q1", s.ID),
			Type:    ChapterQuestionMCQ,
			Concept: s.Title,
			Prompt:  fmt.Sprintf("Rapid Check (30s): Which approach best reflects the idiomatic %s mental model for %s?", lang, s.Title),
			Choices: []ExamChoice{
				{ID: "a", Label: "A", Text: fmt.Sprintf("Apply the %s runtime pattern directly instead of mirroring legacy stack habits", lang)},
				{ID: "b", Label: "B", Text: "Defer error handling and resource cleanup to global runtime hooks"},
				{ID: "c", Label: "C", Text: "Use shared mutable global state across concurrent workers without synchronization"},
				{ID: "d", Label: "D", Text: "Skip type/contract verification until production deployment"},
			},
			CorrectChoice: "A",
			TimeLimitSecs: MaxChapterMCQSecs,
			Explanation:   strings.TrimSpace(s.MentalModelNote),
		},
		{
			ID:       fmt.Sprintf("%s-q2", s.ID),
			Type:     ChapterQuestionCoding,
			Concept:  s.Title,
			Prompt:   strings.TrimSpace(s.KataPrompt),
			CodeLang: strings.ToLower(lang),
			Constraints: []string{
				"Write clean, idiomatic solution code matching the chapter mental model",
				"Handle edge cases and resource cleanup cleanly",
			},
			TimeLimitSecs: DefaultChapterCodingSecs,
			Explanation:   strings.TrimSpace(s.FeynmanQuestion),
		},
	}
}
