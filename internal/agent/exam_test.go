package agent

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"athena/internal/domain"
)

func testExamProfile() domain.SkillProfile {
	return domain.SkillProfile{
		ID:             "prof-exam-1",
		UserID:         "user-exam-1",
		Name:           "Ada Lovelace",
		FocusField:     "Distributed Backend",
		Industry:       "FinTech",
		TargetLanguage: "Go",
		CurrentStack:   []string{"Python", "PostgreSQL"},
		Experience:     "6 years backend engineering",
		TargetGoal:     "Build high-throughput Go microservices with Concurrency and SQLite",
	}
}

func TestResolveModelProviderAuthModes(t *testing.T) {
	tests := []struct {
		name             string
		authMode         string
		providerOverride string
		geminiAPIKey     string
		wantProvider     string
		wantInSettings   bool
	}{
		{
			name:           "api_key_mode_forces_gemini",
			authMode:       "api_key",
			geminiAPIKey:   "",
			wantProvider:   "gemini",
			wantInSettings: true,
		},
		{
			name:           "google_subscription_omits_provider_even_with_api_key",
			authMode:       "google_subscription",
			geminiAPIKey:   "placeholder-key",
			wantProvider:   "",
			wantInSettings: false,
		},
		{
			name:           "auto_with_api_key_uses_gemini",
			authMode:       "auto",
			geminiAPIKey:   "placeholder-key",
			wantProvider:   "gemini",
			wantInSettings: true,
		},
		{
			name:           "auto_without_api_key_omits_provider",
			authMode:       "auto",
			geminiAPIKey:   "",
			wantProvider:   "",
			wantInSettings: false,
		},
		{
			name:             "explicit_provider_override_wins",
			authMode:         "google_subscription",
			providerOverride: "vertex",
			geminiAPIKey:     "",
			wantProvider:     "vertex",
			wantInSettings:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AGY_AUTH_MODE", tc.authMode)
			t.Setenv("AGY_MODEL_PROVIDER", tc.providerOverride)
			t.Setenv("GEMINI_API_KEY", tc.geminiAPIKey)

			if got := resolveModelProvider(); got != tc.wantProvider {
				t.Fatalf("resolveModelProvider() = %q, want %q", got, tc.wantProvider)
			}

			ws, err := NewWorkspace(t.TempDir(), "u1", "sess-"+tc.name, "")
			if err != nil {
				t.Fatalf("NewWorkspace() error: %v", err)
			}
			raw, err := os.ReadFile(ws.SettingsPath)
			if err != nil {
				t.Fatalf("read settings.json: %v", err)
			}
			var parsed map[string]any
			if err := json.Unmarshal(raw, &parsed); err != nil {
				t.Fatalf("decode settings.json: %v", err)
			}
			val, hasKey := parsed["modelProvider"]
			if hasKey != tc.wantInSettings {
				t.Fatalf("settings.json modelProvider present=%v (val=%v), want present=%v; raw=%s",
					hasKey, val, tc.wantInSettings, string(raw))
			}
			if tc.wantInSettings && val != tc.wantProvider {
				t.Fatalf("settings.json modelProvider=%v, want %q", val, tc.wantProvider)
			}
		})
	}
}

func TestRunnerGenerateExamSuccessAndRepair(t *testing.T) {
	mockBin := writeMockScript(t, `
PROMPT="$2"
test -f input/profile.json
test -f input/skills_graph.json
if [[ "$PROMPT" == Fix\ the\ JSON\ schema\ validation\ error* ]]; then
  echo "Repairing 00_exam.json..."
  cat <<'EOF' > output/00_exam.json
{
  "id": "exam-1",
  "target_language": "Go",
  "summary": "Diagnostic exam for Go backend transition",
  "questions": [
    {"id": "q1", "category": "general", "concept": "Go Interfaces", "difficulty": "foundational", "prompt": "Explain Go structural interfaces."},
    {"id": "q2", "category": "coding", "concept": "Go Concurrency", "difficulty": "intermediate", "prompt": "Write a worker pool with context cancellation."}
  ]
}
EOF
  exit 0
fi

echo '{"event":"init","conversation_id":"conv-exam-1","init":{"permission_mode":"accept-edits","tools":["write_to_file"]}}'
echo '{ malformed exam json' > output/00_exam.json
`)

	broker := NewBroker()
	ch, unsub := broker.Subscribe("job-exam-ok")
	defer unsub()

	runner := NewRunner(t.TempDir(), "", mockBin, 10*time.Second, broker)
	exam, usedFallback, err := runner.GenerateExam(context.Background(), "user-1", "job-exam-ok", testExamProfile(), testSkillGraph())
	if err != nil {
		t.Fatalf("GenerateExam() error: %v", err)
	}
	if usedFallback {
		t.Fatal("expected usedFallback == false after 1x repair retry")
	}
	if err := exam.Validate(); err != nil {
		t.Fatalf("exam.Validate() error: %v", err)
	}
	if exam.TargetLanguage != "Go" || len(exam.Questions) != 2 {
		t.Fatalf("unexpected exam: target=%q len(questions)=%d", exam.TargetLanguage, len(exam.Questions))
	}
	if exam.Status != domain.ExamStatusPending {
		t.Errorf("exam.Status = %q, want %q", exam.Status, domain.ExamStatusPending)
	}

	events := drainEvents(ch)
	var gotArt, gotDone bool
	for _, ev := range events {
		if ev.Type == domain.EventArtifact && ev.ArtifactName == ArtifactExam {
			gotArt = true
		}
		if ev.Type == domain.EventDone && ev.Payload == "completed" {
			gotDone = true
		}
	}
	if !gotArt || !gotDone {
		t.Fatalf("expected ArtifactExam + EventDone(completed), got art=%v done=%v", gotArt, gotDone)
	}
}

func TestRunnerGenerateExamFallback(t *testing.T) {
	mockBin := writeMockScript(t, `
echo "Simulated exam generator outage" >&2
exit 1
`)

	broker := NewBroker()
	ch, unsub := broker.Subscribe("job-exam-fb")
	defer unsub()

	profile := testExamProfile()
	runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, broker)
	exam, usedFallback, err := runner.GenerateExam(context.Background(), profile.UserID, "job-exam-fb", profile, testSkillGraph())
	if err != nil {
		t.Fatalf("GenerateExam() unexpected error: %v", err)
	}
	if !usedFallback {
		t.Fatal("expected usedFallback == true on non-zero exit")
	}
	if err := exam.Validate(); err != nil {
		t.Fatalf("fallback exam.Validate() error: %v", err)
	}
	if len(exam.Questions) != 6 {
		t.Fatalf("len(exam.Questions) = %d, want 6", len(exam.Questions))
	}

	counts := map[domain.ExamCategory]int{}
	for _, q := range exam.Questions {
		counts[q.Category]++
	}
	if counts[domain.ExamCategoryGeneral] != 2 || counts[domain.ExamCategoryCoding] != 2 || counts[domain.ExamCategoryAlgorithmic] != 2 {
		t.Fatalf("expected 2 general, 2 coding, 2 algorithmic questions, got %+v", counts)
	}
	if !strings.Contains(exam.Summary, "Go") || !strings.Contains(exam.Summary, "Distributed Backend") || !strings.Contains(exam.Summary, "FinTech") {
		t.Errorf("expected summary to be tailored to profile, got %q", exam.Summary)
	}

	events := drainEvents(ch)
	var gotErr, gotArt, gotDone bool
	for _, ev := range events {
		switch ev.Type {
		case domain.EventError:
			gotErr = true
		case domain.EventArtifact:
			if ev.ArtifactName == ArtifactExam {
				gotArt = true
			}
		case domain.EventDone:
			if ev.Payload == "fallback" {
				gotDone = true
			}
		}
	}
	if !gotErr || !gotArt || !gotDone {
		t.Fatalf("expected EventError + ArtifactExam + EventDone(fallback), got err=%v art=%v done=%v", gotErr, gotArt, gotDone)
	}
}

func TestRunnerGradeExamSuccess(t *testing.T) {
	mockBin := writeMockScript(t, `
test -f input/profile.json
test -f input/exam.json
test -f input/exam_submission.json
cat <<'EOF' > output/00_exam_result.json
{
  "exam_id": "exam-grade-1",
  "overall_score": 82,
  "readiness_summary": "Strong foundations in Go interfaces; needs practice in concurrency.",
  "known_concepts": ["Go Interfaces"],
  "missing_concepts": ["Go Concurrency"],
  "concept_mastery": [
    {"concept": "Go Interfaces", "level": "mastered", "score": 92, "evidence": "Clear explanation of implicit satisfaction."},
    {"concept": "Go Concurrency", "level": "missing", "score": 40, "evidence": "Did not handle context cancellation."}
  ],
  "question_feedback": [
    {"question_id": "q1", "concept": "Go Interfaces", "category": "general", "score": 92, "passed": true, "feedback": "Accurate and concise."},
    {"question_id": "q2", "concept": "Go Concurrency", "category": "coding", "score": 40, "passed": false, "feedback": "Missing ctx.Done() select branch."}
  ],
  "recommended_focus": "Go Concurrency"
}
EOF
`)

	broker := NewBroker()
	ch, unsub := broker.Subscribe("job-grade-ok")
	defer unsub()

	exam := buildDeterministicFallbackExam("user-1", "exam-grade-1", testExamProfile())
	sub := domain.ExamSubmission{
		ExamID: exam.ID,
		Answers: []domain.ExamAnswer{
			{QuestionID: "q1", Answer: "Go uses compile-time structural interfaces."},
		},
	}

	runner := NewRunner(t.TempDir(), "", mockBin, 10*time.Second, broker)
	res, usedFallback, err := runner.GradeExam(context.Background(), "user-1", "job-grade-ok", testExamProfile(), exam, sub)
	if err != nil {
		t.Fatalf("GradeExam() error: %v", err)
	}
	if usedFallback {
		t.Fatal("expected usedFallback == false on mock success")
	}
	if err := res.Validate(); err != nil {
		t.Fatalf("res.Validate() error: %v", err)
	}
	if res.OverallScore != 82 || len(res.KnownConcepts) != 1 || len(res.MissingConcepts) != 1 {
		t.Fatalf("unexpected GradeExam result: %+v", res)
	}

	events := drainEvents(ch)
	var gotArt, gotDone bool
	for _, ev := range events {
		if ev.Type == domain.EventArtifact && ev.ArtifactName == ArtifactExamResult {
			gotArt = true
		}
		if ev.Type == domain.EventDone && ev.Payload == "completed" {
			gotDone = true
		}
	}
	if !gotArt || !gotDone {
		t.Fatalf("expected ArtifactExamResult + EventDone(completed), got art=%v done=%v", gotArt, gotDone)
	}
}

func TestRunnerGradeExamFallback(t *testing.T) {
	mockBin := writeMockScript(t, `
echo "Simulated grader failure" >&2
exit 1
`)

	profile := testExamProfile()
	exam := buildDeterministicFallbackExam(profile.UserID, "exam-fb-1", profile)
	sub := domain.ExamSubmission{
		ExamID: exam.ID,
		Answers: []domain.ExamAnswer{
			{
				QuestionID: "q1",
				Answer: "In Go, static compile-time type safety and explicit value semantics eliminate runtime surprises compared to Python. " +
					"Because Go compiles to a native binary without a global interpreter lock, distributed backend FinTech services achieve predictable latency and memory layout.",
			},
			{
				QuestionID: "q2",
				Answer:     "idk",
			},
			{
				QuestionID: "q3",
				Answer: "type MemoryStore struct { items map[string]string }\n" +
					"func (m *MemoryStore) Upsert(key, value string) error { if key == \"\" { return errors.New(\"empty\") }; m.items[key] = value; return nil }\n" +
					"func (m *MemoryStore) Get(key string) (string, bool) { v, ok := m.items[key]; return v, ok }\n" +
					"// Uses idiomatic interface composition, struct validation, and explicit error return paths.",
			},
			{
				QuestionID: "q4",
				Answer:     "",
			},
			{
				QuestionID: "q5",
				Answer:     "skip",
			},
			{
				QuestionID: "q6",
				Answer:     "",
			},
		},
	}

	runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)
	res, usedFallback, err := runner.GradeExam(context.Background(), profile.UserID, "job-grade-fb", profile, exam, sub)
	if err != nil {
		t.Fatalf("GradeExam() unexpected error: %v", err)
	}
	if !usedFallback {
		t.Fatal("expected usedFallback == true on grader failure")
	}
	if err := res.Validate(); err != nil {
		t.Fatalf("fallback ExamResult.Validate() error: %v", err)
	}
	if len(res.QuestionFeedback) != len(exam.Questions) {
		t.Fatalf("len(QuestionFeedback) = %d, want %d", len(res.QuestionFeedback), len(exam.Questions))
	}
	if len(res.KnownConcepts) < 2 {
		t.Fatalf("expected strong answers q1 and q3 in KnownConcepts, got %+v", res.KnownConcepts)
	}
	if len(res.MissingConcepts) < 3 {
		t.Fatalf("expected weak/empty answers in MissingConcepts, got %+v", res.MissingConcepts)
	}
}

func TestRunnerGeneratePathWithExamFallbackAndInput(t *testing.T) {
	examResult := &domain.ExamResult{
		ExamID:           "exam-path-1",
		ProfileID:        "prof-1",
		OverallScore:     60,
		ReadinessSummary: "Mastered Go basics; missing Concurrency and Topological Sort.",
		KnownConcepts:    []string{"Go"},
		MissingConcepts:  []string{"Concurrency", "Topological Sort"},
		ConceptMastery: []domain.ConceptMastery{
			{Concept: "Go", Level: domain.MasteryMastered, Score: 90, Evidence: "Passed Go questions."},
			{Concept: "Concurrency", Level: domain.MasteryMissing, Score: 20, Evidence: "Missed cancellation."},
		},
	}

	t.Run("writes_exam_result_input_and_mentions_in_prompt", func(t *testing.T) {
		mockBin := writeMockScript(t, `
PROMPT="$2"
test -f input/exam_result.json
echo "$PROMPT" | grep -q "@input/exam_result.json"
cat <<'EOF' > output/01_gaps.json
{
  "skipped_count": 1,
  "diff_count": 0,
  "learn_count": 1,
  "items": [
    {"concept": "Go", "status": "skip", "mapped_from": "Go", "reason": "Verified in exam", "estimated_mins": 0},
    {"concept": "Concurrency", "status": "learn", "reason": "Missing in exam", "estimated_mins": 20}
  ]
}
EOF
cat <<'EOF' > output/02_learning_path.json
{
  "id": "job-exam-path-ok",
  "capstone_project": "Concurrent Go worker",
  "total_mins": 20,
  "steps": [
    {
      "id": "step-1",
      "order": 1,
      "title": "Bounded Go concurrency",
      "duration_mins": 20,
      "type": "kata",
      "prerequisites": [],
      "mental_model_note": "Use goroutines with context cancellation.",
      "kata_prompt": "Implement a 3-worker pool with context.WithCancel.",
      "feynman_question": "Why must every goroutine have a clear exit condition?",
      "status": "pending"
    }
  ]
}
EOF
`)
		runner := NewRunner(t.TempDir(), "", mockBin, 10*time.Second, nil)
		gaps, lp, usedFallback, err := runner.GeneratePathWithExam(context.Background(), "user-1", "job-exam-path-ok", testProfile(), testSkillGraph(), examResult)
		if err != nil {
			t.Fatalf("GeneratePathWithExam() error: %v", err)
		}
		if usedFallback {
			t.Fatal("expected usedFallback == false when mock succeeds and finds input/exam_result.json")
		}
		if err := gaps.Validate(); err != nil {
			t.Fatalf("gaps.Validate() error: %v", err)
		}
		if err := lp.Validate(); err != nil {
			t.Fatalf("lp.Validate() error: %v", err)
		}
	})

	t.Run("fallback_applies_known_as_skip_and_missing_as_learn", func(t *testing.T) {
		mockBin := writeMockScript(t, `exit 1`)
		runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, nil)
		gaps, lp, usedFallback, err := runner.GeneratePathWithExam(context.Background(), "user-1", "job-exam-path-fb", testProfile(), testSkillGraph(), examResult)
		if err != nil {
			t.Fatalf("GeneratePathWithExam() unexpected error: %v", err)
		}
		if !usedFallback {
			t.Fatal("expected usedFallback == true")
		}
		if err := gaps.Validate(); err != nil {
			t.Fatalf("fallback gaps.Validate() error: %v", err)
		}
		if err := lp.Validate(); err != nil {
			t.Fatalf("fallback lp.Validate() error: %v", err)
		}

		statusByConcept := make(map[string]domain.ConceptStatus, len(gaps.Items))
		for _, item := range gaps.Items {
			statusByConcept[item.Concept] = item.Status
		}
		if statusByConcept["Go"] != domain.ConceptStatusSkip {
			t.Errorf("expected Go to be skip from exam KnownConcepts, got %q (all=%+v)", statusByConcept["Go"], statusByConcept)
		}
		if statusByConcept["Concurrency"] != domain.ConceptStatusLearn {
			t.Errorf("expected Concurrency to be learn from exam MissingConcepts, got %q", statusByConcept["Concurrency"])
		}
		if statusByConcept["Topological Sort"] != domain.ConceptStatusLearn {
			t.Errorf("expected Topological Sort to be learn from exam MissingConcepts, got %q", statusByConcept["Topological Sort"])
		}
	})
}
