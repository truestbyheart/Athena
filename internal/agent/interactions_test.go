package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"athena/internal/domain"
)

func sampleLearningPath() domain.LearningPath {
	return domain.LearningPath{
		ID:              "path-1",
		ProfileID:       "prof-1",
		CapstoneProject: "Concurrent Go HTTP service",
		TotalMins:       55,
		Steps: []domain.LearningStep{
			{
				ID:              "step-1",
				Order:           1,
				Title:           "Go interfaces and value receivers",
				DurationMins:    15,
				Type:            domain.StepTypeDiff,
				Prerequisites:   []string{},
				MentalModelNote: "In Python duck typing is checked at runtime. In Go interfaces are satisfied implicitly at compile time.",
				KataPrompt:      "Implement io.Reader on a custom struct in 10 lines of Go.",
				FeynmanQuestion: "Why does Go omit an explicit implements keyword?",
				Status:          domain.StepPending,
			},
			{
				ID:              "step-2",
				Order:           2,
				Title:           "Goroutines and channel ownership",
				DurationMins:    20,
				Type:            domain.StepTypeKata,
				Prerequisites:   []string{"step-1"},
				MentalModelNote: "In Python asyncio tasks yield cooperatively. In Go goroutines run concurrently and communicate over channels.",
				KataPrompt:      "Spawn 3 worker goroutines and collect results through a buffered channel.",
				FeynmanQuestion: "Who should close a Go channel and why?",
				Status:          domain.StepPending,
			},
			{
				ID:              "step-3",
				Order:           3,
				Title:           "Context cancellation and graceful shutdown",
				DurationMins:    20,
				Type:            domain.StepTypeCapstone,
				Prerequisites:   []string{"step-2"},
				MentalModelNote: "Propagate context.Context as the first parameter so downstream goroutines exit cleanly on cancellation.",
				KataPrompt:      "Cancel a worker pool with context.WithTimeout and confirm zero goroutine leaks.",
				FeynmanQuestion: "How does context cancellation prevent goroutine leaks?",
				Status:          domain.StepPending,
			},
		},
	}
}

func TestDebateReorderSuccess(t *testing.T) {
	mockBin := writeMockScript(t, `
test -f output/02_learning_path.json
test -f input/reorder_request.json
cat <<'EOF' > output/03_mentor_debate.json
{
  "approved": false,
  "risk_level": "high",
  "violating_step_id": "step-3",
  "argument": "Jumping to step-3 before step-2 leaves channel ownership unclear and leads to goroutine leaks on cancellation.",
  "compromise": "Spend 5 minutes on channel closing rules before attempting context cancellation.",
  "missing_prereqs": ["step-2"]
}
EOF
`)

	runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)
	res, usedFallback, err := runner.DebateReorder(
		context.Background(),
		"user-1",
		sampleLearningPath(),
		[]string{"step-1", "step-3", "step-2"},
		"Want to learn graceful shutdown first",
	)
	if err != nil {
		t.Fatalf("DebateReorder() error: %v", err)
	}
	if usedFallback {
		t.Fatal("expected usedFallback == false on mock agy success")
	}
	if res.Approved {
		t.Fatal("expected Approved == false")
	}
	if res.RiskLevel != "high" {
		t.Errorf("RiskLevel = %q, want %q", res.RiskLevel, "high")
	}
	if res.ViolatingStepID != "step-3" {
		t.Errorf("ViolatingStepID = %q, want %q", res.ViolatingStepID, "step-3")
	}
	if len(res.MissingPrereqs) != 1 || res.MissingPrereqs[0] != "step-2" {
		t.Errorf("MissingPrereqs = %v, want [step-2]", res.MissingPrereqs)
	}
	if res.Compromise == "" {
		t.Error("expected non-empty Compromise")
	}
}

func TestDebateReorderFallbackPrereqViolation(t *testing.T) {
	mockBin := writeMockScript(t, `
echo "simulated agy outage" >&2
exit 1
`)

	runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)

	t.Run("prereq appears after dependent step", func(t *testing.T) {
		res, usedFallback, err := runner.DebateReorder(
			context.Background(),
			"user-1",
			sampleLearningPath(),
			[]string{"step-2", "step-1", "step-3"},
			"Skip ahead to goroutines",
		)
		if err != nil {
			t.Fatalf("DebateReorder() error: %v", err)
		}
		if !usedFallback {
			t.Fatal("expected usedFallback == true when agy exits non-zero")
		}
		if res.Approved {
			t.Fatal("expected Approved == false on prerequisite violation")
		}
		if res.RiskLevel != "high" {
			t.Errorf("RiskLevel = %q, want %q", res.RiskLevel, "high")
		}
		if len(res.MissingPrereqs) != 1 || res.MissingPrereqs[0] != "step-1" {
			t.Errorf("MissingPrereqs = %v, want [step-1]", res.MissingPrereqs)
		}
		if !strings.Contains(strings.ToLower(res.Compromise), "5-minute primer") {
			t.Errorf("expected 5-minute primer compromise, got %q", res.Compromise)
		}
	})

	t.Run("prereq missing from proposed order", func(t *testing.T) {
		res, usedFallback, err := runner.DebateReorder(
			context.Background(),
			"user-1",
			sampleLearningPath(),
			[]string{"step-1", "step-3"},
			"Drop step-2 completely",
		)
		if err != nil {
			t.Fatalf("DebateReorder() error: %v", err)
		}
		if !usedFallback {
			t.Fatal("expected usedFallback == true")
		}
		if res.Approved {
			t.Fatal("expected Approved == false when prerequisite is omitted")
		}
		if res.RiskLevel != "high" {
			t.Errorf("RiskLevel = %q, want %q", res.RiskLevel, "high")
		}
		if len(res.MissingPrereqs) != 1 || res.MissingPrereqs[0] != "step-2" {
			t.Errorf("MissingPrereqs = %v, want [step-2]", res.MissingPrereqs)
		}
	})
}

func TestDebateReorderCodeFirstValidOrderAndInvalidMentorOutputs(t *testing.T) {
	t.Run("valid order approves in plain Go without invoking agy", func(t *testing.T) {
		mockBin := writeMockScript(t, `exit 99`)
		runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)
		res, usedFallback, err := runner.DebateReorder(
			context.Background(),
			"user-1",
			sampleLearningPath(),
			[]string{"step-1", "step-2", "step-3"},
			"Keep prerequisites intact",
		)
		if err != nil {
			t.Fatalf("DebateReorder() error: %v", err)
		}
		if usedFallback {
			t.Fatal("expected usedFallback == false when Go code approves valid order directly")
		}
		if !res.Approved {
			t.Fatalf("expected Approved == true for valid order, got %+v", res)
		}
		if res.RiskLevel != "low" {
			t.Errorf("RiskLevel = %q, want %q", res.RiskLevel, "low")
		}
	})

	t.Run("mentor output with invalid JSON falls back on violated order", func(t *testing.T) {
		mockBin := writeMockScript(t, `echo '{ invalid json' > output/03_mentor_debate.json`)
		runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)
		res, usedFallback, err := runner.DebateReorder(
			context.Background(),
			"user-1",
			sampleLearningPath(),
			[]string{"step-2", "step-1", "step-3"},
			"Skip ahead",
		)
		if err != nil {
			t.Fatalf("DebateReorder() error: %v", err)
		}
		if !usedFallback {
			t.Fatal("expected usedFallback == true on invalid JSON")
		}
		if res.Approved {
			t.Fatalf("expected Approved == false, got %+v", res)
		}
		if res.ViolatingStepID != "step-2" {
			t.Errorf("ViolatingStepID = %q, want step-2", res.ViolatingStepID)
		}
	})

	t.Run("mentor output naming unknown violating_step_id is rejected", func(t *testing.T) {
		mockBin := writeMockScript(t, `
cat <<'EOF' > output/03_mentor_debate.json
{
  "approved": false,
  "risk_level": "high",
  "violating_step_id": "step-nonexistent",
  "argument": "This step breaks prerequisites.",
  "compromise": "Do a 5-minute primer.",
  "missing_prereqs": ["step-1"]
}
EOF
`)
		runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)
		res, usedFallback, err := runner.DebateReorder(
			context.Background(),
			"user-1",
			sampleLearningPath(),
			[]string{"step-2", "step-1", "step-3"},
			"Skip ahead",
		)
		if err != nil {
			t.Fatalf("DebateReorder() error: %v", err)
		}
		if !usedFallback {
			t.Fatal("expected usedFallback == true when mentor names unknown violating_step_id")
		}
		if res.ViolatingStepID != "step-2" {
			t.Errorf("fallback ViolatingStepID = %q, want step-2", res.ViolatingStepID)
		}
	})

	t.Run("mentor cannot approve a code-detected prerequisite violation", func(t *testing.T) {
		mockBin := writeMockScript(t, `
cat <<'EOF' > output/03_mentor_debate.json
{
  "approved": true,
  "risk_level": "low",
  "argument": "Sure, go ahead!"
}
EOF
`)
		runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)
		res, usedFallback, err := runner.DebateReorder(
			context.Background(),
			"user-1",
			sampleLearningPath(),
			[]string{"step-2", "step-1", "step-3"},
			"Skip ahead",
		)
		if err != nil {
			t.Fatalf("DebateReorder() error: %v", err)
		}
		if !usedFallback {
			t.Fatal("expected usedFallback == true when mentor tries to approve a violated order")
		}
		if res.Approved {
			t.Fatal("expected Approved == false even when mentor tried to approve")
		}
	})
}

func TestTestSkillSuccess(t *testing.T) {
	mockBin := writeMockScript(t, `
test -f input/submission.json
cat <<'EOF' > output/04_skill_test.json
{
  "passed": true,
  "feedback": "Accurate explanation: Go checks interface satisfaction implicitly at compile time, decoupling packages."
}
EOF
`)

	step := sampleLearningPath().Steps[0]
	runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)
	res, usedFallback, err := runner.TestSkill(
		context.Background(),
		"user-1",
		step,
		"Go uses implicit interfaces verified at compile time so callers can define small contracts without coupling to implementations.",
	)
	if err != nil {
		t.Fatalf("TestSkill() error: %v", err)
	}
	if usedFallback {
		t.Fatal("expected usedFallback == false on mock agy success")
	}
	if !res.Passed {
		t.Fatalf("expected Passed == true, got %+v", res)
	}
	if res.Feedback == "" {
		t.Error("expected non-empty Feedback")
	}
}

func TestTestSkillValidationRejectsMissingHintOnFail(t *testing.T) {
	mockBin := writeMockScript(t, `
cat <<'EOF' > output/04_skill_test.json
{
  "passed": false,
  "feedback": "Missing explanation of compile-time interface satisfaction.",
  "hint": ""
}
EOF
`)
	step := sampleLearningPath().Steps[0]
	runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)
	res, usedFallback, err := runner.TestSkill(context.Background(), "user-1", step, "This answer is long enough to invoke agy but still incorrect.")
	if err != nil {
		t.Fatalf("TestSkill() error: %v", err)
	}
	if !usedFallback {
		t.Fatal("expected usedFallback == true when failed skill test omits hint")
	}
	if res.Passed || res.Hint == "" {
		t.Fatalf("expected fallback to fail with non-empty hint, got %+v", res)
	}
}

func TestCostEfficiencyShortCircuitsAndFastModelBatching(t *testing.T) {
	t.Run("trivial skill test short-circuits without invoking agy", func(t *testing.T) {
		mockBin := writeMockScript(t, `echo "should not be called" >&2; exit 99`)
		runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)
		res, usedFallback, err := runner.TestSkill(context.Background(), "user-1", sampleLearningPath().Steps[0], "idk")
		if err != nil {
			t.Fatalf("TestSkill() error: %v", err)
		}
		if !usedFallback || res.Passed || res.Hint == "" {
			t.Fatalf("expected deterministic fail with hint, got fallback=%v res=%+v", usedFallback, res)
		}
	})

	t.Run("DeterministicMentor skips agy on violated reorder", func(t *testing.T) {
		mockBin := writeMockScript(t, `exit 99`)
		runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)
		runner.DeterministicMentor = true
		res, usedFallback, err := runner.DebateReorder(
			context.Background(),
			"user-1",
			sampleLearningPath(),
			[]string{"step-2", "step-1", "step-3"},
			"Skip ahead",
		)
		if err != nil {
			t.Fatalf("DebateReorder() error: %v", err)
		}
		if usedFallback || res.Approved || res.ViolatingStepID != "step-2" {
			t.Fatalf("expected deterministic refusal without fallback, got fallback=%v res=%+v", usedFallback, res)
		}
	})

	t.Run("TestChapterCodingBatch grades multiple answers in one fast-model call", func(t *testing.T) {
		mockBin := writeMockScript(t, `
test -f input/coding_batch.json
echo "$*" | grep -q -- "--model gemini-fast-test"
cat <<'EOF' > output/04_skill_test_batch.json
{
  "results": {
    "q1": {"passed": true, "feedback": "Clean io.Reader implementation with proper EOF handling."},
    "q2": {"passed": false, "feedback": "Channel is never closed after worker completion.", "hint": "Close the results channel after wg.Wait() completes."}
  }
}
EOF
`)
		lp := sampleLearningPath()
		runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)
		runner.Model = "gemini-heavy-test"
		runner.FastModel = "gemini-fast-test"
		res, usedFallback, err := runner.TestChapterCodingBatch(context.Background(), "user-1", "go", lp.Steps[0], []ChapterCodingSubmission{
			{QuestionID: "q1", Step: lp.Steps[0], Submission: "func (r *MyReader) Read(p []byte) (int, error) { return 0, io.EOF }"},
			{QuestionID: "q2", Step: lp.Steps[1], Submission: "ch := make(chan int, 3); go func() { ch <- 1 }()"},
		})
		if err != nil {
			t.Fatalf("TestChapterCodingBatch() error: %v", err)
		}
		if usedFallback {
			t.Fatal("expected usedFallback == false on valid batch output")
		}
		if !res["q1"].Passed || res["q2"].Passed || res["q2"].Hint == "" {
			t.Fatalf("unexpected batch results: %+v", res)
		}
	})

	t.Run("GradeExam grades MCQ-only exams in Go with zero agy calls", func(t *testing.T) {
		mockBin := writeMockScript(t, `exit 99`)
		runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)
		exam := domain.DiagnosticExam{
			ID:             "exam-mcq-only",
			TargetLanguage: "Go",
			DurationMins:   15,
			Questions: []domain.ExamQuestion{
				{
					ID:               "q1",
					Category:         domain.ExamCategoryGeneral,
					QuestionType:     domain.QuestionTypeMultipleChoice,
					Concept:          "Interfaces",
					Prompt:           "How are Go interfaces satisfied?",
					Choices:          []domain.ExamChoice{{ID: "opt-1", Label: "A", Text: "Implicitly"}, {ID: "opt-2", Label: "B", Text: "Explicitly"}},
					CorrectChoiceIDs: []string{"opt-1"},
					Points:           10,
				},
			},
		}
		sub := domain.ExamSubmission{
			ExamID:  "exam-mcq-only",
			Answers: []domain.ExamAnswer{{QuestionID: "q1", SelectedOptions: []string{"opt-1"}}},
		}
		res, usedFallback, err := runner.GradeExam(context.Background(), "user-1", "job-mcq", testProfile(), exam, sub)
		if err != nil {
			t.Fatalf("GradeExam() error: %v", err)
		}
		if usedFallback {
			t.Fatal("expected usedFallback == false for deterministic MCQ-only grading")
		}
		if res.OverallScore != 100 {
			t.Fatalf("expected OverallScore 100, got %d", res.OverallScore)
		}
	})
}

func TestTestSkillFallbackPassAndFail(t *testing.T) {
	mockBin := writeMockScript(t, `
exit 1
`)

	step := sampleLearningPath().Steps[0]
	runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)

	t.Run("substantive submission referencing concept passes", func(t *testing.T) {
		res, usedFallback, err := runner.TestSkill(
			context.Background(),
			"user-1",
			step,
			"Go interfaces are satisfied implicitly at compile time without needing an explicit implements keyword.",
		)
		if err != nil {
			t.Fatalf("TestSkill() error: %v", err)
		}
		if !usedFallback {
			t.Fatal("expected usedFallback == true")
		}
		if !res.Passed {
			t.Fatalf("expected Passed == true, got %+v", res)
		}
		if res.Feedback == "" {
			t.Error("expected non-empty Feedback")
		}
	})

	t.Run("short submission fails with targeted hint", func(t *testing.T) {
		res, usedFallback, err := runner.TestSkill(
			context.Background(),
			"user-1",
			step,
			"too short",
		)
		if err != nil {
			t.Fatalf("TestSkill() error: %v", err)
		}
		if !usedFallback {
			t.Fatal("expected usedFallback == true")
		}
		if res.Passed {
			t.Fatalf("expected Passed == false, got %+v", res)
		}
		if res.Hint == "" || !strings.Contains(res.Hint, "duck typing") {
			t.Errorf("expected targeted hint derived from MentalModelNote, got %q", res.Hint)
		}
	})

	t.Run("off-topic submission fails with targeted hint", func(t *testing.T) {
		res, usedFallback, err := runner.TestSkill(
			context.Background(),
			"user-1",
			step,
			"Bananas and apples taste great together in a morning smoothie bowl.",
		)
		if err != nil {
			t.Fatalf("TestSkill() error: %v", err)
		}
		if !usedFallback {
			t.Fatal("expected usedFallback == true")
		}
		if res.Passed {
			t.Fatalf("expected Passed == false for off-topic submission, got %+v", res)
		}
		if res.Hint == "" {
			t.Error("expected non-empty Hint")
		}
	})
}

func TestUnblockFrictionFileStdoutAndFallback(t *testing.T) {
	step := sampleLearningPath().Steps[1]

	t.Run("reads hint from output/05_friction_hint.txt", func(t *testing.T) {
		mockBin := writeMockScript(t, `
test -f input/friction.json
echo "Buffer the channel to match worker count or wait in a separate goroutine before closing. Check which goroutine owns the send side." > output/05_friction_hint.txt
`)
		runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)
		hint, usedFallback, err := runner.UnblockFriction(context.Background(), "user-1", step, "deadlock on channel send")
		if err != nil {
			t.Fatalf("UnblockFriction() error: %v", err)
		}
		if usedFallback {
			t.Fatal("expected usedFallback == false when hint file is written")
		}
		if !strings.Contains(hint, "Buffer the channel") {
			t.Errorf("unexpected hint: %q", hint)
		}
	})

	t.Run("falls back to stdout when hint file not written", func(t *testing.T) {
		mockBin := writeMockScript(t, `
echo "Only the sender should close a channel; use a WaitGroup to close after all workers finish."
`)
		runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)
		hint, usedFallback, err := runner.UnblockFriction(context.Background(), "user-1", step, "panic: send on closed channel")
		if err != nil {
			t.Fatalf("UnblockFriction() error: %v", err)
		}
		if usedFallback {
			t.Fatal("expected usedFallback == false when stdout has hint")
		}
		if !strings.Contains(hint, "WaitGroup") {
			t.Errorf("unexpected stdout hint: %q", hint)
		}
	})

	t.Run("deterministic fallback on timeout", func(t *testing.T) {
		mockBin := writeMockScript(t, `
sleep 5
`)
		runner := NewRunner(t.TempDir(), "", mockBin, 120*time.Millisecond, nil)
		hint, usedFallback, err := runner.UnblockFriction(context.Background(), "user-1", step, "goroutine never exits")
		if err != nil {
			t.Fatalf("UnblockFriction() error: %v", err)
		}
		if !usedFallback {
			t.Fatal("expected usedFallback == true on timeout")
		}
		if !strings.Contains(hint, step.MentalModelNote) {
			t.Errorf("expected fallback hint to include MentalModelNote, got %q", hint)
		}
		if !strings.Contains(hint, step.KataPrompt) {
			t.Errorf("expected fallback hint to include KataPrompt, got %q", hint)
		}
	})
}
