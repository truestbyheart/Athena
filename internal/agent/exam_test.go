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
	if exam.SchemaVersion != domain.ExamSchemaVersion {
		t.Errorf("exam.SchemaVersion = %q, want %q", exam.SchemaVersion, domain.ExamSchemaVersion)
	}
	if exam.DurationMins != domain.DefaultExamDurationMins {
		t.Errorf("exam.DurationMins = %d, want %d", exam.DurationMins, domain.DefaultExamDurationMins)
	}
	if exam.TotalPoints <= 0 {
		t.Errorf("exam.TotalPoints = %d, want > 0", exam.TotalPoints)
	}
	if exam.Questions[0].QuestionType == "" || exam.Questions[1].QuestionType != domain.QuestionTypeCoding {
		t.Errorf("expected normalized question types, got q1=%q q2=%q", exam.Questions[0].QuestionType, exam.Questions[1].QuestionType)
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
	if exam.SchemaVersion != domain.ExamSchemaVersion {
		t.Errorf("exam.SchemaVersion = %q, want %q", exam.SchemaVersion, domain.ExamSchemaVersion)
	}
	if exam.DurationMins != domain.DefaultExamDurationMins {
		t.Errorf("exam.DurationMins = %d, want %d", exam.DurationMins, domain.DefaultExamDurationMins)
	}
	if len(exam.Questions) != 9 {
		t.Fatalf("len(exam.Questions) = %d, want 9 for default 60-min exam", len(exam.Questions))
	}

	counts := map[domain.ExamCategory]int{}
	typeCounts := map[domain.QuestionType]int{}
	totalBudget := 0
	for _, q := range exam.Questions {
		counts[q.Category]++
		typeCounts[q.QuestionType]++
		totalBudget += q.TimeBudgetMins
	}
	if counts[domain.ExamCategoryGeneral] != 3 || counts[domain.ExamCategoryCoding] != 3 || counts[domain.ExamCategoryAlgorithmic] != 3 {
		t.Fatalf("expected 3 general, 3 coding, 3 algorithmic questions, got %+v", counts)
	}
	if typeCounts[domain.QuestionTypeMultipleChoice] != 3 || typeCounts[domain.QuestionTypeCoding] != 3 || typeCounts[domain.QuestionTypeAudio] != 3 {
		t.Fatalf("expected 3 multiple_choice, 3 coding, 3 audio questions, got %+v", typeCounts)
	}
	if totalBudget != exam.DurationMins {
		t.Errorf("sum(TimeBudgetMins) = %d, want %d", totalBudget, exam.DurationMins)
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
				Answer: "type MemoryStore struct { items map[string]string }\n" +
					"func (m *MemoryStore) Upsert(key, value string) error { if key == \"\" { return errors.New(\"empty\") }; m.items[key] = value; return nil }\n" +
					"func (m *MemoryStore) Get(key string) (string, bool) { v, ok := m.items[key]; return v, ok }\n" +
					"// Uses idiomatic interface composition, struct validation, and explicit error return paths.",
			},
			{
				QuestionID: "q3",
				Answer:     "idk",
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
		t.Fatalf("expected strong answers q1 and q2 in KnownConcepts, got %+v", res.KnownConcepts)
	}
	if len(res.MissingConcepts) < 3 {
		t.Fatalf("expected weak/empty answers in MissingConcepts, got %+v", res.MissingConcepts)
	}
}

func TestRunnerGenerateExam90MinMultiTypeAndEnvelope(t *testing.T) {
	profile := testExamProfile()
	profile.ExamDurationMins = 90
	profile.ExperienceYears = 8
	profile.LanguageExperience = []domain.LanguageExperience{
		{Language: "Python", YearsUsed: 6, Proficiency: "expert"},
		{Language: "TypeScript", YearsUsed: 3, Proficiency: "production"},
	}

	prompt := buildGenerateExamPrompt(profile, true, true)
	for _, want := range []string{"90-minute", `"2.0"`, "multiple_choice", "coding", "audio", "language_experience", "experience_years", "@input/kb_context.md", "@input/silo_context.md"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("buildGenerateExamPrompt() missing %q in %q", want, prompt)
		}
	}

	exam := buildDeterministicFallbackExam(profile.UserID, "exam-90m", profile)
	if err := exam.Validate(); err != nil {
		t.Fatalf("90-min exam.Validate() error: %v", err)
	}
	if exam.DurationMins != 90 {
		t.Fatalf("exam.DurationMins = %d, want 90", exam.DurationMins)
	}
	if exam.SchemaVersion != domain.ExamSchemaVersion {
		t.Fatalf("exam.SchemaVersion = %q, want %q", exam.SchemaVersion, domain.ExamSchemaVersion)
	}
	if len(exam.Questions) != 12 {
		t.Fatalf("len(exam.Questions) = %d, want 12", len(exam.Questions))
	}

	typeCounts := map[domain.QuestionType]int{}
	sumBudget := 0
	sumPoints := 0
	for _, q := range exam.Questions {
		typeCounts[q.QuestionType]++
		sumBudget += q.TimeBudgetMins
		sumPoints += q.Points
		if q.RenderHints == nil {
			t.Fatalf("question %s missing RenderHints", q.ID)
		}
		switch q.QuestionType {
		case domain.QuestionTypeMultipleChoice:
			if len(q.Choices) != 4 {
				t.Errorf("question %s has %d choices, want 4", q.ID, len(q.Choices))
			}
		case domain.QuestionTypeCoding:
			if strings.TrimSpace(q.StarterCode) == "" {
				t.Errorf("coding question %s missing StarterCode", q.ID)
			}
			if q.RenderHints.EditorLanguage != "go" {
				t.Errorf("coding question %s EditorLanguage = %q, want go", q.ID, q.RenderHints.EditorLanguage)
			}
			if len(q.RenderHints.Constraints) == 0 {
				t.Errorf("coding question %s missing RenderHints.Constraints", q.ID)
			}
		case domain.QuestionTypeAudio:
			if q.RenderHints.MaxAudioSecs < 120 || q.RenderHints.MaxAudioSecs > 180 {
				t.Errorf("audio question %s MaxAudioSecs = %d, want 120..180", q.ID, q.RenderHints.MaxAudioSecs)
			}
		}
	}
	if typeCounts[domain.QuestionTypeMultipleChoice] != 4 || typeCounts[domain.QuestionTypeCoding] != 4 || typeCounts[domain.QuestionTypeAudio] != 4 {
		t.Fatalf("expected 4 multiple_choice, 4 coding, 4 audio, got %+v", typeCounts)
	}
	if sumBudget != 90 {
		t.Errorf("sum(TimeBudgetMins) = %d, want 90", sumBudget)
	}
	if exam.TotalPoints != sumPoints {
		t.Errorf("exam.TotalPoints = %d, want %d", exam.TotalPoints, sumPoints)
	}

	env := exam.ToPublicEnvelope()
	if env.SchemaVersion != domain.ExamSchemaVersion || env.DurationMins != 90 || env.TotalPoints != exam.TotalPoints {
		t.Fatalf("unexpected envelope metadata: version=%q duration=%d points=%d", env.SchemaVersion, env.DurationMins, env.TotalPoints)
	}
	if env.QuestionCounts[domain.QuestionTypeMultipleChoice] != 4 ||
		env.QuestionCounts[domain.QuestionTypeCoding] != 4 ||
		env.QuestionCounts[domain.QuestionTypeAudio] != 4 {
		t.Fatalf("unexpected envelope question_counts: %+v", env.QuestionCounts)
	}
	if len(env.Questions) != 12 {
		t.Fatalf("len(env.Questions) = %d, want 12", len(env.Questions))
	}

	// Verify 30-min profile scales down to 6 questions (2/2/2) with exact time budget.
	shortProfile := profile
	shortProfile.ExamDurationMins = 30
	shortExam := buildDeterministicFallbackExam(shortProfile.UserID, "exam-30m", shortProfile)
	if len(shortExam.Questions) != 6 || shortExam.DurationMins != 30 {
		t.Fatalf("30-min exam got %d questions and %d mins, want 6 and 30", len(shortExam.Questions), shortExam.DurationMins)
	}
	shortBudget := 0
	for _, q := range shortExam.Questions {
		shortBudget += q.TimeBudgetMins
	}
	if shortBudget != 30 {
		t.Errorf("30-min sum(TimeBudgetMins) = %d, want 30", shortBudget)
	}
}

func TestRunnerGradeExamFallbackStructuredAnswers(t *testing.T) {
	profile := testExamProfile()
	profile.ExamDurationMins = 90
	exam := buildDeterministicFallbackExam(profile.UserID, "exam-struct-90m", profile)

	sub := domain.ExamSubmission{
		ExamID: exam.ID,
		Answers: []domain.ExamAnswer{
			{
				QuestionID:      "q1",
				QuestionType:    domain.QuestionTypeMultipleChoice,
				SelectedOptions: []string{"opt-1"},
			},
			{
				QuestionID:   "q2",
				QuestionType: domain.QuestionTypeCoding,
				Code: "package exam\n\nimport \"errors\"\n\ntype MemoryStore struct { items map[string]string }\n" +
					"func (m *MemoryStore) Upsert(key, value string) error { if key == \"\" { return errors.New(\"empty key\") }; m.items[key] = value; return nil }\n" +
					"func (m *MemoryStore) Get(key string) (string, bool) { v, ok := m.items[key]; return v, ok }\n" +
					"// Uses idiomatic interfaces, struct composition, defensive validation, and explicit error return paths.",
			},
			{
				QuestionID:        "q3",
				QuestionType:      domain.QuestionTypeAudio,
				AudioDurationSecs: 95,
				AudioMimeType:     "audio/webm",
				AudioTranscript: "In Go, error handling differs from Python because functions return explicit errors as values instead of raising exceptions. " +
					"We wrap errors with context using fmt.Errorf and %w so callers can inspect sentinel or typed errors with errors.Is and errors.As, " +
					"preserving clear caller ownership and preventing silent error swallowing during partial failures.",
			},
			{
				QuestionID:      "q4",
				QuestionType:    domain.QuestionTypeMultipleChoice,
				SelectedOptions: []string{"opt-2"},
			},
		},
	}

	res := buildDeterministicFallbackExamResult("job-grade-struct", profile, exam, sub)
	if err := res.Validate(); err != nil {
		t.Fatalf("structured fallback ExamResult.Validate() error: %v", err)
	}

	fbByQ := make(map[string]domain.QuestionFeedback, len(res.QuestionFeedback))
	for _, fb := range res.QuestionFeedback {
		fbByQ[fb.QuestionID] = fb
	}

	for _, passedID := range []string{"q1", "q2", "q3"} {
		fb, ok := fbByQ[passedID]
		if !ok {
			t.Fatalf("missing feedback for %s", passedID)
		}
		if !fb.Passed || fb.Score < 75 {
			t.Errorf("expected structured answer %s to pass with score >= 75, got passed=%v score=%d (%s)", passedID, fb.Passed, fb.Score, fb.Feedback)
		}
	}
	if fb := fbByQ["q4"]; fb.Passed || fb.Score >= 45 {
		t.Errorf("expected distractor selection q4 to fail with score < 45, got passed=%v score=%d", fb.Passed, fb.Score)
	}
	if len(res.KnownConcepts) < 3 {
		t.Errorf("expected at least 3 KnownConcepts (q1, q2, q3), got %+v", res.KnownConcepts)
	}
	if len(res.MissingConcepts) < 1 {
		t.Errorf("expected distractor/unanswered questions in MissingConcepts, got %+v", res.MissingConcepts)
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

func TestScoreExamAnswerFallbackUntouchedStarterCode(t *testing.T) {
	q := domain.ExamQuestion{
		ID:           "q-code",
		Category:     domain.ExamCategoryCoding,
		QuestionType: domain.QuestionTypeCoding,
		Concept:      "Go Interfaces",
		Prompt:       "Implement an in-memory Store.",
		StarterCode:  "package exam\n\ntype Store interface {\n\tUpsert(key, value string) error\n\tGet(key string) (string, bool)\n}\n",
		Rubric:       "Implement Store with defensive validation and error returns.",
	}

	score, matched := scoreExamAnswerFallback(q, domain.ExamAnswer{
		QuestionID:   q.ID,
		QuestionType: domain.QuestionTypeCoding,
		Code:         "package exam\r\n\r\ntype Store interface {\r\n\tUpsert(key, value string) error\r\n\tGet(key string) (string, bool)\r\n}\r\n",
	})
	if score != 0 || matched != 0 {
		t.Fatalf("expected untouched starter code to score (0, 0), got (%d, %d)", score, matched)
	}
}

func TestScoreMultipleChoiceFallbackNonZeroAnswerAndMultiSelectPenalty(t *testing.T) {
	choices := []domain.ExamChoice{
		{ID: "opt-1", Label: "A", Text: "Linear scan"},
		{ID: "opt-2", Label: "B", Text: "Bubble sort"},
		{ID: "opt-3", Label: "C", Text: "Hash map + ring buffer"},
		{ID: "opt-4", Label: "D", Text: "Linked list"},
	}

	t.Run("explicit_correct_choice_opt_3", func(t *testing.T) {
		q := domain.ExamQuestion{
			ID:               "q-mc-c",
			Category:         domain.ExamCategoryAlgorithmic,
			QuestionType:     domain.QuestionTypeMultipleChoice,
			Concept:          "Data Structures",
			Prompt:           "Pick the O(1) structure.",
			Choices:          choices,
			CorrectChoiceIDs: []string{"opt-3"},
		}
		if score, _, ok := scoreMultipleChoiceFallback(q, domain.ExamAnswer{SelectedOptions: []string{"opt-3"}}); !ok || score != 100 {
			t.Errorf("selecting opt-3 = (%d, %v), want (100, true)", score, ok)
		}
		if score, _, ok := scoreMultipleChoiceFallback(q, domain.ExamAnswer{SelectedOptions: []string{"opt-1"}}); !ok || score != 0 {
			t.Errorf("selecting opt-1 = (%d, %v), want (0, true)", score, ok)
		}
	})

	t.Run("rubric_fallback_parses_opt_3_C", func(t *testing.T) {
		q := domain.ExamQuestion{
			ID:           "q-mc-rubric",
			Category:     domain.ExamCategoryAlgorithmic,
			QuestionType: domain.QuestionTypeMultipleChoice,
			Concept:      "Data Structures",
			Prompt:       "Pick the O(1) structure.",
			Choices:      choices,
			Rubric:       "Correct choice is opt-3 (C): hash map + ring buffer.",
		}
		if score, _, ok := scoreMultipleChoiceFallback(q, domain.ExamAnswer{SelectedOptions: []string{"opt-3"}}); !ok || score != 100 {
			t.Errorf("rubric opt-3 = (%d, %v), want (100, true)", score, ok)
		}
		if score, _, ok := scoreMultipleChoiceFallback(q, domain.ExamAnswer{SelectedOptions: []string{"opt-1"}}); !ok || score != 0 {
			t.Errorf("rubric opt-1 = (%d, %v), want (0, true)", score, ok)
		}
	})

	t.Run("multi_select_distractor_penalty", func(t *testing.T) {
		q := domain.ExamQuestion{
			ID:               "q-mc-multi",
			Category:         domain.ExamCategoryCoding,
			QuestionType:     domain.QuestionTypeMultipleChoice,
			Concept:          "Concurrency Testing",
			Prompt:           "Select all that apply.",
			Choices:          choices,
			CorrectChoiceIDs: []string{"opt-2", "opt-3"},
			RenderHints:      &domain.QuestionRenderHints{AllowMultiple: true},
		}
		// Exact match: 100
		if score, _, ok := scoreMultipleChoiceFallback(q, domain.ExamAnswer{SelectedOptions: []string{"opt-2", "opt-3"}}); !ok || score != 100 {
			t.Errorf("exact multi-select = (%d, %v), want (100, true)", score, ok)
		}
		// 2 correct + 1 wrong distractor -> (2-1)/2 = 50
		if score, _, ok := scoreMultipleChoiceFallback(q, domain.ExamAnswer{SelectedOptions: []string{"opt-2", "opt-3", "opt-4"}}); !ok || score != 50 {
			t.Errorf("2 correct + 1 wrong = (%d, %v), want (50, true)", score, ok)
		}
		// 1 correct + 1 wrong distractor -> (1-1)/2 = 0
		if score, _, ok := scoreMultipleChoiceFallback(q, domain.ExamAnswer{SelectedOptions: []string{"opt-2", "opt-1"}}); !ok || score != 0 {
			t.Errorf("1 correct + 1 wrong = (%d, %v), want (0, true)", score, ok)
		}
	})
}

func TestAssignTimeBudgetsMCQOnlyTerminates(t *testing.T) {
	questions := []domain.ExamQuestion{
		{ID: "q1", QuestionType: domain.QuestionTypeMultipleChoice},
		{ID: "q2", QuestionType: domain.QuestionTypeMultipleChoice},
		{ID: "q3", QuestionType: domain.QuestionTypeMultipleChoice},
	}
	assignTimeBudgets(questions, 30)
	total := 0
	for _, q := range questions {
		if q.TimeBudgetMins < 2 {
			t.Errorf("question %s TimeBudgetMins = %d, want >= 2", q.ID, q.TimeBudgetMins)
		}
		total += q.TimeBudgetMins
	}
	if total != 30 {
		t.Fatalf("MCQ-only sum(TimeBudgetMins) = %d, want 30", total)
	}
}

func TestFallbackExamResultPartialExcludedFromMissingAndWeightedAverage(t *testing.T) {
	profile := testExamProfile()
	exam := domain.DiagnosticExam{
		ID:             "exam-partial",
		TargetLanguage: "Go",
		Questions: []domain.ExamQuestion{
			{
				ID:               "q1",
				Category:         domain.ExamCategoryGeneral,
				QuestionType:     domain.QuestionTypeMultipleChoice,
				Concept:          "Partial Concept",
				Prompt:           "Select all that apply.",
				Choices:          []domain.ExamChoice{{ID: "opt-1", Label: "A", Text: "One"}, {ID: "opt-2", Label: "B", Text: "Two"}, {ID: "opt-3", Label: "C", Text: "Three"}},
				CorrectChoiceIDs: []string{"opt-1", "opt-2"},
				RenderHints:      &domain.QuestionRenderHints{AllowMultiple: true},
				Points:           10,
			},
			{
				ID:               "q2",
				Category:         domain.ExamCategoryGeneral,
				QuestionType:     domain.QuestionTypeMultipleChoice,
				Concept:          "Mastered Concept",
				Prompt:           "Pick A.",
				Choices:          []domain.ExamChoice{{ID: "opt-1", Label: "A", Text: "One"}, {ID: "opt-2", Label: "B", Text: "Two"}},
				CorrectChoiceIDs: []string{"opt-1"},
				Points:           30,
			},
		},
	}
	sub := domain.ExamSubmission{
		ExamID: exam.ID,
		Answers: []domain.ExamAnswer{
			{QuestionID: "q1", SelectedOptions: []string{"opt-1"}}, // 50 -> partial
			{QuestionID: "q2", SelectedOptions: []string{"opt-1"}}, // 100 -> mastered
		},
	}

	res := buildDeterministicFallbackExamResult("job-partial", profile, exam, sub)
	for _, c := range res.MissingConcepts {
		if c == "Partial Concept" {
			t.Fatalf("partial concept must not appear in MissingConcepts: %+v", res.MissingConcepts)
		}
	}
	for _, c := range res.KnownConcepts {
		if c == "Partial Concept" {
			t.Fatalf("partial concept must not appear in KnownConcepts: %+v", res.KnownConcepts)
		}
	}
	// Weighted overall: (50*10 + 100*30) / (10+30) = 3500 / 40 = 87
	if res.OverallScore != 87 {
		t.Errorf("OverallScore = %d, want 87 (points-weighted)", res.OverallScore)
	}
}

func TestRunnerGenerateExamBrokerArtifactStripsRubricAndCorrectChoiceIDs(t *testing.T) {
	mockBin := writeMockScript(t, `
cat <<'EOF' > output/00_exam.json
{
  "id": "exam-pub-1",
  "target_language": "Go",
  "summary": "Public envelope check",
  "questions": [
    {
      "id": "q1",
      "category": "general",
      "question_type": "multiple_choice",
      "concept": "Go Errors",
      "difficulty": "foundational",
      "prompt": "Which function checks sentinel errors?",
      "choices": [
        {"id": "opt-1", "label": "A", "text": "errors.Is"},
        {"id": "opt-2", "label": "B", "text": "panic"}
      ],
      "correct_choice_ids": ["opt-1"],
      "rubric": "SECRET_RUBRIC_TOKEN"
    }
  ]
}
EOF
`)
	broker := NewBroker()
	ch, unsub := broker.Subscribe("job-pub-check")
	defer unsub()

	runner := NewRunner(t.TempDir(), "", mockBin, 10*time.Second, broker)
	if _, usedFallback, err := runner.GenerateExam(context.Background(), "user-1", "job-pub-check", testExamProfile(), nil); err != nil || usedFallback {
		t.Fatalf("GenerateExam() err=%v usedFallback=%v", err, usedFallback)
	}

	events := drainEvents(ch)
	found := false
	for _, ev := range events {
		if ev.Type == domain.EventArtifact && ev.ArtifactName == ArtifactExam {
			found = true
			if strings.Contains(ev.Payload, "rubric") || strings.Contains(ev.Payload, "SECRET_RUBRIC_TOKEN") {
				t.Fatalf("EventArtifact leaked rubric: %s", ev.Payload)
			}
			if strings.Contains(ev.Payload, "correct_choice_ids") {
				t.Fatalf("EventArtifact leaked correct_choice_ids: %s", ev.Payload)
			}
		}
	}
	if !found {
		t.Fatal("expected EventArtifact for ArtifactExam")
	}

	// Also verify fallbackGenerateExam strips rubric & correct_choice_ids.
	failBin := writeMockScript(t, `exit 1`)
	chFB, unsubFB := broker.Subscribe("job-pub-fb")
	defer unsubFB()

	runnerFB := NewRunner(t.TempDir(), "", failBin, 5*time.Second, broker)
	if _, usedFallback, err := runnerFB.GenerateExam(context.Background(), "user-1", "job-pub-fb", testExamProfile(), nil); err != nil || !usedFallback {
		t.Fatalf("fallback GenerateExam() err=%v usedFallback=%v", err, usedFallback)
	}

	foundFB := false
	for _, ev := range drainEvents(chFB) {
		if ev.Type == domain.EventArtifact && ev.ArtifactName == ArtifactExam {
			foundFB = true
			if strings.Contains(ev.Payload, `"rubric"`) || strings.Contains(ev.Payload, "correct_choice_ids") {
				t.Fatalf("fallback EventArtifact leaked grading metadata: %s", ev.Payload)
			}
		}
	}
	if !foundFB {
		t.Fatal("expected fallback EventArtifact for ArtifactExam")
	}
}
