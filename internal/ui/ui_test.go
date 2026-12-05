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
		`href="/dashboard/path-101"`,
		"Concurrent Go Worker Pool",
	)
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
