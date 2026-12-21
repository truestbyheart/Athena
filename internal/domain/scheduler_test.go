package domain

import (
	"strings"
	"testing"
)

func sampleLearningPath() LearningPath {
	lp := LearningPath{
		ID:              "path-go",
		ProfileID:       "prof-1",
		CapstoneProject: "Build a concurrent URL health checker",
		Steps: []LearningStep{
			{
				ID:              "s1",
				Order:           1,
				Title:           "Completed setup",
				DurationMins:    10,
				Type:            StepTypeDiff,
				Prerequisites:   []string{},
				MentalModelNote: "Go modules map to package.json.",
				KataPrompt:      "Init a Go module.",
				FeynmanQuestion: "How does go.mod track dependencies?",
				Status:          StepCompleted,
			},
			{
				ID:              "s2",
				Order:           2,
				Title:           "Slices vs JS arrays",
				DurationMins:    15,
				Type:            StepTypeDiff,
				Prerequisites:   []string{"s1"},
				MentalModelNote: "Slices are views over backing arrays.",
				KataPrompt:      "Append and slice a buffer.",
				FeynmanQuestion: "Why can append reallocate a slice?",
				Status:          StepPending,
			},
			{
				ID:              "s3",
				Order:           3,
				Title:           "Error values vs exceptions",
				DurationMins:    20,
				Type:            StepTypeDiff,
				Prerequisites:   []string{"s1"},
				MentalModelNote: "Errors are returned values.",
				KataPrompt:      "Wrap an error with %w.",
				FeynmanQuestion: "When should you use errors.Is?",
				Status:          StepPending,
			},
			{
				ID:              "s4",
				Order:           4,
				Title:           "Worker pool kata",
				DurationMins:    25,
				Type:            StepTypeKata,
				Prerequisites:   []string{"s2"},
				MentalModelNote: "Goroutines and channels coordinate fan-out.",
				KataPrompt:      "Implement a 4-worker pool.",
				FeynmanQuestion: "How do you avoid leaking goroutines?",
				Status:          StepPending,
			},
		},
	}
	lp.RecalculateTotalMins()
	return lp
}

func TestNextPreStandupSteps_DefaultBudget20Mins(t *testing.T) {
	lp := sampleLearningPath()
	lp.Steps[1].DurationMins = 10 // s2: 10 mins
	lp.Steps[2].DurationMins = 8  // s3: 8 mins (total 18 <= 20)
	lp.Steps[3].DurationMins = 15 // s4: would push to 33 > 20

	got := NextPreStandupSteps(lp, 0) // <= 0 defaults to 20
	if len(got) != 2 {
		t.Fatalf("expected 2 steps fitting default 20-min budget, got %d", len(got))
	}
	if got[0].ID != "s2" || got[1].ID != "s3" {
		t.Fatalf("unexpected step selection: [%s, %s]", got[0].ID, got[1].ID)
	}
}

func TestNextPreStandupSteps_IncludesInProgressAndAtLeastOneWhenExceedingBudget(t *testing.T) {
	lp := sampleLearningPath()
	lp.Steps[1].Status = StepInProgress
	lp.Steps[1].DurationMins = 25 // exceeds 20-min budget

	got := NextPreStandupSteps(lp, 20)
	if len(got) != 1 {
		t.Fatalf("expected at least 1 step even when first exceeds budget, got %d", len(got))
	}
	if got[0].ID != "s2" {
		t.Fatalf("expected in-progress step s2, got %s", got[0].ID)
	}
}

func TestNextPreStandupSteps_AllDoneReturnsEmpty(t *testing.T) {
	lp := sampleLearningPath()
	for i := range lp.Steps {
		lp.Steps[i].Status = StepCompleted
	}
	if got := NextPreStandupSteps(lp, 20); len(got) != 0 {
		t.Fatalf("expected 0 steps when all completed, got %d", len(got))
	}
}

func TestRecalibratePath_ZeroMissedDays(t *testing.T) {
	lp := sampleLearningPath()
	origTotal := lp.TotalMins

	got, summary := RecalibratePath(lp, 0)
	if len(got.Steps) != len(lp.Steps) {
		t.Fatalf("expected %d steps, got %d", len(lp.Steps), len(got.Steps))
	}
	if got.TotalMins != origTotal {
		t.Fatalf("expected TotalMins %d, got %d", origTotal, got.TotalMins)
	}
	if !strings.Contains(strings.ToLower(summary), "on track") {
		t.Fatalf("expected on-track summary, got %q", summary)
	}
}

func TestRecalibratePath_OneMissedDayInsertsRefreshOnce(t *testing.T) {
	lp := sampleLearningPath()

	got, summary := RecalibratePath(lp, 1)
	if err := got.Validate(); err != nil {
		t.Fatalf("recalibrated path invalid: %v", err)
	}
	if len(got.Steps) != len(lp.Steps)+1 {
		t.Fatalf("expected 1 inserted refresh step (%d total), got %d", len(lp.Steps)+1, len(got.Steps))
	}
	// Completed step s1 remains at index 0; refresh primer is inserted at index 1.
	if got.Steps[0].ID != "s1" || got.Steps[1].Type != StepTypeRefresh || got.Steps[1].DurationMins != 5 {
		t.Fatalf("expected 5-min refresh primer at index 1, got %+v", got.Steps[1])
	}
	for i, step := range got.Steps {
		if step.Order != i+1 {
			t.Fatalf("expected step %s order %d, got %d", step.ID, i+1, step.Order)
		}
	}
	if got.TotalMins != lp.TotalMins+5 {
		t.Fatalf("expected TotalMins %d, got %d", lp.TotalMins+5, got.TotalMins)
	}
	if !strings.Contains(strings.ToLower(summary), "refresh") {
		t.Fatalf("expected refresh mention in summary, got %q", summary)
	}

	// Calling RecalibratePath again while refresh primer is still pending should not duplicate it.
	again, _ := RecalibratePath(got, 1)
	if len(again.Steps) != len(got.Steps) {
		t.Fatalf("expected no duplicate refresh step, got %d vs %d", len(again.Steps), len(got.Steps))
	}
}

func TestRecalibratePath_TwoMissedDaysCompressesDiffs(t *testing.T) {
	lp := sampleLearningPath()

	got, summary := RecalibratePath(lp, 2)
	if err := got.Validate(); err != nil {
		t.Fatalf("recalibrated path invalid: %v", err)
	}

	// s2 (15 -> 10), s3 (20 -> 15), s4 kata unchanged (25), s1 completed unchanged (10), refresh (5)
	byID := map[string]LearningStep{}
	for _, s := range got.Steps {
		byID[s.ID] = s
	}
	if byID["s2"].DurationMins != 10 {
		t.Fatalf("expected s2 trimmed from 15 to 10, got %d", byID["s2"].DurationMins)
	}
	if byID["s3"].DurationMins != 15 {
		t.Fatalf("expected s3 trimmed from 20 to 15, got %d", byID["s3"].DurationMins)
	}
	if byID["s4"].DurationMins != 25 {
		t.Fatalf("expected kata s4 unchanged at 25, got %d", byID["s4"].DurationMins)
	}
	if got.TotalMins != 10+5+10+15+25 {
		t.Fatalf("expected TotalMins 65, got %d", got.TotalMins)
	}
	if !strings.Contains(strings.ToLower(summary), "compressed") {
		t.Fatalf("expected compressed mention in summary, got %q", summary)
	}
}

func TestRecalibratePath_FiveMissedDaysFastTracksLowPriorityDiffsWithoutBlockingGate(t *testing.T) {
	lp := sampleLearningPath()

	got, summary := RecalibratePath(lp, 5)
	if err := got.Validate(); err != nil {
		t.Fatalf("recalibrated path invalid: %v", err)
	}

	byID := map[string]LearningStep{}
	for _, s := range got.Steps {
		if s.Status == StepSkipped {
			t.Fatalf("step %s must not be marked skipped (would block sequential progression gate)", s.ID)
		}
		byID[s.ID] = s
	}
	// s2 is a prerequisite of s4 -> trimmed to 10 mins and remains pending.
	if byID["s2"].Status != StepPending || byID["s2"].DurationMins != 10 {
		t.Fatalf("expected prerequisite diff s2 pending at 10 mins, got status=%s mins=%d", byID["s2"].Status, byID["s2"].DurationMins)
	}
	// s3 is NOT a prerequisite of any active step -> fast-tracked to 5 mins and remains pending.
	if byID["s3"].Status != StepPending || byID["s3"].DurationMins != 5 {
		t.Fatalf("expected low-priority diff s3 fast-tracked to pending 5 mins, got status=%s mins=%d", byID["s3"].Status, byID["s3"].DurationMins)
	}
	// TotalMins includes fast-tracked s3: s1(10) + refresh(5) + s2(10) + s3(5) + s4(25) = 55.
	if got.TotalMins != 55 {
		t.Fatalf("expected TotalMins 55, got %d", got.TotalMins)
	}
	if !strings.Contains(strings.ToLower(summary), "fast-tracked") {
		t.Fatalf("expected fast-tracked mention in summary, got %q", summary)
	}

	// Sequential progression gate: completing all steps before s4 must unlock s4.
	for i := range got.Steps {
		if got.Steps[i].ID == "s4" {
			break
		}
		got.Steps[i].Status = StepCompleted
	}
	if unlocked, blocker := got.IsStepUnlocked("s4"); !unlocked || blocker != nil {
		t.Fatalf("expected s4 unlocked after completing prior recalibrated steps, got unlocked=%v blocker=%+v", unlocked, blocker)
	}
}

func TestSyncUnfinishedStepsWithGaps_PreservesCompletedAndSyncsEdits(t *testing.T) {
	lp := sampleLearningPath()
	profile := SkillProfile{
		CurrentStack: []string{"Python", "FastAPI"},
		TargetGoal:   "Build a concurrent Go HTTP service",
	}
	gaps := GapAnalysis{
		Items: []ConceptDiff{
			{Concept: "Slices", Status: ConceptStatusDiff, MappedFrom: "Python lists", Reason: "Backing array views", EstimatedMins: 15},
			{Concept: "context.Context", Status: ConceptStatusLearn, Reason: "Cancellation across goroutines", EstimatedMins: 20},
		},
	}

	synced := SyncUnfinishedStepsWithGaps(lp, profile, gaps)
	if err := synced.ValidatePrerequisiteOrder(); err != nil {
		t.Fatalf("synced path failed prerequisite order validation: %v", err)
	}
	if err := synced.ValidateGapCoverage(gaps); err != nil {
		t.Fatalf("synced path failed gap coverage validation: %v", err)
	}

	if synced.Steps[0].ID != "s1" || synced.Steps[0].Status != StepCompleted {
		t.Fatalf("expected completed s1 preserved at index 0, got %+v", synced.Steps[0])
	}
	foundS2, foundContext, foundS3 := false, false, false
	for _, st := range synced.Steps {
		if st.ID == "s2" {
			foundS2 = true
		}
		if strings.Contains(strings.ToLower(st.Title), "context.context") {
			foundContext = true
		}
		if st.ID == "s3" {
			foundS3 = true
		}
	}
	if !foundS2 {
		t.Fatalf("expected existing unfinished Slices step s2 to be preserved")
	}
	if !foundContext {
		t.Fatalf("expected newly added learn concept context.Context to appear in synced roadmap")
	}
	if foundS3 {
		t.Fatalf("expected removed gap concept step s3 to be dropped from unfinished steps")
	}
}

func TestEstimatedDaysRemaining(t *testing.T) {
	lp := sampleLearningPath()
	// Remaining steps: s2(15) + s3(20) + s4(25) = 60 mins -> ceil(60/20) = 3 days.
	if got := EstimatedDaysRemaining(lp, DefaultPreStandupBudgetMins); got != 3 {
		t.Fatalf("EstimatedDaysRemaining(60m, 20m) = %d, want 3", got)
	}
	// Non-exact division: 60 mins at 25m/day -> ceil(60/25) = 3 days.
	if got := EstimatedDaysRemaining(lp, 25); got != 3 {
		t.Fatalf("EstimatedDaysRemaining(60m, 25m) = %d, want 3", got)
	}
	// Budget <= 0 falls back to DefaultPreStandupBudgetMins (20).
	if got := EstimatedDaysRemaining(lp, 0); got != 3 {
		t.Fatalf("EstimatedDaysRemaining(60m, 0) = %d, want 3", got)
	}
	// All completed -> 0 days.
	for i := range lp.Steps {
		lp.Steps[i].Status = StepCompleted
	}
	if got := EstimatedDaysRemaining(lp, DefaultPreStandupBudgetMins); got != 0 {
		t.Fatalf("EstimatedDaysRemaining(all completed) = %d, want 0", got)
	}
}
