package ui_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"athena/internal/domain"
	"athena/internal/ui"
)

func renderToString(t *testing.T, fn func(ctx context.Context, w *bytes.Buffer) error) string {
	t.Helper()
	var buf bytes.Buffer
	if err := fn(context.Background(), &buf); err != nil {
		t.Fatalf("render failed: %v", err)
	}
	return buf.String()
}

func assertContainsAll(t *testing.T, html string, substrings ...string) {
	t.Helper()
	for _, s := range substrings {
		if !strings.Contains(html, s) {
			t.Errorf("expected rendered HTML to contain %q\n--- HTML ---\n%s", s, html)
		}
	}
}

func TestLayout(t *testing.T) {
	html := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.Layout("Athena Test").Render(ctx, w)
	})
	assertContainsAll(t, html,
		"<title>Athena Test</title>",
		"https://cdn.tailwindcss.com",
		"https://unpkg.com/htmx.org@2.0.4",
		"https://unpkg.com/htmx-ext-sse@2.2.2/sse.js",
		`href="/"`,
		"Athena",
	)
}

func TestOnboardingPage(t *testing.T) {
	skills := []domain.SkillNode{
		{ID: 1, Name: "Python"},
		{ID: 2, Name: "Docker"},
	}
	paths := []domain.LearningPath{
		{
			ID:              "path-101",
			CapstoneProject: "Concurrent Go Worker Pool",
			TotalMins:       60,
			Steps: []domain.LearningStep{
				{ID: "s1", Order: 1, Title: "Goroutines", DurationMins: 20},
			},
		},
	}

	html := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.OnboardingPage(skills, paths).Render(ctx, w)
	})
	assertContainsAll(t, html,
		`hx-post="/api/paths/generate"`,
		`hx-target="#generation-area"`,
		`hx-swap="innerHTML"`,
		`id="generation-area"`,
		"Python",
		"Docker",
		`name="experience"`,
		`name="target_goal"`,
		`name="target_docs"`,
	)
	if strings.Contains(html, "Saved Assessments") || strings.Contains(html, `/dashboard/path-101`) {
		t.Fatalf("onboarding page should not render saved assessments or path links during onboarding")
	}
}

func TestLiveStreamPanelAndStreamFragments(t *testing.T) {
	panelHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.LiveStreamPanel("job-42", "path-99").Render(ctx, w)
	})
	assertContainsAll(t, panelHTML,
		`hx-ext="sse"`,
		`sse-connect="/api/jobs/job-42/stream"`,
		`sse-close="done"`,
		`<details open`,
		"Athena's Thought Process",
		`sse-swap="thought"`,
		`hx-swap="beforeend"`,
		`sse-swap="artifact"`,
		`sse-swap="error"`,
		`sse-swap="done"`,
		"path-99",
	)

	thoughtHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.ThoughtLine("Mapping Python asyncio to Go channels").Render(ctx, w)
	})
	assertContainsAll(t, thoughtHTML, "Mapping Python asyncio to Go channels")

	fallbackHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.ErrorBanner("agy timed out; using deterministic graph", true).Render(ctx, w)
	})
	assertContainsAll(t, fallbackHTML, "Deterministic Fallback Active", "agy timed out; using deterministic graph")

	errHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.ErrorBanner("unexpected failure", false).Render(ctx, w)
	})
	assertContainsAll(t, errHTML, "Generation Error", "unexpected failure")

	doneHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.StreamDoneBanner("path-99").Render(ctx, w)
	})
	assertContainsAll(t, doneHTML, `href="/dashboard/path-99"`, "Open Dashboard")
}

func TestGapSummaryCard(t *testing.T) {
	ga := domain.GapAnalysis{
		SkippedCount: 1,
		DiffCount:    1,
		LearnCount:   1,
		Items: []domain.ConceptDiff{
			{Concept: "HTTP REST", Status: domain.ConceptStatusSkip, MappedFrom: "FastAPI", Reason: "Already known", EstimatedMins: 0},
			{Concept: "Goroutines & Channels", Status: domain.ConceptStatusDiff, MappedFrom: "asyncio", Reason: "CSP vs event loop", EstimatedMins: 20},
			{Concept: "templ SSE", Status: domain.ConceptStatusLearn, Reason: "Net-new streaming template pattern", EstimatedMins: 15},
		},
	}

	html := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.GapSummaryCard("prof-7", ga).Render(ctx, w)
	})
	assertContainsAll(t, html,
		`id="gap-summary-card"`,
		"Skipped: 1",
		"Diff: 1",
		"Learn: 1",
		"Goroutines &amp; Channels",
		"from asyncio",
		"CSP vs event loop",
		`hx-delete="/api/profiles/prof-7/gaps?concept=Goroutines+%26+Channels"`,
		`hx-post="/api/profiles/prof-7/gaps"`,
		`hx-target="#gap-summary-card"`,
		`hx-swap="outerHTML"`,
	)
}

func TestLearningTimelineAndDashboard(t *testing.T) {
	profile := domain.SkillProfile{
		ID:           "prof-7",
		CurrentStack: []string{"Python", "PostgreSQL"},
		Experience:   "Senior Engineer (5+ yrs)",
		TargetGoal:   "Production Go Services",
	}
	ga := domain.GapAnalysis{
		LearnCount: 1,
		Items: []domain.ConceptDiff{
			{Concept: "Go Context", Status: domain.ConceptStatusLearn, Reason: "Cancellation propagation", EstimatedMins: 15},
		},
	}
	lp := domain.LearningPath{
		ID:              "path-7",
		ProfileID:       "prof-7",
		CapstoneProject: "Graceful Shutdown SSE Server",
		TotalMins:       35,
		Steps: []domain.LearningStep{
			{
				ID:              "step-1",
				Order:           1,
				Title:           "Context Cancellation",
				DurationMins:    15,
				Type:            domain.StepTypeDiff,
				MentalModelNote: "Think of context.Context as a cancellation token tree.",
				KataPrompt:      "Write a worker loop that exits on <-ctx.Done().",
				FeynmanQuestion: "Why should context.Context never be stored in a struct?",
				Status:          domain.StepPending,
			},
			{
				ID:              "step-2",
				Order:           2,
				Title:           "SSE Flusher Loop",
				DurationMins:    20,
				Type:            domain.StepTypeKata,
				Prerequisites:   []string{"step-1"},
				MentalModelNote: "Flush each frame after writing data: lines.",
				KataPrompt:      "Stream 3 events via http.Flusher.",
				FeynmanQuestion: "What happens if you omit X-Accel-Buffering: no?",
				Status:          domain.StepCompleted,
			},
		},
	}
	frictions := []domain.FrictionLog{
		{
			ID:        "fric-1",
			PathID:    "path-7",
			StepID:    "step-1",
			Blocker:   "Unclear when to call cancel()",
			Hint:      "Always defer cancel() right after context.WithTimeout.",
			CreatedAt: time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
		},
	}

	timelineHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.LearningTimeline(lp).Render(ctx, w)
	})
	assertContainsAll(t, timelineHTML,
		`id="learning-timeline"`,
		"Graceful Shutdown SSE Server",
		"35 mins total",
		"Context Cancellation",
		"Think of context.Context as a cancellation token tree.",
		"Write a worker loop that exits on &lt;-ctx.Done().",
		"Why should context.Context never be stored in a struct?",
		`hx-post="/api/paths/path-7/steps/step-1/status"`,
		`hx-post="/api/paths/path-7/reorder"`,
		`hx-target="#mentor-debate-drawer"`,
		`hx-post="/api/paths/path-7/steps/step-1/verify"`,
		`hx-target="#verify-result-step-1"`,
		`id="verify-result-step-1"`,
		`hx-post="/api/paths/path-7/steps/step-1/friction"`,
		`hx-target="#friction-list"`,
	)

	dashHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.DashboardPage(profile, ga, lp, lp.Steps[:1], frictions, "Fallback schedule applied").Render(ctx, w)
	})
	assertContainsAll(t, dashHTML,
		"Fallback schedule applied",
		"Production Go Services",
		`id="pre-standup-timer"`,
		"20:00",
		`hx-post="/api/paths/path-7/recalibrate"`,
		`id="mentor-debate-drawer"`,
		`id="gap-summary-card"`,
		`id="learning-timeline"`,
		`id="friction-list"`,
		"Unclear when to call cancel()",
		"Always defer cancel() right after context.WithTimeout.",
	)
}

func TestMentorDebateDrawerAndSkillTestCard(t *testing.T) {
	debateHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.MentorDebateDrawer("path-7", "step-2,step-1", domain.MentorDebateResult{
			Approved:       false,
			RiskLevel:      "high",
			Argument:       "Moving SSE Flusher before Context Cancellation risks leaking goroutines.",
			Compromise:     "Complete the 5-minute context cancel check first.",
			MissingPrereqs: []string{"step-1"},
		}).Render(ctx, w)
	})
	assertContainsAll(t, debateHTML,
		"Pushback",
		"Risk: high",
		"Moving SSE Flusher before Context Cancellation risks leaking goroutines.",
		"step-1",
		"Complete the 5-minute context cancel check first.",
		`hx-post="/api/paths/path-7/reorder"`,
		`name="order" value="step-2,step-1"`,
		`name="force" value="true"`,
		"Accept Risk &amp; Apply Reorder",
	)

	passHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.SkillTestCard(domain.SkillTestResult{
			Passed:   true,
			Feedback: "Clear and accurate explanation of request-scoped cancellation.",
			Hint:     "Try adding a 2s timeout next.",
		}).Render(ctx, w)
	})
	assertContainsAll(t, passHTML, "Passed", "Clear and accurate explanation")

	failHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.SkillTestCard(domain.SkillTestResult{
			Passed:   false,
			Feedback: "Missed the defer cancel() cleanup step.",
			Hint:     "Always defer cancel to avoid timer leaks.",
		}).Render(ctx, w)
	})
	assertContainsAll(t, failHTML, "Fail", "Missed the defer cancel() cleanup step.", "Always defer cancel to avoid timer leaks.")
}

func TestLayoutWithUserAndLoginPage(t *testing.T) {
	signedOutHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.LayoutWithUser("Athena Guest", nil).Render(ctx, w)
	})
	assertContainsAll(t, signedOutHTML,
		"<title>Athena Guest</title>",
		`href="/login"`,
		"Sign In",
	)

	user := &domain.User{
		ID:    "usr-1",
		Name:  "Ada Lovelace",
		Email: "ada@athena.dev",
	}
	signedInHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.LayoutWithUser("Athena Signed In", user).Render(ctx, w)
	})
	assertContainsAll(t, signedInHTML,
		"Ada Lovelace",
		"ada@athena.dev",
		`action="/auth/logout"`,
		"Sign Out",
	)

	googleLoginHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.LoginPage(true, true, "subscription", "").Render(ctx, w)
	})
	assertContainsAll(t, googleLoginHTML,
		`href="/auth/google/login"`,
		"Continue with Google",
		"Gemini AI access included with Google Sign-In",
		"Google Subscription",
		`action="/auth/demo"`,
		`name="name"`,
		`name="email"`,
		"Local / Demo Developer Sign-In",
	)

	fallbackLoginHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.LoginPage(false, false, "api_key", "Google OAuth callback failed").Render(ctx, w)
	})
	assertContainsAll(t, fallbackLoginHTML,
		"Gemini API Key",
		"Google OAuth callback failed",
		`action="/auth/demo"`,
		"Local / Demo Developer Sign-In",
	)
}

func TestOnboardingPageForUserAndExamStream(t *testing.T) {
	user := &domain.User{
		ID:    "usr-2",
		Name:  "Grace Hopper",
		Email: "grace@athena.dev",
	}
	skills := []domain.SkillNode{
		{ID: 1, Name: "Python"},
		{ID: 2, Name: "Go"},
		{ID: 3, Name: "Rust"},
	}

	html := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.OnboardingPageForUser(user, skills, nil).Render(ctx, w)
	})
	assertContainsAll(t, html,
		"Grace Hopper",
		"grace@athena.dev",
		`name="name"`,
		`name="email"`,
		`name="experience"`,
		`name="experience_years"`,
		`name="lang_exp_name"`,
		`name="lang_exp_years"`,
		`name="lang_exp_level"`,
		`id="add-lang-exp-btn"`,
		`name="exam_duration_mins"`,
		`name="focus_field"`,
		"Backend",
		"Data / ML",
		`name="industry"`,
		"FinTech",
		"AI / Developer Tools",
		`id="add-lang-modal"`,
		`name="custom_stack"`,
		`name="target_language"`,
		`id="target-language-options"`,
		`name="target_goal"`,
		`name="target_docs"`,
		`hx-post="/api/exams/generate"`,
		`hx-post="/api/paths/generate"`,
		`hx-target="#generation-area"`,
		`hx-swap="innerHTML"`,
		"Take AI Diagnostic Exam",
		"Skip Exam &amp; Generate Path Directly",
	)

	streamHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.ExamStreamPanel("job-88", "exam-55").Render(ctx, w)
	})
	assertContainsAll(t, streamHTML,
		`id="exam-stream-panel"`,
		`hx-ext="sse"`,
		`sse-connect="/api/jobs/job-88/stream"`,
		`sse-close="done"`,
		`sse-swap="thought"`,
		`sse-swap="artifact"`,
		`sse-swap="error"`,
		`sse-swap="done"`,
		"exam-55",
	)

	bannerHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.ExamReadyBanner("exam-55").Render(ctx, w)
	})
	assertContainsAll(t, bannerHTML,
		`href="/exams/exam-55"`,
		"Start Diagnostic Exam",
	)
}

func TestExamPageAndExamResultPage(t *testing.T) {
	user := &domain.User{
		ID:    "usr-3",
		Name:  "Linus Torvalds",
		Email: "linus@athena.dev",
	}
	profile := domain.SkillProfile{
		ID:             "prof-9",
		UserID:         "usr-3",
		Name:           "Linus Torvalds",
		Email:          "linus@athena.dev",
		FocusField:     "Backend",
		Industry:       "AI / Developer Tools",
		TargetLanguage: "Go",
		Experience:     "Staff / Principal Engineer (8+ yrs)",
		CurrentStack:   []string{"C", "Python"},
		TargetGoal:     "High-throughput Go services",
	}
	exam := domain.DiagnosticExam{
		ID:             "exam-77",
		ProfileID:      "prof-9",
		TargetLanguage: "Go",
		Summary:        "Evaluates concurrency, interfaces, and algorithmic reasoning in Go.",
		Questions: []domain.ExamQuestion{
			{
				ID:         "q1",
				Category:   domain.ExamCategoryGeneral,
				Concept:    "Go Interfaces",
				Difficulty: "foundational",
				Prompt:     "How are interfaces satisfied in Go?",
				Options:    []string{"Implicitly by implementing methods", "Explicitly with implements keyword"},
			},
			{
				ID:          "q2",
				Category:    domain.ExamCategoryCoding,
				Concept:     "Context Cancellation",
				Difficulty:  "intermediate",
				Prompt:      "Implement a worker loop that stops cleanly when ctx is cancelled.",
				StarterCode: "func run(ctx context.Context) error {\n\treturn nil\n}",
			},
			{
				ID:          "q3",
				Category:    domain.ExamCategoryAlgorithmic,
				Concept:     "Bounded Concurrency",
				Difficulty:  "advanced",
				Prompt:      "Design a bounded worker pool that preserves input order.",
				StarterCode: "func mapOrdered(inputs []int, workers int) []int {\n\treturn nil\n}",
			},
		},
	}

	examHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.ExamPage(user, profile, exam).Render(ctx, w)
	})
	assertContainsAll(t, examHTML,
		"Go Readiness Assessment",
		"Evaluates concurrency, interfaces, and algorithmic reasoning in Go.",
		`action="/api/exams/exam-77/submit"`,
		"General",
		"Coding",
		"Algorithmic",
		`name="choice_q1"`,
		`name="notes_q1"`,
		"Implicitly by implementing methods",
		`name="code_q2"`,
		"func run(ctx context.Context) error",
		`name="code_q3"`,
		"func mapOrdered(inputs []int, workers int) []int",
		"Submit Exam for AI Evaluation",
	)

	result := domain.ExamResult{
		ExamID:           "exam-77",
		ProfileID:        "prof-9",
		OverallScore:     78,
		ReadinessSummary: "Strong grasp of Go interfaces; needs practice with cancellation and bounded pools.",
		KnownConcepts:    []string{"Go Interfaces"},
		MissingConcepts:  []string{"Context Cancellation", "Bounded Concurrency"},
		RecommendedFocus: "Focus on context propagation and worker pool patterns.",
		ConceptMastery: []domain.ConceptMastery{
			{Concept: "Go Interfaces", Level: domain.MasteryMastered, Score: 100, Evidence: "Correctly identified implicit satisfaction."},
			{Concept: "Context Cancellation", Level: domain.MasteryPartial, Score: 65, Evidence: "Handled Done channel but missed timer cleanup."},
			{Concept: "Bounded Concurrency", Level: domain.MasteryMissing, Score: 30, Evidence: "Did not bound goroutine fan-out."},
		},
		QuestionFeedback: []domain.QuestionFeedback{
			{QuestionID: "q1", Concept: "Go Interfaces", Category: domain.ExamCategoryGeneral, Score: 100, Passed: true, Feedback: "Spot on."},
			{QuestionID: "q2", Concept: "Context Cancellation", Category: domain.ExamCategoryCoding, Score: 65, Passed: false, Feedback: "Add defer cancel() and check ctx.Err()."},
		},
	}

	resultHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.ExamResultPage(user, profile, exam, result, true).Render(ctx, w)
	})
	assertContainsAll(t, resultHTML,
		"Deterministic Fallback Grading Active",
		"78%",
		"Strong grasp of Go interfaces; needs practice with cancellation and bounded pools.",
		"What You Already Know (Will Skip)",
		"Go Interfaces",
		"Remaining Gaps to Master",
		"Context Cancellation",
		"Bounded Concurrency",
		"Mastered",
		"Partial",
		"Missing",
		"Correctly identified implicit satisfaction.",
		"Add defer cancel() and check ctx.Err().",
		"Generate My Tailored Learning Path",
		`hx-post="/api/exams/exam-77/plan"`,
		`hx-target="#plan-generation-area"`,
		`hx-swap="innerHTML show:#plan-generation-area:top"`,
		`id="plan-generation-area"`,
	)
}

func TestExamPage90MinMultiModal(t *testing.T) {
	user := &domain.User{
		ID:    "usr-90",
		Name:  "Margaret Hamilton",
		Email: "margaret@athena.dev",
	}
	profile := domain.SkillProfile{
		ID:               "prof-90",
		UserID:           "usr-90",
		TargetLanguage:   "Go",
		Experience:       "Senior Engineer (5+ yrs)",
		ExperienceYears:  7,
		ExamDurationMins: 90,
		FocusField:       "Backend",
		CurrentStack:     []string{"Python", "TypeScript"},
		TargetGoal:       "Distributed Go services",
	}
	exam := domain.DiagnosticExam{
		ID:             "exam-90",
		ProfileID:      "prof-90",
		TargetLanguage: "Go",
		DurationMins:   90,
		Summary:        "90-minute proctored assessment spanning MCQ, coding, and spoken architecture review.",
		Questions: []domain.ExamQuestion{
			{
				ID:             "q-mcq",
				Category:       domain.ExamCategoryGeneral,
				QuestionType:   domain.QuestionTypeMultipleChoice,
				Concept:        "Channel Semantics",
				Difficulty:     "intermediate",
				Prompt:         "What happens when you send to a nil channel in Go?",
				Points:         10,
				TimeBudgetMins: 5,
				Choices: []domain.ExamChoice{
					{ID: "c1", Label: "A", Text: "Blocks forever"},
					{ID: "c2", Label: "B", Text: "Panics immediately"},
				},
			},
			{
				ID:             "q-code",
				Category:       domain.ExamCategoryCoding,
				QuestionType:   domain.QuestionTypeCoding,
				Concept:        "Worker Pool",
				Difficulty:     "advanced",
				Prompt:         "Implement a context-aware worker pool with bounded concurrency.",
				StarterCode:    "func runPool(ctx context.Context, n int) error {\n\treturn nil\n}",
				Points:         25,
				TimeBudgetMins: 25,
				RenderHints: &domain.QuestionRenderHints{
					EditorLanguage: "go",
					Constraints:    []string{"Zero goroutine leaks on cancellation", "Standard library only"},
				},
			},
			{
				ID:             "q-audio",
				Category:       domain.ExamCategoryGeneral,
				QuestionType:   domain.QuestionTypeAudio,
				Concept:        "Scheduler & GMP Model",
				Difficulty:     "advanced",
				Prompt:         "Explain aloud how the Go runtime schedules goroutines across OS threads.",
				Points:         20,
				TimeBudgetMins: 10,
				RenderHints: &domain.QuestionRenderHints{
					MaxAudioSecs: 180,
				},
			},
		},
	}

	html := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.ExamPage(user, profile, exam).Render(ctx, w)
	})
	assertContainsAll(t, html,
		"90:00",
		`id="exam-countdown-timer"`,
		`data-duration-secs="5400"`,
		`id="exam-timer-toggle"`,
		`id="exam-answered-count"`,
		`id="exam-question-navigator"`,
		"Question Navigator",
		`data-nav-qid="q-mcq"`,
		`data-nav-qid="q-code"`,
		`data-nav-qid="q-audio"`,
		`name="choice_q-mcq"`,
		"Blocks forever",
		`name="code_q-code"`,
		"Zero goroutine leaks on cancellation",
		"func runPool(ctx context.Context, n int) error",
		`data-audio-recorder="q-audio"`,
		"Start Recording",
		"Stop Recording",
		`name="audio_transcript_q-audio"`,
		`name="audio_duration_q-audio"`,
		`name="audio_mime_q-audio"`,
		"00:00 / 03:00",
		"escSel",
		"Grading Exam...",
		"pagehide",
		`id="athena-mic-banner"`,
		`id="athena-mic-check-btn"`,
		`id="athena-mic-skip-btn"`,
		`id="athena-mic-device-select"`,
		`id="athena-mic-noise-toggle"`,
		`id="athena-mic-stt-toggle"`,
		`id="athena-mic-test-canvas"`,
		`data-audio-canvas="q-audio"`,
		`data-audio-signal="q-audio"`,
		"pickSupportedAudioMimeType",
		"stabilizeAudioStream",
		"devicechange",
		"htmx:beforeSwap",
		"Allow &amp; Test Microphone",
	)
}

func TestExamPageOmitsMicBannerWithoutAudioQuestions(t *testing.T) {
	exam := domain.DiagnosticExam{
		ID:             "exam-no-audio",
		TargetLanguage: "Go",
		DurationMins:   30,
		Questions: []domain.ExamQuestion{
			{
				ID:           "q1",
				QuestionType: domain.QuestionTypeMultipleChoice,
				Concept:      "Slices",
				Prompt:       "What does `append(s, 1)` return?",
				Choices: []domain.ExamChoice{
					{ID: "a", Label: "A", Text: "A new slice header referencing `s` or a reallocated array"},
				},
			},
		},
	}

	html := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.ExamPage(nil, domain.SkillProfile{TargetLanguage: "Go"}, exam).Render(ctx, w)
	})
	if strings.Contains(html, `id="athena-mic-banner"`) {
		t.Fatalf("expected exam without audio questions to omit mic permission banner")
	}
	assertContainsAll(t, html, "<code", "append(s, 1)")
}

func TestRichPromptFormattingAndXSSSafety(t *testing.T) {
	raw := "What does `array_map` output for this snippet?\n\n```php\n<?php\n$x = '<script>alert(1)</script>';\necho $x;\n```\n\nExplain `<b>why</b>`."
	html := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.RichPrompt(raw, true).Render(ctx, w)
	})

	assertContainsAll(t, html,
		`data-athena-code="true"`,
		`class="language-php`,
		`data-copy-code="true"`,
		"array_map",
		"&lt;script&gt;alert(1)&lt;/script&gt;",
		"&lt;b&gt;why&lt;/b&gt;",
	)
	if strings.Contains(html, "<script>alert(1)</script>") {
		t.Fatalf("expected script tag inside code block to be escaped, got raw script tag")
	}
	if strings.Contains(html, "<b>why</b>") {
		t.Fatalf("expected inline HTML inside backticks to be escaped")
	}

	// Unmatched code fence and trailing backtick should not panic or drop text.
	unclosed := "Check `unclosed and:\n```go\nfmt.Println(1)"
	unclosedHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.RichPrompt(unclosed, false).Render(ctx, w)
	})
	assertContainsAll(t, unclosedHTML, "Check `unclosed and:", "fmt.Println(1)", `class="language-go`)
}

func TestChapterStudyTestAndResultPages(t *testing.T) {
	user := &domain.User{ID: "u1", Name: "Ada Lovelace", Email: "ada@athena.dev"}
	profile := domain.SkillProfile{ID: "p1", UserID: "u1", TargetLanguage: "Go"}
	step := domain.LearningStep{
		ID:              "step-1",
		Order:           1,
		Title:           "Goroutines & Channels",
		DurationMins:    20,
		Type:            domain.StepTypeDiff,
		MentalModelNote: "In Python you use asyncio.Queue; in Go you use typed channels.",
		KataPrompt:      "Build a bounded worker pool using chan and context.Context.",
		FeynmanQuestion: "Why does sending to an unbuffered channel block without a receiver?",
		Status:          domain.StepPending,
		StudySections: []domain.ChapterSection{
			{
				ID:            "sec-1",
				Title:         "Buffered vs Unbuffered Channels",
				EstimatedMins: 7,
				Body:          "Use `make(chan int)` for synchronization.",
				SourceLang:    "python",
				SourceCode:    "q = asyncio.Queue()",
				TargetLang:    "go",
				TargetCode:    "ch := make(chan int)",
				Pitfall:       "Sending without a receiver causes a goroutine deadlock.",
			},
		},
		MasteryQuestions: []domain.ChapterQuestion{
			{
				ID:            "q1",
				Type:          domain.ChapterQuestionMCQ,
				Concept:       "Channel Semantics",
				Prompt:        "What happens on `ch <- 1` with no receiver?",
				Choices:       []domain.ExamChoice{{ID: "a", Label: "A", Text: "Blocks until received"}},
				CorrectChoice: "A",
				TimeLimitSecs: 45, // should clamp to 30s max
			},
			{
				ID:            "q2",
				Type:          domain.ChapterQuestionCoding,
				Concept:       "Worker Pool",
				Prompt:        "Implement a bounded worker pool.",
				CodeLang:      "go",
				StarterCode:   "func pool() {}",
				TimeLimitSecs: 300,
			},
		},
	}
	lp := domain.LearningPath{
		ID:              "path-1",
		ProfileID:       "p1",
		CapstoneProject: "Concurrent Go Worker Pool",
		TotalMins:       40,
		Steps:           []domain.LearningStep{step, {ID: "step-2", Order: 2, Title: "Context Cancellation", DurationMins: 20, Type: domain.StepTypeKata, Status: domain.StepPending}},
	}

	studyHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.ChapterStudyPage(user, profile, lp, step, 0, 2).Render(ctx, w)
	})
	assertContainsAll(t, studyHTML,
		`id="chapter-lockdown-hud"`,
		`id="chapter-study-timer"`,
		"20:00",
		"Lockdown Active",
		`id="chapter-focus-status"`,
		`id="chapter-fullscreen-btn"`,
		`id="chapter-fullscreen-gate"`,
		"Enter Full-Screen &amp; Begin Study",
		`id="chapter-exit-modal"`,
		"Leave Lockdown Study Session?",
		"Strict Sequential Mode",
		"Chapter 2: Context Cancellation",
		"Buffered vs Unbuffered Channels",
		"Key Pitfall to Watch",
		`href="/paths/path-1/chapters/step-1/test"`,
		"Start Timed Test",
		"Mark Studied &amp; Next Section",
	)

	testHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.ChapterTestPage(user, profile, lp, step, 0, 2).Render(ctx, w)
	})
	assertContainsAll(t, testHTML,
		`action="/api/paths/path-1/chapters/step-1/submit"`,
		`data-q-limit="30"`,
		`data-q-limit="300"`,
		"30s Max",
		"05:00 Adaptive",
		"Enter Full-Screen &amp; Start Test",
	)

	resHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.ChapterTestResultPage(user, profile, lp, step, domain.ChapterTestResult{
			PathID:      "path-1",
			StepID:      "step-1",
			ChapterNum:  1,
			Title:       "Goroutines & Channels",
			Score:       100,
			Passed:      true,
			PassedCount: 2,
			TotalCount:  2,
			NextStepID:  "step-2",
		}).Render(ctx, w)
	})
	assertContainsAll(t, resHTML,
		"100%",
		"Start Next 20-Min Chapter",
		`href="/paths/path-1/chapters/step-2"`,
	)

	failResHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.ChapterTestResultPage(user, profile, lp, step, domain.ChapterTestResult{
			PathID:      "path-1",
			StepID:      "step-1",
			ChapterNum:  1,
			Title:       "Goroutines & Channels",
			Score:       40,
			Passed:      false,
			PassedCount: 0,
			TotalCount:  2,
			NextStepID:  "step-2",
		}).Render(ctx, w)
	})
	assertContainsAll(t, failResHTML, "Next Chapter Locked", "Retake Timed Test")
	if strings.Contains(failResHTML, `href="/paths/path-1/chapters/step-2"`) {
		t.Fatalf("failed chapter result must not link to locked next chapter")
	}
}

func TestLearningTimelineLocksSubsequentChaptersUntilPreviousCompleted(t *testing.T) {
	lp := domain.LearningPath{
		ID:              "path-lock",
		CapstoneProject: "Concurrent Go Worker Pool",
		TotalMins:       40,
		Steps: []domain.LearningStep{
			{
				ID:              "step-1",
				Order:           1,
				Title:           "Goroutines",
				DurationMins:    20,
				Type:            domain.StepTypeKata,
				MentalModelNote: "m1",
				KataPrompt:      "k1",
				FeynmanQuestion: "f1",
				Status:          domain.StepPending,
			},
			{
				ID:              "step-2",
				Order:           2,
				Title:           "Channels",
				DurationMins:    20,
				Type:            domain.StepTypeKata,
				MentalModelNote: "m2",
				KataPrompt:      "k2",
				FeynmanQuestion: "f2",
				Status:          domain.StepPending,
			},
		},
	}

	lockedHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.LearningTimeline(lp).Render(ctx, w)
	})
	assertContainsAll(t, lockedHTML,
		`data-step-id="step-1" data-step-locked="false"`,
		`data-step-id="step-2" data-step-locked="true"`,
		`href="/paths/path-lock/chapters/step-1"`,
		"Finish Step 1 first",
		"Locked",
	)
	for _, forbidden := range []string{
		`href="/paths/path-lock/chapters/step-2"`,
		`href="/paths/path-lock/chapters/step-2/test"`,
		`hx-post="/api/paths/path-lock/steps/step-2/status"`,
		`hx-post="/api/paths/path-lock/steps/step-2/verify"`,
		`{"status":"skipped"}`,
	} {
		if strings.Contains(lockedHTML, forbidden) {
			t.Fatalf("locked timeline should not contain %q", forbidden)
		}
	}

	lp.Steps[0].Status = domain.StepCompleted
	unlockedHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.LearningTimeline(lp).Render(ctx, w)
	})
	assertContainsAll(t, unlockedHTML,
		`data-step-id="step-2" data-step-locked="false"`,
		`href="/paths/path-lock/chapters/step-2"`,
		`href="/paths/path-lock/chapters/step-2/test"`,
		"Review 20-Min Chapter",
	)
}

func TestLoginPageHidesDeveloperSignInWhenDisabled(t *testing.T) {
	googleOnlyHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.LoginPageWithOptions(true, true, false, "google_subscription", "", "").Render(ctx, w)
	})
	assertContainsAll(t, googleOnlyHTML,
		`id="google-signin-btn"`,
		"Continue with Google",
		"Gemini AI access included with Google Sign-In",
	)
	for _, forbidden := range []string{
		`id="demo-signin-form"`,
		`action="/auth/demo"`,
		"Local / Demo Developer Sign-In",
		"Developer Name",
	} {
		if strings.Contains(googleOnlyHTML, forbidden) {
			t.Fatalf("Google-only login page must not contain %q", forbidden)
		}
	}
}

func TestCertificatePageAndFinalExamMilestoneCard(t *testing.T) {
	cert := domain.Certificate{
		ID:                "cert-1",
		CredentialCode:    "ATH-2026-GO-8F3A9C",
		PathID:            "path-1",
		FinalExamID:       "final-1",
		RecipientName:     "Ada Lovelace",
		TargetLanguage:    "Go",
		TrackTitle:        "Production Go & Concurrent Systems Engineering",
		CapstoneProject:   "Graceful Shutdown SSE Worker Pool",
		DiagnosticScore:   48,
		FinalScore:        94,
		ChaptersCompleted: 6,
		TotalChapters:     6,
		MasteredConcepts:  []string{"Goroutines & Channels", "Context Cancellation"},
		Transcript: []domain.CompetencyDelta{
			{Concept: "Goroutines & Channels", DiagnosticScore: 40, FinalScore: 96, Level: domain.MasteryMastered},
		},
		IssuedAt: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
	}

	certHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.CertificatePage(nil, cert, "https://athena.dev/certificates/ATH-2026-GO-8F3A9C").Render(ctx, w)
	})
	assertContainsAll(t, certHTML,
		`id="athena-certificate-card"`,
		"ATHENA TECHNICAL CERTIFICATION",
		"Ada Lovelace",
		"Production Go &amp; Concurrent Systems Engineering",
		"Graceful Shutdown SSE Worker Pool",
		"CERTIFIED",
		"94%",
		"+46% Growth",
		"6 / 6 (100%)",
		"ATH-2026-GO-8F3A9C",
		"Verified Competency Transcript",
		"Copy Verification Link",
		"Print / Save PDF",
		"Share Credential",
	)

	// Final exam milestone card stays locked until 100% of steps are completed.
	lp := domain.LearningPath{
		ID:              "path-final",
		CapstoneProject: "SSE Worker Pool",
		TotalMins:       20,
		Steps: []domain.LearningStep{
			{ID: "step-1", Order: 1, Title: "Goroutines", DurationMins: 20, Type: domain.StepTypeKata, MentalModelNote: "m", KataPrompt: "k", FeynmanQuestion: "f", Status: domain.StepPending},
		},
	}
	lockedHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.LearningTimeline(lp).Render(ctx, w)
	})
	assertContainsAll(t, lockedHTML, `data-final-exam-locked="true"`, "Complete All Chapters First")

	lp.Steps[0].Status = domain.StepCompleted
	unlockedHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.LearningTimeline(lp).Render(ctx, w)
	})
	assertContainsAll(t, unlockedHTML, `data-final-exam-locked="false"`, `hx-post="/api/paths/path-final/final-exam"`, "Start 30-Min Final Exam")
}

func TestOnboardingLanguageExperienceOnStackStepWithLogos(t *testing.T) {
	skills := []domain.SkillNode{
		{ID: 1, Name: "Python"},
		{ID: 2, Name: "Go"},
		{ID: 3, Name: "TypeScript"},
		{ID: 4, Name: "Docker"},
	}
	html := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.OnboardingPage(skills, nil).Render(ctx, w)
	})

	step1Idx := strings.Index(html, `data-wizard-step="1"`)
	step2Idx := strings.Index(html, `data-wizard-step="2"`)
	step3Idx := strings.Index(html, `data-wizard-step="3"`)
	langRowsIdx := strings.Index(html, `id="lang-exp-rows"`)
	if step1Idx < 0 || step2Idx < 0 || step3Idx < 0 || langRowsIdx < 0 {
		t.Fatalf("expected all 3 wizard steps and lang-exp-rows in onboarding HTML")
	}
	if langRowsIdx < step2Idx || langRowsIdx > step3Idx {
		t.Fatalf("expected lang-exp-rows inside Step 2 (Current Stack), got indices step1=%d step2=%d langRows=%d step3=%d", step1Idx, step2Idx, langRowsIdx, step3Idx)
	}

	if strings.Contains(html, `id="skill-chip-grid"`) {
		t.Fatalf("did not expect redundant skill-chip-grid in Step 2 onboarding HTML")
	}

	assertContainsAll(t, html,
		`data-lang-logo-slot="true"`,
		`id="target-lang-logo-slot"`,
		`id="add-lang-modal"`,
		`id="lang-search-input"`,
		`id="lang-search-results"`,
		`id="lang-details-section"`,
		`id="confirm-add-lang-btn"`,
		`id="target-lang-quick-picks"`,
		`data-target-lang-pick="Go"`,
		`data-target-lang-pick="Rust"`,
		"Add Programming Language",
		"Add to Stack",
		`<svg viewBox="0 0 24 24"`,
		`#3776AB`,
		`#3178C6`,
	)

	// Verify Dashboard Hub track cards and Path Dashboard header render LanguageLogoTile.
	hubHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.DashboardHubPage(nil, []domain.TargetLanguageTrack{
			{ProfileID: "p-1", TargetLanguage: "Go", TargetGoal: "Concurrent HTTP services", PathID: "path-1"},
			{ProfileID: "p-2", TargetLanguage: "Rust", TargetGoal: "Async CLI", ExamID: "exam-2", ExamStatus: domain.ExamStatusPending},
		}).Render(ctx, w)
	})
	assertContainsAll(t, hubHTML,
		`data-lang-logo-tile="Go"`,
		`data-lang-logo-tile="Rust"`,
		`#00ADD8`,
		`#DEA584`,
	)

	dashHTML := renderToString(t, func(ctx context.Context, w *bytes.Buffer) error {
		return ui.DashboardPage(
			domain.SkillProfile{
				ID:             "p-1",
				Experience:     "Senior",
				CurrentStack:   []string{"Python", "Docker"},
				TargetLanguage: "Go",
				TargetGoal:     "Production Go HTTP service",
			},
			domain.GapAnalysis{},
			domain.LearningPath{ID: "path-1", CapstoneProject: "Go Service"},
			nil,
			nil,
			"",
		).Render(ctx, w)
	})
	assertContainsAll(t, dashHTML,
		`data-lang-logo-tile="Go"`,
		`#00ADD8`,
		`#3776AB`,
		`#2496ED`,
	)
}
