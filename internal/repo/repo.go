package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"athena/internal/domain"
)

// ErrNotFound is returned when a requested record does not exist.
var ErrNotFound = errors.New("record not found")

// ErrCompletedStepLocked is returned when a reorder attempts to move or displace
// a step that has already been completed.
var ErrCompletedStepLocked = errors.New("completed chapters are locked in sequential order and cannot be reordered")

// Repo persists Athena domain entities in SQLite.
type Repo struct {
	db *sql.DB
}

// New wraps an open *sql.DB in a *Repo.
func New(db *sql.DB) *Repo {
	return &Repo{db: db}
}

// DB returns the underlying *sql.DB handle.
func (r *Repo) DB() *sql.DB {
	return r.db
}

// Close closes the underlying database connection.
func (r *Repo) Close() error {
	if r == nil || r.db == nil {
		return nil
	}
	if err := r.db.Close(); err != nil {
		return fmt.Errorf("close sqlite repo: %w", err)
	}
	return nil
}

// SaveProfile inserts or updates a SkillProfile.
func (r *Repo) SaveProfile(ctx context.Context, profile domain.SkillProfile) error {
	if strings.TrimSpace(profile.ID) == "" {
		return fmt.Errorf("save profile: id is required")
	}
	if err := profile.Validate(); err != nil {
		return fmt.Errorf("save profile %s: %w", profile.ID, err)
	}

	now := time.Now().UTC()
	createdAt := profile.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = now
	}
	updatedAt := profile.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = now
	}

	stack := profile.CurrentStack
	if stack == nil {
		stack = []string{}
	}
	stackJSON, err := json.Marshal(stack)
	if err != nil {
		return fmt.Errorf("marshal current_stack for profile %s: %w", profile.ID, err)
	}

	langExp := profile.LanguageExperience
	if langExp == nil {
		langExp = []domain.LanguageExperience{}
	}
	langExpJSON, err := json.Marshal(langExp)
	if err != nil {
		return fmt.Errorf("marshal language_experience for profile %s: %w", profile.ID, err)
	}

	levels := profile.SkillLevels
	if levels == nil {
		levels = map[string]string{}
	}
	levelsJSON, err := json.Marshal(levels)
	if err != nil {
		return fmt.Errorf("marshal skill_levels for profile %s: %w", profile.ID, err)
	}

	examDurationMins := domain.NormalizeExamDuration(profile.ExamDurationMins)

	const q = `
INSERT INTO profiles (
	id, user_id, name, email, focus_field, industry, target_language,
	current_stack_json, language_experience_json, skill_levels_json,
	experience, experience_years, exam_duration_mins, target_goal, target_docs, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	user_id                  = excluded.user_id,
	name                     = excluded.name,
	email                    = excluded.email,
	focus_field              = excluded.focus_field,
	industry                 = excluded.industry,
	target_language          = excluded.target_language,
	current_stack_json       = excluded.current_stack_json,
	language_experience_json = excluded.language_experience_json,
	skill_levels_json        = excluded.skill_levels_json,
	experience               = excluded.experience,
	experience_years         = excluded.experience_years,
	exam_duration_mins       = excluded.exam_duration_mins,
	target_goal              = excluded.target_goal,
	target_docs              = excluded.target_docs,
	updated_at               = excluded.updated_at;
`
	if _, err := r.db.ExecContext(
		ctx, q,
		profile.ID,
		profile.UserID,
		profile.Name,
		profile.Email,
		profile.FocusField,
		profile.Industry,
		profile.TargetLanguage,
		string(stackJSON),
		string(langExpJSON),
		string(levelsJSON),
		profile.Experience,
		profile.ExperienceYears,
		examDurationMins,
		profile.TargetGoal,
		profile.TargetDocs,
		formatTime(createdAt),
		formatTime(updatedAt),
	); err != nil {
		return fmt.Errorf("save profile %s: %w", profile.ID, err)
	}
	return nil
}

// GetProfile loads a SkillProfile by ID.
func (r *Repo) GetProfile(ctx context.Context, id string) (domain.SkillProfile, error) {
	const q = `
SELECT id, user_id, name, email, focus_field, industry, target_language,
       current_stack_json, language_experience_json, skill_levels_json,
       experience, experience_years, exam_duration_mins, target_goal, target_docs, created_at, updated_at
FROM profiles
WHERE id = ?;
`
	row := r.db.QueryRowContext(ctx, q, id)
	profile, err := scanProfile(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.SkillProfile{}, fmt.Errorf("get profile %s: %w", id, ErrNotFound)
		}
		return domain.SkillProfile{}, fmt.Errorf("get profile %s: %w", id, err)
	}
	return profile, nil
}

// ListProfiles returns all SkillProfiles ordered by most recently updated first.
func (r *Repo) ListProfiles(ctx context.Context) (profiles []domain.SkillProfile, retErr error) {
	const q = `
SELECT id, user_id, name, email, focus_field, industry, target_language,
       current_stack_json, language_experience_json, skill_levels_json,
       experience, experience_years, exam_duration_mins, target_goal, target_docs, created_at, updated_at
FROM profiles
ORDER BY updated_at DESC, id ASC;
`
	rows, err := r.db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list profiles: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close profiles rows: %w", closeErr)
		}
	}()

	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			return nil, fmt.Errorf("scan profile: %w", err)
		}
		profiles = append(profiles, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate profiles: %w", err)
	}
	return profiles, nil
}

// SaveGapAnalysis inserts or updates the GapAnalysis for a profile.
func (r *Repo) SaveGapAnalysis(ctx context.Context, profileID string, ga domain.GapAnalysis) error {
	if strings.TrimSpace(profileID) == "" {
		return fmt.Errorf("save gap analysis: profile_id is required")
	}
	if err := ga.Validate(); err != nil {
		return fmt.Errorf("save gap analysis for profile %s: %w", profileID, err)
	}
	ga.RecalculateCounts()

	return upsertGapAnalysis(ctx, r.db, profileID, ga)
}

// GetGapAnalysis loads the GapAnalysis for a profile.
func (r *Repo) GetGapAnalysis(ctx context.Context, profileID string) (domain.GapAnalysis, error) {
	ga, err := loadGapAnalysis(ctx, r.db, profileID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.GapAnalysis{}, fmt.Errorf("get gap analysis for profile %s: %w", profileID, ErrNotFound)
		}
		return domain.GapAnalysis{}, fmt.Errorf("get gap analysis for profile %s: %w", profileID, err)
	}
	return ga, nil
}

// AddGapSkill adds or updates a ConceptDiff in a profile's GapAnalysis and persists it.
func (r *Repo) AddGapSkill(ctx context.Context, profileID string, item domain.ConceptDiff) (ga domain.GapAnalysis, retErr error) {
	if strings.TrimSpace(profileID) == "" {
		return domain.GapAnalysis{}, fmt.Errorf("add gap skill: profile_id is required")
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.GapAnalysis{}, fmt.Errorf("begin tx add gap skill for %s: %w", profileID, err)
	}
	defer rollbackTx(tx, &retErr)

	ga, err = loadGapAnalysis(ctx, tx, profileID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return domain.GapAnalysis{}, fmt.Errorf("load gap analysis for %s: %w", profileID, err)
	}

	if err := ga.AddSkill(item); err != nil {
		return domain.GapAnalysis{}, fmt.Errorf("add gap skill %q for %s: %w", item.Concept, profileID, err)
	}

	if err := upsertGapAnalysis(ctx, tx, profileID, ga); err != nil {
		return domain.GapAnalysis{}, fmt.Errorf("persist gap analysis for %s: %w", profileID, err)
	}

	if err := tx.Commit(); err != nil {
		return domain.GapAnalysis{}, fmt.Errorf("commit add gap skill for %s: %w", profileID, err)
	}
	return ga, nil
}

// RemoveGapSkill removes a concept from a profile's GapAnalysis and persists it.
func (r *Repo) RemoveGapSkill(ctx context.Context, profileID, concept string) (ga domain.GapAnalysis, retErr error) {
	if strings.TrimSpace(profileID) == "" {
		return domain.GapAnalysis{}, fmt.Errorf("remove gap skill: profile_id is required")
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.GapAnalysis{}, fmt.Errorf("begin tx remove gap skill for %s: %w", profileID, err)
	}
	defer rollbackTx(tx, &retErr)

	ga, err = loadGapAnalysis(ctx, tx, profileID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.GapAnalysis{}, fmt.Errorf("remove gap skill %q for %s: %w", concept, profileID, ErrNotFound)
		}
		return domain.GapAnalysis{}, fmt.Errorf("load gap analysis for %s: %w", profileID, err)
	}

	if !ga.RemoveSkill(concept) {
		return domain.GapAnalysis{}, fmt.Errorf("remove gap skill %q for %s: %w", concept, profileID, ErrNotFound)
	}

	if err := upsertGapAnalysis(ctx, tx, profileID, ga); err != nil {
		return domain.GapAnalysis{}, fmt.Errorf("persist gap analysis for %s: %w", profileID, err)
	}

	if err := tx.Commit(); err != nil {
		return domain.GapAnalysis{}, fmt.Errorf("commit remove gap skill for %s: %w", profileID, err)
	}
	return ga, nil
}

// SavePath inserts or replaces a LearningPath and all of its steps atomically.
func (r *Repo) SavePath(ctx context.Context, lp domain.LearningPath) (retErr error) {
	if strings.TrimSpace(lp.ID) == "" {
		return fmt.Errorf("save path: id is required")
	}
	if err := lp.Validate(); err != nil {
		return fmt.Errorf("save path %s: %w", lp.ID, err)
	}
	lp.RecalculateTotalMins()

	now := time.Now().UTC()
	createdAt := lp.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = now
	}
	updatedAt := lp.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = now
	}

	var profileID sql.NullString
	if strings.TrimSpace(lp.ProfileID) != "" {
		profileID = sql.NullString{String: lp.ProfileID, Valid: true}
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx save path %s: %w", lp.ID, err)
	}
	defer rollbackTx(tx, &retErr)

	const upsertPathQ = `
INSERT INTO learning_paths (
	id, profile_id, capstone_project, total_mins, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	profile_id       = excluded.profile_id,
	capstone_project = excluded.capstone_project,
	total_mins       = excluded.total_mins,
	updated_at       = excluded.updated_at;
`
	if _, err := tx.ExecContext(
		ctx, upsertPathQ,
		lp.ID,
		profileID,
		lp.CapstoneProject,
		lp.TotalMins,
		formatTime(createdAt),
		formatTime(updatedAt),
	); err != nil {
		return fmt.Errorf("upsert learning path %s: %w", lp.ID, err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM learning_steps WHERE path_id = ?;`, lp.ID); err != nil {
		return fmt.Errorf("clear existing steps for path %s: %w", lp.ID, err)
	}

	const insertStepQ = `
INSERT INTO learning_steps (
	path_id, id, step_order, title, duration_mins, step_type,
	prerequisites_json, mental_model_note, kata_prompt, feynman_question, status,
	study_sections_json, mastery_questions_json
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);
`
	for _, step := range lp.Steps {
		prereqs := step.Prerequisites
		if prereqs == nil {
			prereqs = []string{}
		}
		prereqsJSON, err := json.Marshal(prereqs)
		if err != nil {
			return fmt.Errorf("marshal prerequisites for step %s: %w", step.ID, err)
		}
		studySections := step.StudySections
		if studySections == nil {
			studySections = []domain.ChapterSection{}
		}
		studySectionsJSON, err := json.Marshal(studySections)
		if err != nil {
			return fmt.Errorf("marshal study_sections for step %s: %w", step.ID, err)
		}
		masteryQuestions := step.MasteryQuestions
		if masteryQuestions == nil {
			masteryQuestions = []domain.ChapterQuestion{}
		}
		masteryQuestionsJSON, err := json.Marshal(masteryQuestions)
		if err != nil {
			return fmt.Errorf("marshal mastery_questions for step %s: %w", step.ID, err)
		}

		if _, err := tx.ExecContext(
			ctx, insertStepQ,
			lp.ID,
			step.ID,
			step.Order,
			step.Title,
			step.DurationMins,
			string(step.Type),
			string(prereqsJSON),
			step.MentalModelNote,
			step.KataPrompt,
			step.FeynmanQuestion,
			string(step.Status),
			string(studySectionsJSON),
			string(masteryQuestionsJSON),
		); err != nil {
			return fmt.Errorf("insert step %s for path %s: %w", step.ID, lp.ID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit save path %s: %w", lp.ID, err)
	}
	return nil
}

// SyncPathFromGaps atomically reads a learning path, its profile, and its gap
// analysis inside a single SQLite transaction, computes the updated path via
// syncFn, and persists the updated steps without losing concurrent step status
// updates.
func (r *Repo) SyncPathFromGaps(
	ctx context.Context,
	pathID string,
	syncFn func(lp domain.LearningPath, profile domain.SkillProfile, ga domain.GapAnalysis) domain.LearningPath,
) (synced domain.LearningPath, ga domain.GapAnalysis, retErr error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.LearningPath{}, domain.GapAnalysis{}, fmt.Errorf("begin tx sync path %s: %w", pathID, err)
	}
	defer rollbackTx(tx, &retErr)

	const pathQ = `
SELECT id, profile_id, capstone_project, total_mins, created_at, updated_at
FROM learning_paths
WHERE id = ?;
`
	lp, err := scanPath(tx.QueryRowContext(ctx, pathQ, pathID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.LearningPath{}, domain.GapAnalysis{}, fmt.Errorf("get path %s: %w", pathID, ErrNotFound)
		}
		return domain.LearningPath{}, domain.GapAnalysis{}, fmt.Errorf("get path %s: %w", pathID, err)
	}

	steps, err := loadStepsForPath(ctx, tx, pathID)
	if err != nil {
		return domain.LearningPath{}, domain.GapAnalysis{}, fmt.Errorf("load steps for path %s: %w", pathID, err)
	}
	lp.Steps = steps

	var profile domain.SkillProfile
	if strings.TrimSpace(lp.ProfileID) != "" {
		const profQ = `
SELECT id, user_id, name, email, focus_field, industry, target_language,
       current_stack_json, language_experience_json, experience, experience_years,
       exam_duration_mins, target_goal, target_docs, created_at, updated_at
FROM profiles
WHERE id = ?;
`
		if p, pErr := scanProfile(tx.QueryRowContext(ctx, profQ, lp.ProfileID)); pErr == nil {
			profile = p
		}

		const gapQ = `
SELECT items_json, skipped_count, diff_count, learn_count
FROM gap_analyses
WHERE profile_id = ?;
`
		var itemsJSON string
		if err := tx.QueryRowContext(ctx, gapQ, lp.ProfileID).Scan(
			&itemsJSON,
			&ga.SkippedCount,
			&ga.DiffCount,
			&ga.LearnCount,
		); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return domain.LearningPath{}, domain.GapAnalysis{}, fmt.Errorf("get gap analysis for profile %s: %w", lp.ProfileID, ErrNotFound)
			}
			return domain.LearningPath{}, domain.GapAnalysis{}, fmt.Errorf("get gap analysis for profile %s: %w", lp.ProfileID, err)
		}
		if err := json.Unmarshal([]byte(itemsJSON), &ga.Items); err != nil {
			return domain.LearningPath{}, domain.GapAnalysis{}, fmt.Errorf("unmarshal gap items for profile %s: %w", lp.ProfileID, err)
		}
		ga.RecalculateCounts()
	} else {
		return domain.LearningPath{}, domain.GapAnalysis{}, fmt.Errorf("path %s has no profile: %w", pathID, ErrNotFound)
	}

	synced = syncFn(lp, profile, ga)
	if err := synced.Validate(); err != nil {
		return domain.LearningPath{}, domain.GapAnalysis{}, fmt.Errorf("validate synced path %s: %w", pathID, err)
	}
	synced.RecalculateTotalMins()
	synced.UpdatedAt = time.Now().UTC()

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE learning_paths SET total_mins = ?, updated_at = ? WHERE id = ?;`,
		synced.TotalMins, formatTime(synced.UpdatedAt), pathID,
	); err != nil {
		return domain.LearningPath{}, domain.GapAnalysis{}, fmt.Errorf("update synced path %s: %w", pathID, err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM learning_steps WHERE path_id = ?;`, pathID); err != nil {
		return domain.LearningPath{}, domain.GapAnalysis{}, fmt.Errorf("clear steps for synced path %s: %w", pathID, err)
	}

	const insertStepQ = `
INSERT INTO learning_steps (
	path_id, id, step_order, title, duration_mins, step_type,
	prerequisites_json, mental_model_note, kata_prompt, feynman_question, status,
	study_sections_json, mastery_questions_json
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);
`
	for _, step := range synced.Steps {
		prereqs := step.Prerequisites
		if prereqs == nil {
			prereqs = []string{}
		}
		prereqsJSON, err := json.Marshal(prereqs)
		if err != nil {
			return domain.LearningPath{}, domain.GapAnalysis{}, fmt.Errorf("marshal prerequisites for step %s: %w", step.ID, err)
		}
		studySections := step.StudySections
		if studySections == nil {
			studySections = []domain.ChapterSection{}
		}
		studySectionsJSON, err := json.Marshal(studySections)
		if err != nil {
			return domain.LearningPath{}, domain.GapAnalysis{}, fmt.Errorf("marshal study_sections for step %s: %w", step.ID, err)
		}
		masteryQuestions := step.MasteryQuestions
		if masteryQuestions == nil {
			masteryQuestions = []domain.ChapterQuestion{}
		}
		masteryQuestionsJSON, err := json.Marshal(masteryQuestions)
		if err != nil {
			return domain.LearningPath{}, domain.GapAnalysis{}, fmt.Errorf("marshal mastery_questions for step %s: %w", step.ID, err)
		}

		if _, err := tx.ExecContext(
			ctx, insertStepQ,
			pathID,
			step.ID,
			step.Order,
			step.Title,
			step.DurationMins,
			string(step.Type),
			string(prereqsJSON),
			step.MentalModelNote,
			step.KataPrompt,
			step.FeynmanQuestion,
			string(step.Status),
			string(studySectionsJSON),
			string(masteryQuestionsJSON),
		); err != nil {
			return domain.LearningPath{}, domain.GapAnalysis{}, fmt.Errorf("insert synced step %s for path %s: %w", step.ID, pathID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return domain.LearningPath{}, domain.GapAnalysis{}, fmt.Errorf("commit sync path %s: %w", pathID, err)
	}
	return synced, ga, nil
}

// GetPath loads a LearningPath and its ordered steps by ID.
func (r *Repo) GetPath(ctx context.Context, id string) (domain.LearningPath, error) {
	const q = `
SELECT id, profile_id, capstone_project, total_mins, created_at, updated_at
FROM learning_paths
WHERE id = ?;
`
	row := r.db.QueryRowContext(ctx, q, id)
	lp, err := scanPath(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.LearningPath{}, fmt.Errorf("get path %s: %w", id, ErrNotFound)
		}
		return domain.LearningPath{}, fmt.Errorf("get path %s: %w", id, err)
	}

	steps, err := loadStepsForPath(ctx, r.db, id)
	if err != nil {
		return domain.LearningPath{}, fmt.Errorf("load steps for path %s: %w", id, err)
	}
	lp.Steps = steps
	return lp, nil
}

// ListPaths returns all LearningPaths with their ordered steps.
func (r *Repo) ListPaths(ctx context.Context) (paths []domain.LearningPath, retErr error) {
	const q = `
SELECT id, profile_id, capstone_project, total_mins, created_at, updated_at
FROM learning_paths
ORDER BY updated_at DESC, id ASC;
`
	rows, err := r.db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list paths: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close paths rows: %w", closeErr)
		}
	}()

	for rows.Next() {
		lp, err := scanPath(rows)
		if err != nil {
			return nil, fmt.Errorf("scan path: %w", err)
		}
		paths = append(paths, lp)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate paths: %w", err)
	}

	if len(paths) == 0 {
		return paths, nil
	}

	stepsByPath, err := loadAllStepsByPath(ctx, r.db)
	if err != nil {
		return nil, fmt.Errorf("load steps for paths: %w", err)
	}
	for i := range paths {
		paths[i].Steps = stepsByPath[paths[i].ID]
	}
	return paths, nil
}

// UpdateStepStatus updates a single step's status and recalculates the path's TotalMins.
func (r *Repo) UpdateStepStatus(ctx context.Context, pathID, stepID string, status domain.StepStatus) (retErr error) {
	switch status {
	case domain.StepPending, domain.StepInProgress, domain.StepCompleted, domain.StepSkipped:
	default:
		return fmt.Errorf("update step status %s/%s: invalid status %q", pathID, stepID, status)
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx update step status %s/%s: %w", pathID, stepID, err)
	}
	defer rollbackTx(tx, &retErr)

	res, err := tx.ExecContext(
		ctx,
		`UPDATE learning_steps SET status = ? WHERE path_id = ? AND id = ?;`,
		string(status), pathID, stepID,
	)
	if err != nil {
		return fmt.Errorf("update step status %s/%s: %w", pathID, stepID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected update step status %s/%s: %w", pathID, stepID, err)
	}
	if affected == 0 {
		return fmt.Errorf("update step status %s/%s: %w", pathID, stepID, ErrNotFound)
	}

	var totalMins int
	if err := tx.QueryRowContext(
		ctx,
		`SELECT COALESCE(SUM(duration_mins), 0) FROM learning_steps WHERE path_id = ? AND status != ?;`,
		pathID, string(domain.StepSkipped),
	).Scan(&totalMins); err != nil {
		return fmt.Errorf("recalculate total_mins for path %s: %w", pathID, err)
	}

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE learning_paths SET total_mins = ?, updated_at = ? WHERE id = ?;`,
		totalMins, formatTime(time.Now().UTC()), pathID,
	); err != nil {
		return fmt.Errorf("update path total_mins for %s: %w", pathID, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit update step status %s/%s: %w", pathID, stepID, err)
	}
	return nil
}

// ReorderSteps updates step_order (1..N) for all steps in pathID atomically.
func (r *Repo) ReorderSteps(ctx context.Context, pathID string, orderedStepIDs []string) (retErr error) {
	if len(orderedStepIDs) == 0 {
		return fmt.Errorf("reorder steps for path %s: orderedStepIDs must not be empty", pathID)
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx reorder steps for path %s: %w", pathID, err)
	}
	defer rollbackTx(tx, &retErr)

	type stepRow struct {
		id     string
		status domain.StepStatus
	}
	rows, err := tx.QueryContext(
		ctx,
		`SELECT id, status FROM learning_steps WHERE path_id = ? ORDER BY step_order ASC, id ASC;`,
		pathID,
	)
	if err != nil {
		return fmt.Errorf("load step rows for path %s: %w", pathID, err)
	}
	var currentOrder []stepRow
	byID := make(map[string]stepRow)
	allCompleted := true
	for rows.Next() {
		var id, status string
		if err := rows.Scan(&id, &status); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan step row for path %s: %w", pathID, err)
		}
		sr := stepRow{id: id, status: domain.StepStatus(status)}
		if sr.status != domain.StepCompleted {
			allCompleted = false
		}
		currentOrder = append(currentOrder, sr)
		byID[id] = sr
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close step rows for path %s: %w", pathID, err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate step rows for path %s: %w", pathID, err)
	}

	if len(currentOrder) == 0 {
		return fmt.Errorf("reorder steps for path %s: %w", pathID, ErrNotFound)
	}
	if len(orderedStepIDs) != len(currentOrder) {
		return fmt.Errorf("reorder steps for path %s: expected %d step ids, got %d", pathID, len(currentOrder), len(orderedStepIDs))
	}
	if allCompleted {
		return fmt.Errorf("reorder steps for path %s: %w", pathID, ErrCompletedStepLocked)
	}

	seen := make(map[string]struct{}, len(orderedStepIDs))
	seenIncomplete := false
	for i, stepID := range orderedStepIDs {
		sr, ok := byID[stepID]
		if !ok {
			return fmt.Errorf("reorder steps for path %s: unknown step id %q", pathID, stepID)
		}
		if _, dup := seen[stepID]; dup {
			return fmt.Errorf("reorder steps for path %s: duplicate step id %q", pathID, stepID)
		}
		seen[stepID] = struct{}{}

		if sr.status == domain.StepCompleted {
			if seenIncomplete || currentOrder[i].id != stepID {
				return fmt.Errorf("reorder steps for path %s: %w", pathID, ErrCompletedStepLocked)
			}
		} else {
			seenIncomplete = true
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE learning_steps SET step_order = ? WHERE path_id = ? AND id = ?;`,
			i+1, pathID, stepID,
		); err != nil {
			return fmt.Errorf("update order for step %s in path %s: %w", stepID, pathID, err)
		}
	}

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE learning_paths SET updated_at = ? WHERE id = ?;`,
		formatTime(time.Now().UTC()), pathID,
	); err != nil {
		return fmt.Errorf("touch updated_at for path %s: %w", pathID, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit reorder steps for path %s: %w", pathID, err)
	}
	return nil
}

// SaveFrictionLog inserts or updates a FrictionLog entry.
func (r *Repo) SaveFrictionLog(ctx context.Context, log domain.FrictionLog) error {
	if strings.TrimSpace(log.ID) == "" {
		return fmt.Errorf("save friction log: id is required")
	}
	if strings.TrimSpace(log.PathID) == "" {
		return fmt.Errorf("save friction log %s: path_id is required", log.ID)
	}
	if strings.TrimSpace(log.StepID) == "" {
		return fmt.Errorf("save friction log %s: step_id is required", log.ID)
	}
	if strings.TrimSpace(log.Blocker) == "" {
		return fmt.Errorf("save friction log %s: blocker is required", log.ID)
	}

	createdAt := log.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	const q = `
INSERT INTO friction_logs (id, path_id, step_id, blocker, hint, created_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	step_id = excluded.step_id,
	blocker = excluded.blocker,
	hint    = excluded.hint;
`
	if _, err := r.db.ExecContext(
		ctx, q,
		log.ID,
		log.PathID,
		log.StepID,
		log.Blocker,
		log.Hint,
		formatTime(createdAt),
	); err != nil {
		return fmt.Errorf("save friction log %s: %w", log.ID, err)
	}
	return nil
}

// ListFrictionLogs returns all FrictionLogs for pathID ordered newest first.
func (r *Repo) ListFrictionLogs(ctx context.Context, pathID string) (logs []domain.FrictionLog, retErr error) {
	const q = `
SELECT id, path_id, step_id, blocker, hint, created_at
FROM friction_logs
WHERE path_id = ?
ORDER BY created_at DESC, id ASC;
`
	rows, err := r.db.QueryContext(ctx, q, pathID)
	if err != nil {
		return nil, fmt.Errorf("list friction logs for path %s: %w", pathID, err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close friction log rows: %w", closeErr)
		}
	}()

	for rows.Next() {
		var entry domain.FrictionLog
		var createdAtRaw string
		if err := rows.Scan(
			&entry.ID,
			&entry.PathID,
			&entry.StepID,
			&entry.Blocker,
			&entry.Hint,
			&createdAtRaw,
		); err != nil {
			return nil, fmt.Errorf("scan friction log: %w", err)
		}
		createdAt, err := parseTime(createdAtRaw)
		if err != nil {
			return nil, fmt.Errorf("parse friction log %s created_at: %w", entry.ID, err)
		}
		entry.CreatedAt = createdAt
		logs = append(logs, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate friction logs for path %s: %w", pathID, err)
	}
	return logs, nil
}

type queryExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanProfile(s rowScanner) (domain.SkillProfile, error) {
	var (
		p            domain.SkillProfile
		stackJSON    string
		langExpJSON  string
		levelsJSON   string
		createdAtRaw string
		updatedAtRaw string
	)
	if err := s.Scan(
		&p.ID,
		&p.UserID,
		&p.Name,
		&p.Email,
		&p.FocusField,
		&p.Industry,
		&p.TargetLanguage,
		&stackJSON,
		&langExpJSON,
		&levelsJSON,
		&p.Experience,
		&p.ExperienceYears,
		&p.ExamDurationMins,
		&p.TargetGoal,
		&p.TargetDocs,
		&createdAtRaw,
		&updatedAtRaw,
	); err != nil {
		return domain.SkillProfile{}, err
	}
	if err := json.Unmarshal([]byte(stackJSON), &p.CurrentStack); err != nil {
		return domain.SkillProfile{}, fmt.Errorf("unmarshal current_stack: %w", err)
	}
	if trimmed := strings.TrimSpace(langExpJSON); trimmed != "" && trimmed != "[]" && trimmed != "null" {
		if err := json.Unmarshal([]byte(trimmed), &p.LanguageExperience); err != nil {
			return domain.SkillProfile{}, fmt.Errorf("unmarshal language_experience: %w", err)
		}
	}
	if strings.TrimSpace(levelsJSON) != "" && levelsJSON != "{}" {
		if err := json.Unmarshal([]byte(levelsJSON), &p.SkillLevels); err != nil {
			return domain.SkillProfile{}, fmt.Errorf("unmarshal skill_levels: %w", err)
		}
	}
	var err error
	if p.CreatedAt, err = parseTime(createdAtRaw); err != nil {
		return domain.SkillProfile{}, fmt.Errorf("parse created_at: %w", err)
	}
	if p.UpdatedAt, err = parseTime(updatedAtRaw); err != nil {
		return domain.SkillProfile{}, fmt.Errorf("parse updated_at: %w", err)
	}
	return p, nil
}

func loadGapAnalysis(ctx context.Context, q queryExecer, profileID string) (domain.GapAnalysis, error) {
	const sqlQ = `
SELECT skipped_count, diff_count, learn_count, items_json
FROM gap_analyses
WHERE profile_id = ?;
`
	var (
		ga        domain.GapAnalysis
		itemsJSON string
	)
	if err := q.QueryRowContext(ctx, sqlQ, profileID).Scan(
		&ga.SkippedCount,
		&ga.DiffCount,
		&ga.LearnCount,
		&itemsJSON,
	); err != nil {
		return domain.GapAnalysis{}, err
	}
	if err := json.Unmarshal([]byte(itemsJSON), &ga.Items); err != nil {
		return domain.GapAnalysis{}, fmt.Errorf("unmarshal gap items: %w", err)
	}
	return ga, nil
}

func upsertGapAnalysis(ctx context.Context, q queryExecer, profileID string, ga domain.GapAnalysis) error {
	items := ga.Items
	if items == nil {
		items = []domain.ConceptDiff{}
	}
	itemsJSON, err := json.Marshal(items)
	if err != nil {
		return fmt.Errorf("marshal gap items for %s: %w", profileID, err)
	}

	const sqlQ = `
INSERT INTO gap_analyses (profile_id, skipped_count, diff_count, learn_count, items_json, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(profile_id) DO UPDATE SET
	skipped_count = excluded.skipped_count,
	diff_count    = excluded.diff_count,
	learn_count   = excluded.learn_count,
	items_json    = excluded.items_json,
	updated_at    = excluded.updated_at;
`
	if _, err := q.ExecContext(
		ctx, sqlQ,
		profileID,
		ga.SkippedCount,
		ga.DiffCount,
		ga.LearnCount,
		string(itemsJSON),
		formatTime(time.Now().UTC()),
	); err != nil {
		return fmt.Errorf("upsert gap analysis for %s: %w", profileID, err)
	}
	return nil
}

func scanPath(s rowScanner) (domain.LearningPath, error) {
	var (
		lp           domain.LearningPath
		profileID    sql.NullString
		createdAtRaw string
		updatedAtRaw string
	)
	if err := s.Scan(
		&lp.ID,
		&profileID,
		&lp.CapstoneProject,
		&lp.TotalMins,
		&createdAtRaw,
		&updatedAtRaw,
	); err != nil {
		return domain.LearningPath{}, err
	}
	if profileID.Valid {
		lp.ProfileID = profileID.String
	}
	var err error
	if lp.CreatedAt, err = parseTime(createdAtRaw); err != nil {
		return domain.LearningPath{}, fmt.Errorf("parse created_at: %w", err)
	}
	if lp.UpdatedAt, err = parseTime(updatedAtRaw); err != nil {
		return domain.LearningPath{}, fmt.Errorf("parse updated_at: %w", err)
	}
	return lp, nil
}

func loadStepsForPath(ctx context.Context, q queryExecer, pathID string) (steps []domain.LearningStep, retErr error) {
	const sqlQ = `
SELECT id, step_order, title, duration_mins, step_type,
       prerequisites_json, mental_model_note, kata_prompt, feynman_question, status,
       study_sections_json, mastery_questions_json
FROM learning_steps
WHERE path_id = ?
ORDER BY step_order ASC, id ASC;
`
	rows, err := q.QueryContext(ctx, sqlQ, pathID)
	if err != nil {
		return nil, fmt.Errorf("query steps: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close steps rows: %w", closeErr)
		}
	}()

	for rows.Next() {
		step, err := scanStep(rows)
		if err != nil {
			return nil, fmt.Errorf("scan step: %w", err)
		}
		steps = append(steps, step)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate steps: %w", err)
	}
	return steps, nil
}

func loadAllStepsByPath(ctx context.Context, q queryExecer) (byPath map[string][]domain.LearningStep, retErr error) {
	const sqlQ = `
SELECT path_id, id, step_order, title, duration_mins, step_type,
       prerequisites_json, mental_model_note, kata_prompt, feynman_question, status,
       study_sections_json, mastery_questions_json
FROM learning_steps
ORDER BY path_id ASC, step_order ASC, id ASC;
`
	rows, err := q.QueryContext(ctx, sqlQ)
	if err != nil {
		return nil, fmt.Errorf("query all steps: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close all steps rows: %w", closeErr)
		}
	}()

	byPath = make(map[string][]domain.LearningStep)
	for rows.Next() {
		var (
			pathID               string
			step                 domain.LearningStep
			stepType             string
			prereqsJSON          string
			status               string
			studySectionsJSON    string
			masteryQuestionsJSON string
		)
		if err := rows.Scan(
			&pathID,
			&step.ID,
			&step.Order,
			&step.Title,
			&step.DurationMins,
			&stepType,
			&prereqsJSON,
			&step.MentalModelNote,
			&step.KataPrompt,
			&step.FeynmanQuestion,
			&status,
			&studySectionsJSON,
			&masteryQuestionsJSON,
		); err != nil {
			return nil, fmt.Errorf("scan step row: %w", err)
		}
		step.Type = domain.StepType(stepType)
		step.Status = domain.StepStatus(status)
		if err := json.Unmarshal([]byte(prereqsJSON), &step.Prerequisites); err != nil {
			return nil, fmt.Errorf("unmarshal prerequisites for step %s: %w", step.ID, err)
		}
		if strings.TrimSpace(studySectionsJSON) != "" && studySectionsJSON != "[]" {
			if err := json.Unmarshal([]byte(studySectionsJSON), &step.StudySections); err != nil {
				return nil, fmt.Errorf("unmarshal study_sections for step %s: %w", step.ID, err)
			}
		}
		if strings.TrimSpace(masteryQuestionsJSON) != "" && masteryQuestionsJSON != "[]" {
			if err := json.Unmarshal([]byte(masteryQuestionsJSON), &step.MasteryQuestions); err != nil {
				return nil, fmt.Errorf("unmarshal mastery_questions for step %s: %w", step.ID, err)
			}
		}
		byPath[pathID] = append(byPath[pathID], step)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate all steps: %w", err)
	}
	return byPath, nil
}

func scanStep(s rowScanner) (domain.LearningStep, error) {
	var (
		step                 domain.LearningStep
		stepType             string
		prereqsJSON          string
		status               string
		studySectionsJSON    string
		masteryQuestionsJSON string
	)
	if err := s.Scan(
		&step.ID,
		&step.Order,
		&step.Title,
		&step.DurationMins,
		&stepType,
		&prereqsJSON,
		&step.MentalModelNote,
		&step.KataPrompt,
		&step.FeynmanQuestion,
		&status,
		&studySectionsJSON,
		&masteryQuestionsJSON,
	); err != nil {
		return domain.LearningStep{}, err
	}
	step.Type = domain.StepType(stepType)
	step.Status = domain.StepStatus(status)
	if err := json.Unmarshal([]byte(prereqsJSON), &step.Prerequisites); err != nil {
		return domain.LearningStep{}, fmt.Errorf("unmarshal prerequisites for step %s: %w", step.ID, err)
	}
	if strings.TrimSpace(studySectionsJSON) != "" && studySectionsJSON != "[]" {
		if err := json.Unmarshal([]byte(studySectionsJSON), &step.StudySections); err != nil {
			return domain.LearningStep{}, fmt.Errorf("unmarshal study_sections for step %s: %w", step.ID, err)
		}
	}
	if strings.TrimSpace(masteryQuestionsJSON) != "" && masteryQuestionsJSON != "[]" {
		if err := json.Unmarshal([]byte(masteryQuestionsJSON), &step.MasteryQuestions); err != nil {
			return domain.LearningStep{}, fmt.Errorf("unmarshal mastery_questions for step %s: %w", step.ID, err)
		}
	}
	return step, nil
}

func rollbackTx(tx *sql.Tx, retErr *error) {
	if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
		if *retErr == nil {
			*retErr = fmt.Errorf("rollback tx: %w", rbErr)
		}
	}
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(raw string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}
