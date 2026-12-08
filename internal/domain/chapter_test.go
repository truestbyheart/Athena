package domain

import "testing"

func TestLearningPathSequentialLessonGating(t *testing.T) {
	lp := LearningPath{
		ID:              "path-seq",
		CapstoneProject: "Concurrent Worker Pool",
		Steps: []LearningStep{
			{ID: "step-1", Order: 1, Title: "Goroutines", DurationMins: 20, Type: StepTypeKata, KataPrompt: "p1", FeynmanQuestion: "f1", Status: StepPending},
			{ID: "step-2", Order: 2, Title: "Channels", DurationMins: 20, Type: StepTypeKata, KataPrompt: "p2", FeynmanQuestion: "f2", Status: StepPending},
			{ID: "step-3", Order: 3, Title: "Context", DurationMins: 20, Type: StepTypeCapstone, KataPrompt: "p3", FeynmanQuestion: "f3", Status: StepPending},
		},
	}

	// Step 0 is always unlocked.
	if unlocked, blocker := lp.IsStepIndexUnlocked(0); !unlocked || blocker != nil {
		t.Fatalf("expected step 0 unlocked with nil blocker, got unlocked=%v blocker=%v", unlocked, blocker)
	}
	if unlocked, blocker := lp.IsStepUnlocked("step-1"); !unlocked || blocker != nil {
		t.Fatalf("expected step-1 unlocked, got unlocked=%v blocker=%v", unlocked, blocker)
	}
	if got := lp.FirstIncompleteStepIndex(); got != 0 {
		t.Fatalf("expected FirstIncompleteStepIndex=0, got %d", got)
	}

	// Step 1 and Step 2 are blocked by step-1 while step-1 is pending.
	for _, id := range []string{"step-2", "step-3"} {
		unlocked, blocker := lp.IsStepUnlocked(id)
		if unlocked {
			t.Fatalf("expected %s to be locked while step-1 is pending", id)
		}
		if blocker == nil || blocker.ID != "step-1" {
			t.Fatalf("expected blocker=step-1 for %s, got %+v", id, blocker)
		}
	}

	// Skipping step-1 does NOT unlock step-2.
	lp.Steps[0].Status = StepSkipped
	if unlocked, blocker := lp.IsStepUnlocked("step-2"); unlocked || blocker == nil || blocker.ID != "step-1" {
		t.Fatalf("expected skipped step-1 to keep step-2 locked, got unlocked=%v blocker=%+v", unlocked, blocker)
	}

	// Completing step-1 unlocks step-2, while step-3 stays blocked by step-2.
	lp.Steps[0].Status = StepCompleted
	if unlocked, blocker := lp.IsStepUnlocked("step-2"); !unlocked || blocker != nil {
		t.Fatalf("expected step-2 unlocked after step-1 completed, got unlocked=%v blocker=%+v", unlocked, blocker)
	}
	if unlocked, blocker := lp.IsStepUnlocked("step-3"); unlocked || blocker == nil || blocker.ID != "step-2" {
		t.Fatalf("expected step-3 blocked by step-2, got unlocked=%v blocker=%+v", unlocked, blocker)
	}
	if got := lp.FirstIncompleteStepIndex(); got != 1 {
		t.Fatalf("expected FirstIncompleteStepIndex=1, got %d", got)
	}

	// Out-of-bounds and unknown IDs are never unlocked.
	if unlocked, _ := lp.IsStepIndexUnlocked(-1); unlocked {
		t.Fatalf("expected negative index locked")
	}
	if unlocked, _ := lp.IsStepIndexUnlocked(99); unlocked {
		t.Fatalf("expected out-of-bounds index locked")
	}
	if unlocked, _ := lp.IsStepUnlocked("does-not-exist"); unlocked {
		t.Fatalf("expected unknown step locked")
	}

	// Completing all steps unlocks everything and sets FirstIncompleteStepIndex=-1.
	lp.Steps[1].Status = StepCompleted
	lp.Steps[2].Status = StepCompleted
	if unlocked, blocker := lp.IsStepUnlocked("step-3"); !unlocked || blocker != nil {
		t.Fatalf("expected step-3 unlocked when all completed, got unlocked=%v blocker=%+v", unlocked, blocker)
	}
	if got := lp.FirstIncompleteStepIndex(); got != -1 {
		t.Fatalf("expected FirstIncompleteStepIndex=-1 when all completed, got %d", got)
	}
}
