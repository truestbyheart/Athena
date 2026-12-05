package domain

import "testing"

func TestUserValidate(t *testing.T) {
	u := User{ID: "usr-1", Name: "Ada", Email: "ada@example.com"}
	if err := u.Validate(); err != nil {
		t.Fatalf("expected valid user, got %v", err)
	}
	if err := (User{ID: "usr-1", Name: "Ada"}).Validate(); err == nil {
		t.Fatal("expected error for missing email")
	}
}

func TestDiagnosticExamValidate(t *testing.T) {
	exam := DiagnosticExam{
		ID:             "exam-1",
		TargetLanguage: "Go",
		Summary:        "Baseline Go diagnostic for a backend Python developer.",
		Questions: []ExamQuestion{
			{ID: "q1", Category: ExamCategoryGeneral, Concept: "Error Handling", Difficulty: "foundational", Prompt: "How does Go represent errors?"},
			{ID: "q2", Category: ExamCategoryCoding, Concept: "Goroutines", Difficulty: "intermediate", Prompt: "Fix the race condition in this counter."},
			{ID: "q3", Category: ExamCategoryAlgorithmic, Concept: "Maps & Slices", Difficulty: "intermediate", Prompt: "Find two numbers summing to target in O(n)."},
		},
	}
	if err := exam.Validate(); err != nil {
		t.Fatalf("expected valid exam, got %v", err)
	}

	bad := exam
	bad.Questions = []ExamQuestion{{ID: "q1", Category: "trivia", Concept: "X", Prompt: "Y"}}
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for invalid exam category")
	}
}

func TestExamResultValidate(t *testing.T) {
	res := ExamResult{
		ExamID:           "exam-1",
		OverallScore:     65,
		ReadinessSummary: "Strong fundamentals; needs idiomatic concurrency practice.",
		KnownConcepts:    []string{"Error Handling"},
		MissingConcepts:  []string{"Goroutines", "Channels"},
		ConceptMastery: []ConceptMastery{
			{Concept: "Error Handling", Level: MasteryMastered, Score: 90, Evidence: "Correctly explained error wrapping with %w."},
			{Concept: "Goroutines", Level: MasteryMissing, Score: 30, Evidence: "Missed WaitGroup synchronization."},
		},
		RecommendedFocus: "Focus on CSP concurrency and context cancellation.",
	}
	if err := res.Validate(); err != nil {
		t.Fatalf("expected valid ExamResult, got %v", err)
	}

	bad := res
	bad.OverallScore = 150
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for overall_score > 100")
	}
}
