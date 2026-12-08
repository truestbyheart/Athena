package domain

import "testing"

func TestSkillProfileValidate(t *testing.T) {
	valid := SkillProfile{
		CurrentStack: []string{"TypeScript", "Node.js"},
		Experience:   "5 years backend",
		TargetGoal:   "Build production Go microservices",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid profile, got %v", err)
	}

	cases := []struct {
		name    string
		profile SkillProfile
	}{
		{"empty stack", SkillProfile{Experience: "3y", TargetGoal: "Go"}},
		{"empty experience", SkillProfile{CurrentStack: []string{"Python"}, TargetGoal: "Go"}},
		{"empty target", SkillProfile{CurrentStack: []string{"Python"}, Experience: "3y"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.profile.Validate(); err == nil {
				t.Errorf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestGapAnalysisAddRemoveAndCounts(t *testing.T) {
	ga := GapAnalysis{
		Items: []ConceptDiff{
			{Concept: "HTTP Routing", Status: ConceptStatusSkip, Reason: "Known from Node.js", EstimatedMins: 0},
			{Concept: "Goroutines", Status: ConceptStatusDiff, MappedFrom: "JS async/await", Reason: "CSP concurrency model", EstimatedMins: 20},
		},
	}
	ga.RecalculateCounts()
	if ga.SkippedCount != 1 || ga.DiffCount != 1 || ga.LearnCount != 0 {
		t.Fatalf("unexpected counts: %+v", ga)
	}

	if err := ga.AddSkill(ConceptDiff{
		Concept:       "Channels & Select",
		Status:        ConceptStatusLearn,
		Reason:        "Net-new Go synchronization primitive",
		EstimatedMins: 20,
		Manual:        true,
	}); err != nil {
		t.Fatalf("AddSkill failed: %v", err)
	}
	if ga.LearnCount != 1 || len(ga.Items) != 3 {
		t.Fatalf("expected LearnCount=1 and 3 items, got %+v", ga)
	}

	if !ga.RemoveSkill("http routing") {
		t.Fatal("expected case-insensitive RemoveSkill to succeed")
	}
	if ga.SkippedCount != 0 || len(ga.Items) != 2 {
		t.Fatalf("expected SkippedCount=0 and 2 items after remove, got %+v", ga)
	}
}

func TestLearningPathValidate(t *testing.T) {
	lp := LearningPath{
		ID:              "path-1",
		CapstoneProject: "Concurrent URL Health Checker",
		Steps: []LearningStep{
			{
				ID:              "step-1",
				Order:           1,
				Title:           "Go Error Wrapping vs Try/Catch",
				DurationMins:    15,
				Type:            StepTypeDiff,
				KataPrompt:      "Refactor panic-based parser to return wrapped errors.",
				FeynmanQuestion: "Why does Go prefer explicit error returns over exceptions?",
				Status:          StepPending,
			},
			{
				ID:              "step-2",
				Order:           2,
				Title:           "Worker Pool with Context Cancellation",
				DurationMins:    20,
				Type:            StepTypeKata,
				Prerequisites:   []string{"step-1"},
				KataPrompt:      "Implement a bounded worker pool that exits on ctx.Done().",
				FeynmanQuestion: "How does context cancellation prevent goroutine leaks?",
				Status:          StepPending,
			},
		},
	}
	if err := lp.Validate(); err != nil {
		t.Fatalf("expected valid path, got %v", err)
	}
	lp.RecalculateTotalMins()
	if lp.TotalMins != 35 {
		t.Errorf("TotalMins = %d, want 35", lp.TotalMins)
	}

	// Duration > 25 should fail
	bad := lp
	bad.Steps = append([]LearningStep(nil), lp.Steps...)
	bad.Steps[0].DurationMins = 40
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for duration > 25")
	}

	// Duplicate step ID should fail
	dup := lp
	dup.Steps = append([]LearningStep(nil), lp.Steps...)
	dup.Steps[1].ID = "step-1"
	if err := dup.Validate(); err == nil {
		t.Fatal("expected error for duplicate step id")
	}

	// Unknown prerequisite should fail Validate()
	unknownPrereq := lp
	unknownPrereq.Steps = append([]LearningStep(nil), lp.Steps...)
	unknownPrereq.Steps[1].Prerequisites = []string{"missing-step"}
	if err := unknownPrereq.Validate(); err == nil {
		t.Fatal("expected error for unknown prerequisite id")
	}

	// Self-prerequisite should fail Validate()
	selfPrereq := lp
	selfPrereq.Steps = append([]LearningStep(nil), lp.Steps...)
	selfPrereq.Steps[0].Prerequisites = []string{"step-1"}
	if err := selfPrereq.Validate(); err == nil {
		t.Fatal("expected error for self-dependency prerequisite")
	}

	// Forward prerequisite should fail ValidatePrerequisiteOrder()
	forward := lp
	forward.Steps = append([]LearningStep(nil), lp.Steps...)
	forward.Steps[0].Prerequisites = []string{"step-2"}
	if err := forward.ValidatePrerequisiteOrder(); err == nil {
		t.Fatal("expected error for forward prerequisite reference")
	}

	// Inverted step.Order values must also fail ValidatePrerequisiteOrder()
	invertedOrder := lp
	invertedOrder.Steps = append([]LearningStep(nil), lp.Steps...)
	invertedOrder.Steps[0].Order = 2
	invertedOrder.Steps[1].Order = 1
	if err := invertedOrder.ValidatePrerequisiteOrder(); err == nil {
		t.Fatal("expected error when prerequisite has higher Order than dependent step")
	}

	// Whole-term boundary matching: "AI" must not falsely match "explain", and "Go Map" must not match "maps"
	boundaryGaps := GapAnalysis{
		Items: []ConceptDiff{
			{Concept: "AI", Status: ConceptStatusLearn, Reason: "LLM integration", EstimatedMins: 20},
		},
	}
	if err := lp.ValidateGapCoverage(boundaryGaps); err == nil {
		t.Fatal("expected whole-term boundary matching so 'AI' does not match 'explain'")
	}

	// Gap coverage should pass when all learn concepts are covered and fail when missing
	coveredGaps := GapAnalysis{
		Items: []ConceptDiff{
			{Concept: "Context Cancellation", Status: ConceptStatusLearn, Reason: "Required for goroutines", EstimatedMins: 20},
			{Concept: "Python", Status: ConceptStatusSkip, Reason: "Already known"},
		},
	}
	if err := lp.ValidateGapCoverage(coveredGaps); err != nil {
		t.Fatalf("expected covered gaps to validate, got %v", err)
	}
	uncoveredGaps := GapAnalysis{
		Items: []ConceptDiff{
			{Concept: "Context Cancellation", Status: ConceptStatusLearn, Reason: "Required for goroutines", EstimatedMins: 20},
			{Concept: "gRPC Streaming", Status: ConceptStatusLearn, Reason: "Needed for microservice", EstimatedMins: 20},
		},
	}
	if err := lp.ValidateGapCoverage(uncoveredGaps); err == nil {
		t.Fatal("expected error when a learn concept is missing from learning path")
	}
}
