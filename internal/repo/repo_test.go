package repo_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"athena/internal/domain"
	"athena/internal/repo"
)

func openTestRepo(t *testing.T) *repo.Repo {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "nested", "dir", "athena.db")
	r, err := repo.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("repo.Open failed: %v", err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Errorf("repo.Close failed: %v", err)
		}
	})
	return r
}

func sampleProfile(id string) domain.SkillProfile {
	return domain.SkillProfile{
		ID:           id,
		CurrentStack: []string{"TypeScript", "React", "Node.js"},
		SkillLevels:  map[string]string{"TypeScript": "senior", "React": "senior"},
		Experience:   "6 years full-stack web",
		TargetGoal:   "Build idiomatic Go services with SQLite and HTMX",
		TargetDocs:   "https://go.dev/doc/",
	}
}

func samplePath(id, profileID string) domain.LearningPath {
	return domain.LearningPath{
		ID:              id,
		ProfileID:       profileID,
		CapstoneProject: "Concurrent health-check dashboard",
		Steps: []domain.LearningStep{
			{
				ID:              "step-1",
				Order:           1,
				Title:           "Go net/http routing",
				DurationMins:    15,
				Type:            domain.StepTypeDiff,
				Prerequisites:   []string{},
				MentalModelNote: "ServeMux replaces Express routers.",
				KataPrompt:      "Register GET /items/{id}.",
				FeynmanQuestion: "How does Go 1.22 ServeMux match method patterns?",
				Status:          domain.StepPending,
			},
			{
				ID:              "step-2",
				Order:           2,
				Title:           "Context cancellation",
				DurationMins:    20,
				Type:            domain.StepTypeKata,
				Prerequisites:   []string{"step-1"},
				MentalModelNote: "context.Context is like AbortController.",
				KataPrompt:      "Propagate r.Context() to a DB query.",
				FeynmanQuestion: "Why should context.Context never be stored in a struct?",
				Status:          domain.StepPending,
			},
			{
				ID:              "step-3",
				Order:           3,
				Title:           "Table-driven tests",
				DurationMins:    10,
				Type:            domain.StepTypeTest,
				Prerequisites:   []string{"step-2"},
				MentalModelNote: "Subtests replace Jest describe/it blocks.",
				KataPrompt:      "Write a table-driven test with t.Run.",
				FeynmanQuestion: "What does t.Helper() improve in test output?",
				Status:          domain.StepPending,
			},
		},
	}
}

func TestOpen_EnablesWALAndForeignKeysAndIdempotentMigration(t *testing.T) {
	ctx := context.Background()
	r := openTestRepo(t)

	var journalMode string
	if err := r.DB().QueryRowContext(ctx, "PRAGMA journal_mode;").Scan(&journalMode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("expected WAL journal_mode, got %q", journalMode)
	}

	var fkEnabled int
	if err := r.DB().QueryRowContext(ctx, "PRAGMA foreign_keys;").Scan(&fkEnabled); err != nil {
		t.Fatalf("query foreign_keys: %v", err)
	}
	if fkEnabled != 1 {
		t.Fatalf("expected foreign_keys=1, got %d", fkEnabled)
	}

	// Re-running migration must be idempotent.
	if err := repo.Migrate(ctx, r.DB()); err != nil {
		t.Fatalf("idempotent migrate failed: %v", err)
	}

	// Foreign key enforcement: saving a gap analysis for a non-existent profile must fail.
	err := r.SaveGapAnalysis(ctx, "missing-profile", domain.GapAnalysis{
		Items: []domain.ConceptDiff{
			{Concept: "Goroutines", Status: domain.ConceptStatusLearn, Reason: "New concurrency model", EstimatedMins: 20},
		},
	})
	if err == nil {
		t.Fatalf("expected foreign key violation for missing profile, got nil")
	}
}

func TestProfileCRUD(t *testing.T) {
	ctx := context.Background()
	r := openTestRepo(t)

	p1 := sampleProfile("p1")
	p2 := sampleProfile("p2")
	p2.TargetGoal = "Build CLI tools in Go"
	p2.UpdatedAt = time.Now().UTC().Add(time.Minute)

	if err := r.SaveProfile(ctx, p1); err != nil {
		t.Fatalf("SaveProfile p1: %v", err)
	}
	if err := r.SaveProfile(ctx, p2); err != nil {
		t.Fatalf("SaveProfile p2: %v", err)
	}

	got, err := r.GetProfile(ctx, "p1")
	if err != nil {
		t.Fatalf("GetProfile p1: %v", err)
	}
	if got.TargetGoal != p1.TargetGoal || len(got.CurrentStack) != 3 || got.SkillLevels["React"] != "senior" {
		t.Fatalf("unexpected profile loaded: %+v", got)
	}

	// Update existing profile.
	p1.TargetGoal = "Updated Go goal"
	p1.UpdatedAt = time.Now().UTC().Add(2 * time.Minute)
	if err := r.SaveProfile(ctx, p1); err != nil {
		t.Fatalf("SaveProfile update p1: %v", err)
	}

	list, err := r.ListProfiles(ctx)
	if err != nil {
		t.Fatalf("ListProfiles: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 profiles, got %d", len(list))
	}
	if list[0].ID != "p1" || list[0].TargetGoal != "Updated Go goal" {
		t.Fatalf("expected p1 first after update, got %+v", list[0])
	}

	if _, err := r.GetProfile(ctx, "does-not-exist"); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestGapAnalysisAndAddRemoveSkills(t *testing.T) {
	ctx := context.Background()
	r := openTestRepo(t)

	if err := r.SaveProfile(ctx, sampleProfile("p1")); err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}

	initial := domain.GapAnalysis{
		Items: []domain.ConceptDiff{
			{Concept: "HTTP Routing", Status: domain.ConceptStatusDiff, MappedFrom: "Express", Reason: "ServeMux uses method patterns", EstimatedMins: 15},
			{Concept: "JSON Encoding", Status: domain.ConceptStatusSkip, MappedFrom: "JSON.stringify", Reason: "Familiar mental model", EstimatedMins: 0},
		},
	}
	if err := r.SaveGapAnalysis(ctx, "p1", initial); err != nil {
		t.Fatalf("SaveGapAnalysis: %v", err)
	}

	got, err := r.GetGapAnalysis(ctx, "p1")
	if err != nil {
		t.Fatalf("GetGapAnalysis: %v", err)
	}
	if got.DiffCount != 1 || got.SkippedCount != 1 || got.LearnCount != 0 {
		t.Fatalf("unexpected initial counts: %+v", got)
	}

	// Add a new manual skill.
	afterAdd, err := r.AddGapSkill(ctx, "p1", domain.ConceptDiff{
		Concept:       "Channels",
		Status:        domain.ConceptStatusLearn,
		Reason:        "Core Go synchronization primitive",
		EstimatedMins: 20,
		Manual:        true,
	})
	if err != nil {
		t.Fatalf("AddGapSkill: %v", err)
	}
	if afterAdd.LearnCount != 1 || len(afterAdd.Items) != 3 {
		t.Fatalf("unexpected afterAdd state: %+v", afterAdd)
	}

	// Remove skill case-insensitively.
	afterRemove, err := r.RemoveGapSkill(ctx, "p1", "channels")
	if err != nil {
		t.Fatalf("RemoveGapSkill: %v", err)
	}
	if afterRemove.LearnCount != 0 || len(afterRemove.Items) != 2 {
		t.Fatalf("unexpected afterRemove state: %+v", afterRemove)
	}

	// Removing non-existent skill returns ErrNotFound.
	if _, err := r.RemoveGapSkill(ctx, "p1", "nonexistent"); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("expected ErrNotFound removing missing skill, got %v", err)
	}
}

func TestLearningPathCRUDStatusUpdateAndReorder(t *testing.T) {
	ctx := context.Background()
	r := openTestRepo(t)

	if err := r.SaveProfile(ctx, sampleProfile("p1")); err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}

	lp := samplePath("path-1", "p1")
	if err := r.SavePath(ctx, lp); err != nil {
		t.Fatalf("SavePath: %v", err)
	}

	got, err := r.GetPath(ctx, "path-1")
	if err != nil {
		t.Fatalf("GetPath: %v", err)
	}
	if got.TotalMins != 45 || len(got.Steps) != 3 {
		t.Fatalf("unexpected path loaded: total=%d steps=%d", got.TotalMins, len(got.Steps))
	}

	// UpdateStepStatus -> skip step-2 (20 mins) should reduce TotalMins to 25.
	if err := r.UpdateStepStatus(ctx, "path-1", "step-2", domain.StepSkipped); err != nil {
		t.Fatalf("UpdateStepStatus: %v", err)
	}
	got, err = r.GetPath(ctx, "path-1")
	if err != nil {
		t.Fatalf("GetPath after status update: %v", err)
	}
	if got.TotalMins != 25 || got.Steps[1].Status != domain.StepSkipped {
		t.Fatalf("expected total 25 and step-2 skipped, got total=%d status=%s", got.TotalMins, got.Steps[1].Status)
	}

	// Reorder steps to [step-3, step-1, step-2].
	if err := r.ReorderSteps(ctx, "path-1", []string{"step-3", "step-1", "step-2"}); err != nil {
		t.Fatalf("ReorderSteps: %v", err)
	}
	got, err = r.GetPath(ctx, "path-1")
	if err != nil {
		t.Fatalf("GetPath after reorder: %v", err)
	}
	wantOrder := []string{"step-3", "step-1", "step-2"}
	for i, wantID := range wantOrder {
		if got.Steps[i].ID != wantID || got.Steps[i].Order != i+1 {
			t.Fatalf("step[%d]: expected (%s, order %d), got (%s, order %d)", i, wantID, i+1, got.Steps[i].ID, got.Steps[i].Order)
		}
	}

	// Reorder with invalid step list fails cleanly without mutating DB.
	if err := r.ReorderSteps(ctx, "path-1", []string{"step-3", "step-1"}); err == nil {
		t.Fatalf("expected error for incomplete reorder list")
	}

	// ListPaths includes steps.
	paths, err := r.ListPaths(ctx)
	if err != nil {
		t.Fatalf("ListPaths: %v", err)
	}
	if len(paths) != 1 || len(paths[0].Steps) != 3 {
		t.Fatalf("unexpected ListPaths result: %+v", paths)
	}
}

func TestFrictionLogsCRUD(t *testing.T) {
	ctx := context.Background()
	r := openTestRepo(t)

	lp := samplePath("path-1", "")
	if err := r.SavePath(ctx, lp); err != nil {
		t.Fatalf("SavePath without profile: %v", err)
	}

	t1 := time.Now().UTC().Add(-2 * time.Minute)
	t2 := time.Now().UTC()

	if err := r.SaveFrictionLog(ctx, domain.FrictionLog{
		ID:        "f1",
		PathID:    "path-1",
		StepID:    "step-1",
		Blocker:   "ServeMux wildcard conflict",
		Hint:      "Use specific method prefixes like GET /items/{id}.",
		CreatedAt: t1,
	}); err != nil {
		t.Fatalf("SaveFrictionLog f1: %v", err)
	}

	if err := r.SaveFrictionLog(ctx, domain.FrictionLog{
		ID:        "f2",
		PathID:    "path-1",
		StepID:    "step-2",
		Blocker:   "Context deadline exceeded immediately",
		Hint:      "Ensure defer cancel() runs after the query completes.",
		CreatedAt: t2,
	}); err != nil {
		t.Fatalf("SaveFrictionLog f2: %v", err)
	}

	logs, err := r.ListFrictionLogs(ctx, "path-1")
	if err != nil {
		t.Fatalf("ListFrictionLogs: %v", err)
	}
	if len(logs) != 2 {
		t.Fatalf("expected 2 friction logs, got %d", len(logs))
	}
	if logs[0].ID != "f2" || logs[1].ID != "f1" {
		t.Fatalf("expected newest-first order [f2, f1], got [%s, %s]", logs[0].ID, logs[1].ID)
	}
}

func TestSaveAndGetPathPersistsChapterStudySectionsAndMasteryQuestions(t *testing.T) {
	ctx := context.Background()
	r := openTestRepo(t)

	lp := samplePath("path-chapters", "")
	lp.Steps[0].StudySections = []domain.ChapterSection{
		{
			ID:            "sec-1",
			Title:         "Channels vs Queues",
			EstimatedMins: 7,
			Body:          "Use `make(chan int)`.",
			SourceLang:    "python",
			SourceCode:    "q = asyncio.Queue()",
			TargetLang:    "go",
			TargetCode:    "ch := make(chan int)",
			Pitfall:       "Avoid unbuffered deadlock.",
		},
	}
	lp.Steps[0].MasteryQuestions = []domain.ChapterQuestion{
		{
			ID:      "q1",
			Type:    domain.ChapterQuestionMCQ,
			Concept: "Channels",
			Prompt:  "What happens on unbuffered send?",
			Choices: []domain.ExamChoice{
				{ID: "a", Label: "A", Text: "Blocks until received"},
				{ID: "b", Label: "B", Text: "Panics"},
			},
			CorrectChoice: "A",
			TimeLimitSecs: 30,
			Explanation:   "Unbuffered channels synchronize sender and receiver.",
		},
	}

	if err := r.SavePath(ctx, lp); err != nil {
		t.Fatalf("SavePath with chapters: %v", err)
	}
	loaded, err := r.GetPath(ctx, "path-chapters")
	if err != nil {
		t.Fatalf("GetPath: %v", err)
	}
	if len(loaded.Steps) == 0 || len(loaded.Steps[0].StudySections) != 1 {
		t.Fatalf("expected 1 persisted StudySection, got %+v", loaded.Steps[0].StudySections)
	}
	if loaded.Steps[0].StudySections[0].Title != "Channels vs Queues" {
		t.Fatalf("unexpected study section title: %q", loaded.Steps[0].StudySections[0].Title)
	}
	if len(loaded.Steps[0].MasteryQuestions) != 1 || loaded.Steps[0].MasteryQuestions[0].CorrectChoice != "A" {
		t.Fatalf("expected 1 persisted MasteryQuestion with CorrectChoice A, got %+v", loaded.Steps[0].MasteryQuestions)
	}

	// Verify ListPaths also loads StudySections and MasteryQuestions.
	allPaths, err := r.ListPaths(ctx)
	if err != nil {
		t.Fatalf("ListPaths: %v", err)
	}
	if len(allPaths) != 1 || len(allPaths[0].Steps[0].MasteryQuestions) != 1 {
		t.Fatalf("expected ListPaths to include MasteryQuestions, got %+v", allPaths)
	}
}

func TestRecoverStaleGeneratingExams(t *testing.T) {
	ctx := context.Background()
	r := openTestRepo(t)

	if err := r.SaveExam(ctx, domain.DiagnosticExam{
		ID:             "exam-stale",
		TargetLanguage: "Go",
		DurationMins:   60,
		Status:         domain.ExamStatusGenerating,
		Questions:      []domain.ExamQuestion{},
	}); err != nil {
		t.Fatalf("SaveExam generating: %v", err)
	}

	n, err := r.RecoverStaleGeneratingExams(ctx)
	if err != nil {
		t.Fatalf("RecoverStaleGeneratingExams: %v", err)
	}
	if n != 1 {
		t.Fatalf("expected 1 recovered exam, got %d", n)
	}
	got, err := r.GetExam(ctx, "exam-stale")
	if err != nil {
		t.Fatalf("GetExam: %v", err)
	}
	if got.Status != domain.ExamStatusError {
		t.Fatalf("expected status error after recovery, got %q", got.Status)
	}
}

func TestReorderStepsRejectsMovingCompletedStep(t *testing.T) {
	ctx := context.Background()
	r := openTestRepo(t)

	if err := r.SaveProfile(ctx, sampleProfile("p-lock")); err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}
	lp := samplePath("path-lock", "p-lock")
	if err := r.SavePath(ctx, lp); err != nil {
		t.Fatalf("SavePath: %v", err)
	}
	if err := r.UpdateStepStatus(ctx, "path-lock", "step-1", domain.StepCompleted); err != nil {
		t.Fatalf("UpdateStepStatus step-1: %v", err)
	}

	// Moving completed step-1 out of index 0 must fail atomically with ErrCompletedStepLocked.
	if err := r.ReorderSteps(ctx, "path-lock", []string{"step-2", "step-1", "step-3"}); !errors.Is(err, repo.ErrCompletedStepLocked) {
		t.Fatalf("expected ErrCompletedStepLocked when moving completed step-1, got %v", err)
	}

	// Reordering only pending steps after completed step-1 must succeed.
	if err := r.ReorderSteps(ctx, "path-lock", []string{"step-1", "step-3", "step-2"}); err != nil {
		t.Fatalf("expected valid reorder of pending tail steps to succeed, got %v", err)
	}
}
