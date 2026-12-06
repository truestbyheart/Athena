package repo_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"athena/internal/domain"
	"athena/internal/repo"
)

func TestMigrate_LegacyProfilesUpgradePreservesData(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")

	// Simulate an existing v1 SQLite database before the 6 extended profile columns existed.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}
	legacySchema := `
CREATE TABLE profiles (
	id TEXT PRIMARY KEY,
	current_stack_json TEXT NOT NULL,
	skill_levels_json TEXT NOT NULL DEFAULT '{}',
	experience TEXT NOT NULL,
	target_goal TEXT NOT NULL,
	target_docs TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
`
	if _, err := rawDB.ExecContext(ctx, legacySchema); err != nil {
		t.Fatalf("create legacy profiles table: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := rawDB.ExecContext(
		ctx,
		`INSERT INTO profiles (id, current_stack_json, skill_levels_json, experience, target_goal, target_docs, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?);`,
		"legacy-p1", `["Python","Django"]`, `{"Python":"senior"}`, "5 years backend", "Learn Go", "", now, now,
	); err != nil {
		t.Fatalf("insert legacy profile: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	// Open with repo.Open (which runs Migrate) and verify legacy data survived.
	r, err := repo.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("repo.Open on legacy db: %v", err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Errorf("repo.Close: %v", err)
		}
	})

	// Running Migrate a second time must be idempotent.
	if err := repo.Migrate(ctx, r.DB()); err != nil {
		t.Fatalf("second Migrate failed: %v", err)
	}

	legacy, err := r.GetProfile(ctx, "legacy-p1")
	if err != nil {
		t.Fatalf("GetProfile legacy-p1: %v", err)
	}
	if legacy.TargetGoal != "Learn Go" || len(legacy.CurrentStack) != 2 {
		t.Fatalf("legacy profile data corrupted: %+v", legacy)
	}

	// Save a v2 profile with all 6 extended columns populated.
	v2 := sampleProfile("v2-p1")
	v2.UserID = "user-1"
	v2.Name = "Ada Lovelace"
	v2.Email = "ada@example.com"
	v2.FocusField = "Distributed Systems"
	v2.Industry = "FinTech"
	v2.TargetLanguage = "Go"
	v2.UpdatedAt = time.Now().UTC().Add(time.Minute)

	if err := r.SaveProfile(ctx, v2); err != nil {
		t.Fatalf("SaveProfile v2: %v", err)
	}

	got, err := r.GetProfile(ctx, "v2-p1")
	if err != nil {
		t.Fatalf("GetProfile v2-p1: %v", err)
	}
	if got.UserID != "user-1" || got.Name != "Ada Lovelace" || got.Email != "ada@example.com" ||
		got.FocusField != "Distributed Systems" || got.Industry != "FinTech" || got.TargetLanguage != "Go" {
		t.Fatalf("extended profile fields did not round-trip: %+v", got)
	}

	all, err := r.ListProfiles(ctx)
	if err != nil {
		t.Fatalf("ListProfiles: %v", err)
	}
	if len(all) != 2 || all[0].ID != "v2-p1" || all[0].TargetLanguage != "Go" {
		t.Fatalf("unexpected ListProfiles after upgrade: %+v", all)
	}
}

func TestUserUpsertAndLookup(t *testing.T) {
	ctx := context.Background()
	r := openTestRepo(t)

	initial, err := r.UpsertUser(ctx, domain.User{
		ID:           "user-1",
		GoogleSub:    "sub-abc",
		Name:         "Grace Hopper",
		Email:        "Grace@Example.COM",
		AvatarURL:    "https://example.com/grace.png",
		GeminiAccess: true,
	})
	if err != nil {
		t.Fatalf("UpsertUser insert: %v", err)
	}
	if initial.Email != "grace@example.com" || !initial.GeminiAccess {
		t.Fatalf("unexpected inserted user: %+v", initial)
	}

	byID, err := r.GetUserByID(ctx, "user-1")
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	if byID.Name != "Grace Hopper" || byID.GoogleSub != "sub-abc" || !byID.GeminiAccess {
		t.Fatalf("unexpected user by ID: %+v", byID)
	}

	byEmail, err := r.GetUserByEmail(ctx, "GRACE@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if byEmail.ID != "user-1" {
		t.Fatalf("expected user-1 by email, got %+v", byEmail)
	}

	// Upsert by email with a different incoming ID must preserve canonical user ID and CreatedAt.
	updatedByEmail, err := r.UpsertUser(ctx, domain.User{
		ID:           "other-id-ignored",
		Name:         "Rear Admiral Grace Hopper",
		Email:        "grace@example.com",
		GeminiAccess: false,
	})
	if err != nil {
		t.Fatalf("UpsertUser by email: %v", err)
	}
	if updatedByEmail.ID != "user-1" {
		t.Fatalf("expected canonical ID user-1, got %q", updatedByEmail.ID)
	}
	if !updatedByEmail.CreatedAt.Equal(initial.CreatedAt) {
		t.Fatalf("expected CreatedAt preserved (%v), got %v", initial.CreatedAt, updatedByEmail.CreatedAt)
	}
	if updatedByEmail.Name != "Rear Admiral Grace Hopper" || updatedByEmail.GeminiAccess {
		t.Fatalf("unexpected updated user: %+v", updatedByEmail)
	}
	if updatedByEmail.GoogleSub != "sub-abc" {
		t.Fatalf("expected existing GoogleSub preserved when omitted, got %q", updatedByEmail.GoogleSub)
	}

	// Missing lookups return ErrNotFound.
	if _, err := r.GetUserByID(ctx, "missing"); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing id, got %v", err)
	}
	if _, err := r.GetUserByEmail(ctx, "missing@example.com"); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing email, got %v", err)
	}
}

func TestListPathsByUser(t *testing.T) {
	ctx := context.Background()
	r := openTestRepo(t)

	p1 := sampleProfile("prof-u1")
	p1.UserID = "u1"
	p2 := sampleProfile("prof-u2")
	p2.UserID = "u2"
	if err := r.SaveProfile(ctx, p1); err != nil {
		t.Fatalf("SaveProfile p1: %v", err)
	}
	if err := r.SaveProfile(ctx, p2); err != nil {
		t.Fatalf("SaveProfile p2: %v", err)
	}

	older := samplePath("path-u1-old", "prof-u1")
	older.UpdatedAt = time.Now().UTC().Add(-2 * time.Minute)
	newer := samplePath("path-u1-new", "prof-u1")
	newer.UpdatedAt = time.Now().UTC()
	other := samplePath("path-u2", "prof-u2")

	for _, lp := range []domain.LearningPath{older, newer, other} {
		if err := r.SavePath(ctx, lp); err != nil {
			t.Fatalf("SavePath %s: %v", lp.ID, err)
		}
	}

	u1Paths, err := r.ListPathsByUser(ctx, "u1")
	if err != nil {
		t.Fatalf("ListPathsByUser u1: %v", err)
	}
	if len(u1Paths) != 2 {
		t.Fatalf("expected 2 paths for u1, got %d", len(u1Paths))
	}
	if u1Paths[0].ID != "path-u1-new" || u1Paths[1].ID != "path-u1-old" {
		t.Fatalf("expected newest-first order [path-u1-new, path-u1-old], got [%s, %s]", u1Paths[0].ID, u1Paths[1].ID)
	}
	if len(u1Paths[0].Steps) != 3 || u1Paths[0].Steps[0].ID != "step-1" {
		t.Fatalf("expected steps hydrated for user path, got %+v", u1Paths[0].Steps)
	}

	empty, err := r.ListPathsByUser(ctx, "u-none")
	if err != nil {
		t.Fatalf("ListPathsByUser u-none: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("expected 0 paths for u-none, got %d", len(empty))
	}
}

func TestDiagnosticExamAndResultCRUD(t *testing.T) {
	ctx := context.Background()
	r := openTestRepo(t)

	exam := domain.DiagnosticExam{
		ID:             "exam-1",
		ProfileID:      "prof-1",
		UserID:         "user-1",
		TargetLanguage: "Go",
		Summary:        "Diagnostic covering Go slices, interfaces, and concurrency.",
		Questions: []domain.ExamQuestion{
			{
				ID:         "q1",
				Category:   domain.ExamCategoryGeneral,
				Concept:    "Interfaces",
				Difficulty: "foundational",
				Prompt:     "How are interfaces satisfied in Go?",
				Options:    []string{"Explicitly via implements", "Implicitly via method set"},
				Rubric:     "Must identify implicit structural satisfaction.",
			},
			{
				ID:          "q2",
				Category:    domain.ExamCategoryCoding,
				Concept:     "Error Wrapping",
				Difficulty:  "intermediate",
				Prompt:      "Wrap err with context using fmt.Errorf.",
				StarterCode: "func load() error {\n\treturn nil\n}",
				Rubric:      "Uses %w verb.",
			},
		},
	}

	if err := r.SaveExam(ctx, exam); err != nil {
		t.Fatalf("SaveExam: %v", err)
	}

	gotExam, err := r.GetExam(ctx, "exam-1")
	if err != nil {
		t.Fatalf("GetExam: %v", err)
	}
	if gotExam.Status != domain.ExamStatusPending {
		t.Fatalf("expected default pending status, got %q", gotExam.Status)
	}
	if len(gotExam.Questions) != 2 || gotExam.Questions[0].Options[1] != "Implicitly via method set" {
		t.Fatalf("unexpected exam questions: %+v", gotExam.Questions)
	}

	if err := r.UpdateExamStatus(ctx, "exam-1", domain.ExamStatusSubmitted); err != nil {
		t.Fatalf("UpdateExamStatus submitted: %v", err)
	}
	if err := r.UpdateExamStatus(ctx, "exam-1", domain.ExamStatusGraded); err != nil {
		t.Fatalf("UpdateExamStatus graded: %v", err)
	}
	gotExam, err = r.GetExam(ctx, "exam-1")
	if err != nil {
		t.Fatalf("GetExam after status update: %v", err)
	}
	if gotExam.Status != domain.ExamStatusGraded {
		t.Fatalf("expected graded status, got %q", gotExam.Status)
	}

	if err := r.UpdateExamStatus(ctx, "exam-1", domain.ExamStatus("invalid")); err == nil {
		t.Fatalf("expected error for invalid exam status")
	}
	if err := r.UpdateExamStatus(ctx, "missing-exam", domain.ExamStatusSubmitted); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("expected ErrNotFound updating missing exam, got %v", err)
	}

	result := domain.ExamResult{
		ExamID:           "exam-1",
		ProfileID:        "prof-1",
		OverallScore:     78,
		ReadinessSummary: "Strong grasp of interfaces; needs practice with error wrapping.",
		KnownConcepts:    []string{"Interfaces"},
		MissingConcepts:  []string{"Error Wrapping"},
		ConceptMastery: []domain.ConceptMastery{
			{Concept: "Interfaces", Level: domain.MasteryMastered, Score: 95, Evidence: "Correctly identified implicit satisfaction."},
			{Concept: "Error Wrapping", Level: domain.MasteryPartial, Score: 60, Evidence: "Used %v instead of %w."},
		},
		QuestionFeedback: []domain.QuestionFeedback{
			{QuestionID: "q1", Concept: "Interfaces", Category: domain.ExamCategoryGeneral, Score: 95, Passed: true, Feedback: "Spot on."},
			{QuestionID: "q2", Concept: "Error Wrapping", Category: domain.ExamCategoryCoding, Score: 60, Passed: false, Feedback: "Use %w so errors.Is works."},
		},
		RecommendedFocus: "Practice errors.Is / errors.As with %w wrapping.",
	}
	if err := r.SaveExamResult(ctx, result); err != nil {
		t.Fatalf("SaveExamResult: %v", err)
	}

	gotRes, err := r.GetExamResult(ctx, "exam-1")
	if err != nil {
		t.Fatalf("GetExamResult: %v", err)
	}
	if gotRes.OverallScore != 78 || len(gotRes.ConceptMastery) != 2 || len(gotRes.QuestionFeedback) != 2 {
		t.Fatalf("unexpected exam result: %+v", gotRes)
	}

	// Foreign key check: saving result for nonexistent exam must fail.
	orphan := result
	orphan.ExamID = "nonexistent-exam"
	if err := r.SaveExamResult(ctx, orphan); err == nil {
		t.Fatalf("expected foreign key violation for nonexistent exam result")
	}

	if _, err := r.GetExam(ctx, "missing"); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing exam, got %v", err)
	}
	if _, err := r.GetExamResult(ctx, "missing"); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing exam result, got %v", err)
	}
}

func TestExamV3ProfileAndDiagnosticExamRoundtrip(t *testing.T) {
	ctx := context.Background()
	r := openTestRepo(t)

	profile := domain.SkillProfile{
		ID:             "prof-v3",
		UserID:         "user-v3",
		Name:           "Linus Dev",
		Email:          "linus@example.com",
		FocusField:     "Backend Systems",
		Industry:       "Cloud",
		TargetLanguage: "Rust",
		CurrentStack:   []string{"Go", "Python"},
		LanguageExperience: []domain.LanguageExperience{
			{Language: "Go", YearsUsed: 4.5, Proficiency: "production"},
			{Language: "Python", YearsUsed: 2.0, Proficiency: "working"},
		},
		SkillLevels:      map[string]string{"Go": "production", "Python": "working"},
		Experience:       "6 years backend engineering",
		ExperienceYears:  6,
		ExamDurationMins: 45,
		TargetGoal:       "Build async Rust services",
	}

	if err := r.SaveProfile(ctx, profile); err != nil {
		t.Fatalf("SaveProfile v3: %v", err)
	}

	gotProfile, err := r.GetProfile(ctx, "prof-v3")
	if err != nil {
		t.Fatalf("GetProfile v3: %v", err)
	}
	if gotProfile.ExperienceYears != 6 {
		t.Fatalf("expected ExperienceYears 6, got %d", gotProfile.ExperienceYears)
	}
	if gotProfile.ExamDurationMins != 45 {
		t.Fatalf("expected ExamDurationMins 45, got %d", gotProfile.ExamDurationMins)
	}
	if len(gotProfile.LanguageExperience) != 2 ||
		gotProfile.LanguageExperience[0].Language != "Go" ||
		gotProfile.LanguageExperience[0].YearsUsed != 4.5 ||
		gotProfile.LanguageExperience[0].Proficiency != "production" ||
		gotProfile.LanguageExperience[1].Language != "Python" ||
		gotProfile.LanguageExperience[1].YearsUsed != 2.0 {
		t.Fatalf("unexpected LanguageExperience roundtrip: %+v", gotProfile.LanguageExperience)
	}

	// Verify backward compatibility when language_experience_json is empty.
	if _, err := r.DB().ExecContext(ctx, `UPDATE profiles SET language_experience_json = '' WHERE id = ?;`, "prof-v3"); err != nil {
		t.Fatalf("clear language_experience_json: %v", err)
	}
	emptyLangExpProfile, err := r.GetProfile(ctx, "prof-v3")
	if err != nil {
		t.Fatalf("GetProfile with empty language_experience_json: %v", err)
	}
	if len(emptyLangExpProfile.LanguageExperience) != 0 {
		t.Fatalf("expected empty LanguageExperience, got %+v", emptyLangExpProfile.LanguageExperience)
	}

	exam := domain.DiagnosticExam{
		SchemaVersion:  domain.ExamSchemaVersion,
		ID:             "exam-v3",
		ProfileID:      "prof-v3",
		UserID:         "user-v3",
		TargetLanguage: "Rust",
		DurationMins:   45,
		TotalPoints:    45,
		Summary:        "Exam v3 covering ownership, borrowing, and async traits.",
		Questions: []domain.ExamQuestion{
			{
				ID:             "q-mc",
				Category:       domain.ExamCategoryGeneral,
				QuestionType:   domain.QuestionTypeMultipleChoice,
				Concept:        "Ownership",
				Difficulty:     "foundational",
				Prompt:         "What happens when a non-Copy value is assigned to another variable?",
				Points:         10,
				TimeBudgetMins: 5,
				Choices: []domain.ExamChoice{
					{ID: "opt-1", Label: "A", Text: "It is deep-cloned automatically"},
					{ID: "opt-2", Label: "B", Text: "Ownership moves to the new binding"},
				},
				RenderHints: &domain.QuestionRenderHints{
					AllowMultiple: false,
					SuggestedMins: 5,
				},
				Rubric: "Ownership moves; previous binding is invalidated.",
			},
			{
				ID:             "q-code",
				Category:       domain.ExamCategoryCoding,
				QuestionType:   domain.QuestionTypeCoding,
				Concept:        "Borrowing",
				Difficulty:     "intermediate",
				Prompt:         "Write a function returning the longest string slice.",
				StarterCode:    "fn longest<'a>(x: &'a str, y: &'a str) -> &'a str {\n    todo!()\n}",
				Points:         20,
				TimeBudgetMins: 25,
				RenderHints: &domain.QuestionRenderHints{
					EditorLanguage: "rust",
					SuggestedMins:  25,
					Constraints:    []string{"no heap allocation"},
				},
				Rubric: "Uses lifetime parameter 'a correctly.",
			},
			{
				ID:             "q-audio",
				Category:       domain.ExamCategoryAlgorithmic,
				QuestionType:   domain.QuestionTypeAudio,
				Concept:        "Send and Sync",
				Difficulty:     "advanced",
				Prompt:         "Explain the difference between Send and Sync in Rust.",
				Points:         15,
				TimeBudgetMins: 15,
				RenderHints: &domain.QuestionRenderHints{
					MaxAudioSecs:  180,
					SuggestedMins: 15,
				},
				Rubric: "Send transfers ownership across threads; Sync allows shared references across threads.",
			},
		},
	}

	if err := r.SaveExam(ctx, exam); err != nil {
		t.Fatalf("SaveExam v3: %v", err)
	}

	gotExam, err := r.GetExam(ctx, "exam-v3")
	if err != nil {
		t.Fatalf("GetExam v3: %v", err)
	}
	if gotExam.SchemaVersion != domain.ExamSchemaVersion {
		t.Fatalf("expected SchemaVersion %q, got %q", domain.ExamSchemaVersion, gotExam.SchemaVersion)
	}
	if gotExam.DurationMins != 45 {
		t.Fatalf("expected DurationMins 45, got %d", gotExam.DurationMins)
	}
	if gotExam.TotalPoints != 45 {
		t.Fatalf("expected TotalPoints 45, got %d", gotExam.TotalPoints)
	}
	if len(gotExam.Questions) != 3 {
		t.Fatalf("expected 3 questions, got %d", len(gotExam.Questions))
	}

	qMC := gotExam.Questions[0]
	if qMC.QuestionType != domain.QuestionTypeMultipleChoice || len(qMC.Choices) != 2 || qMC.Choices[1].ID != "opt-2" {
		t.Fatalf("unexpected multiple_choice question roundtrip: %+v", qMC)
	}
	if qMC.RenderHints == nil || qMC.RenderHints.SuggestedMins != 5 {
		t.Fatalf("unexpected multiple_choice render_hints: %+v", qMC.RenderHints)
	}

	qCode := gotExam.Questions[1]
	if qCode.QuestionType != domain.QuestionTypeCoding || qCode.RenderHints == nil || qCode.RenderHints.EditorLanguage != "rust" || len(qCode.RenderHints.Constraints) != 1 {
		t.Fatalf("unexpected coding question roundtrip: %+v", qCode)
	}

	qAudio := gotExam.Questions[2]
	if qAudio.QuestionType != domain.QuestionTypeAudio || qAudio.RenderHints == nil || qAudio.RenderHints.MaxAudioSecs != 180 {
		t.Fatalf("unexpected audio question roundtrip: %+v", qAudio)
	}
}
