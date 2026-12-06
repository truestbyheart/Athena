package domain

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
)

func TestLanguageExperienceAndProfileValidation(t *testing.T) {
	p := SkillProfile{
		ID: "prof-1",
		LanguageExperience: []LanguageExperience{
			{Language: "Python", YearsUsed: 4.5, Proficiency: "production"},
			{Language: "TypeScript", YearsUsed: 2.0, Proficiency: "working"},
		},
		ExperienceYears:  6,
		ExamDurationMins: 90,
		TargetLanguage:   "Go",
		TargetGoal:       "Build concurrent backend services in Go",
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("expected valid profile with LanguageExperience + ExperienceYears, got %v", err)
	}

	bad := p
	bad.LanguageExperience = []LanguageExperience{{Language: "Rust", YearsUsed: -1}}
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for negative years_used")
	}

	nanProfile := p
	nanProfile.LanguageExperience = []LanguageExperience{{Language: "Rust", YearsUsed: math.NaN()}}
	if err := nanProfile.Validate(); err == nil {
		t.Fatal("expected error for NaN years_used")
	}

	infProfile := p
	infProfile.LanguageExperience = []LanguageExperience{{Language: "Rust", YearsUsed: math.Inf(1)}}
	if err := infProfile.Validate(); err == nil {
		t.Fatal("expected error for +Inf years_used")
	}

	badProf := p
	badProf.LanguageExperience = []LanguageExperience{{Language: "Rust", YearsUsed: 2, Proficiency: "wizard"}}
	if err := badProf.Validate(); err == nil {
		t.Fatal("expected error for invalid proficiency")
	}

	tooManyLangs := p
	tooManyLangs.LanguageExperience = make([]LanguageExperience, MaxLanguageExperienceEntries+1)
	for i := range tooManyLangs.LanguageExperience {
		tooManyLangs.LanguageExperience[i] = LanguageExperience{Language: fmt.Sprintf("Lang%d", i), YearsUsed: 1}
	}
	if err := tooManyLangs.Validate(); err == nil {
		t.Fatalf("expected error when language_experience exceeds %d", MaxLanguageExperienceEntries)
	}

	tooManyStack := p
	tooManyStack.CurrentStack = make([]string, MaxCurrentStackEntries+1)
	for i := range tooManyStack.CurrentStack {
		tooManyStack.CurrentStack[i] = fmt.Sprintf("Tech%d", i)
	}
	if err := tooManyStack.Validate(); err == nil {
		t.Fatalf("expected error when current_stack exceeds %d", MaxCurrentStackEntries)
	}

	if got := NormalizeExamDuration(0); got != DefaultExamDurationMins {
		t.Errorf("NormalizeExamDuration(0) = %d, want %d", got, DefaultExamDurationMins)
	}
	if got := NormalizeExamDuration(180); got != MaxExamDurationMins {
		t.Errorf("NormalizeExamDuration(180) = %d, want %d", got, MaxExamDurationMins)
	}
	if got := NormalizeExamDuration(90); got != 90 {
		t.Errorf("NormalizeExamDuration(90) = %d, want 90", got)
	}
}

func TestExamQuestionTypesAndPublicEnvelope(t *testing.T) {
	exam := DiagnosticExam{
		ID:             "exam-90",
		ProfileID:      "prof-1",
		TargetLanguage: "Go",
		DurationMins:   90,
		Summary:        "90-minute Go assessment across MCQ, coding, and audio responses.",
		Status:         ExamStatusPending,
		Questions: []ExamQuestion{
			{
				ID:               "q-1",
				Category:         ExamCategoryGeneral,
				QuestionType:     QuestionTypeMultipleChoice,
				Concept:          "Error Handling",
				Difficulty:       "intermediate",
				Prompt:           "Which function unwraps wrapped errors in Go?",
				Options:          []string{"errors.Is", "errors.Match", "fmt.Unwrap", "panic.Recover"},
				CorrectChoiceIDs: []string{"opt-1"},
				Rubric:           "SECRET RUBRIC: Option A (errors.Is) is correct.",
			},
			{
				ID:           "q-2",
				Category:     ExamCategoryCoding,
				QuestionType: QuestionTypeCoding,
				Concept:      "Concurrency",
				Difficulty:   "advanced",
				Prompt:       "Implement bounded worker pool with context cancellation.",
				StarterCode:  "func Run(ctx context.Context, jobs []string) error {\n\treturn nil\n}",
				Rubric:       "SECRET RUBRIC: Must bound goroutines and respect ctx.Done().",
			},
			{
				ID:           "q-3",
				Category:     ExamCategoryGeneral,
				QuestionType: QuestionTypeAudio,
				Concept:      "Memory Model",
				Difficulty:   "advanced",
				Prompt:       "Explain verbally why slice append can alias the backing array.",
				Rubric:       "SECRET RUBRIC: Must mention cap vs len and full slice expressions.",
			},
		},
	}

	if err := exam.Validate(); err != nil {
		t.Fatalf("expected valid 3-type exam, got %v", err)
	}

	env := exam.ToPublicEnvelope()
	if env.SchemaVersion != ExamSchemaVersion {
		t.Errorf("SchemaVersion = %q, want %q", env.SchemaVersion, ExamSchemaVersion)
	}
	if env.DurationMins != 90 {
		t.Errorf("DurationMins = %d, want 90", env.DurationMins)
	}
	if env.QuestionCounts[QuestionTypeMultipleChoice] != 1 || env.QuestionCounts[QuestionTypeCoding] != 1 || env.QuestionCounts[QuestionTypeAudio] != 1 {
		t.Errorf("unexpected QuestionCounts: %+v", env.QuestionCounts)
	}
	if len(env.Questions[0].Choices) != 4 || env.Questions[0].Choices[0].Label != "A" {
		t.Errorf("expected 4 synthesized choices starting at A, got %+v", env.Questions[0].Choices)
	}
	if env.Questions[1].RenderHints.EditorLanguage != "go" {
		t.Errorf("expected editor_language=go, got %q", env.Questions[1].RenderHints.EditorLanguage)
	}
	if env.Questions[2].RenderHints.MaxAudioSecs != 180 {
		t.Errorf("expected default max_audio_secs=180, got %d", env.Questions[2].RenderHints.MaxAudioSecs)
	}

	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal public envelope: %v", err)
	}
	if strings.Contains(string(raw), "SECRET RUBRIC") {
		t.Fatalf("public envelope leaked grading rubric: %s", string(raw))
	}
	if strings.Contains(string(raw), "correct_choice_ids") {
		t.Fatalf("public envelope leaked correct_choice_ids: %s", string(raw))
	}
}

func TestExamAnswerEffectiveText(t *testing.T) {
	mcq := ExamAnswer{QuestionID: "q-1", QuestionType: QuestionTypeMultipleChoice, SelectedOptions: []string{"opt-1", "opt-3"}}
	if got := mcq.EffectiveText(); got != "opt-1, opt-3" {
		t.Errorf("MCQ EffectiveText = %q, want %q", got, "opt-1, opt-3")
	}

	code := ExamAnswer{QuestionID: "q-2", QuestionType: QuestionTypeCoding, Code: "return errors.Is(err, target)"}
	if got := code.EffectiveText(); got != "return errors.Is(err, target)" {
		t.Errorf("Coding EffectiveText = %q", got)
	}

	audio := ExamAnswer{QuestionID: "q-3", QuestionType: QuestionTypeAudio, AudioTranscript: "When cap exceeds len, append mutates the shared backing array."}
	if got := audio.EffectiveText(); !strings.Contains(got, "backing array") {
		t.Errorf("Audio EffectiveText = %q", got)
	}
}
