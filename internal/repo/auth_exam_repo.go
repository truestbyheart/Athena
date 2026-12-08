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

// UpsertUser inserts a new User or updates an existing User matched by id or email.
// It returns the persisted User record (preserving the canonical id and created_at).
func (r *Repo) UpsertUser(ctx context.Context, user domain.User) (persisted domain.User, retErr error) {
	user.ID = strings.TrimSpace(user.ID)
	user.GoogleSub = strings.TrimSpace(user.GoogleSub)
	user.Name = strings.TrimSpace(user.Name)
	user.Email = strings.ToLower(strings.TrimSpace(user.Email))
	user.AvatarURL = strings.TrimSpace(user.AvatarURL)

	if err := user.Validate(); err != nil {
		return domain.User{}, fmt.Errorf("upsert user: %w", err)
	}

	now := time.Now().UTC()
	createdAt := user.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = now
	}
	updatedAt := user.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = now
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.User{}, fmt.Errorf("begin tx upsert user %s: %w", user.Email, err)
	}
	defer rollbackTx(tx, &retErr)

	existing, found, err := findExistingUser(ctx, tx, user.ID, user.Email)
	if err != nil {
		return domain.User{}, fmt.Errorf("lookup existing user %s: %w", user.Email, err)
	}

	if found {
		if existing.GoogleSub != "" && user.GoogleSub != "" && existing.GoogleSub != user.GoogleSub {
			return domain.User{}, fmt.Errorf("upsert user %s: email already linked to a different Google account", user.Email)
		}
		user.ID = existing.ID
		user.CreatedAt = existing.CreatedAt
		user.UpdatedAt = updatedAt
		if user.GoogleSub == "" {
			user.GoogleSub = existing.GoogleSub
		}
		if user.AvatarURL == "" {
			user.AvatarURL = existing.AvatarURL
		}

		const updateQ = `
UPDATE users
SET google_sub = ?, name = ?, email = ?, avatar_url = ?, gemini_access = ?, updated_at = ?
WHERE id = ?;
`
		if _, err := tx.ExecContext(
			ctx, updateQ,
			user.GoogleSub,
			user.Name,
			user.Email,
			user.AvatarURL,
			boolToInt(user.GeminiAccess),
			formatTime(user.UpdatedAt),
			user.ID,
		); err != nil {
			return domain.User{}, fmt.Errorf("update user %s: %w", user.ID, err)
		}
	} else {
		user.CreatedAt = createdAt
		user.UpdatedAt = updatedAt

		const insertQ = `
INSERT INTO users (id, google_sub, name, email, avatar_url, gemini_access, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);
`
		if _, err := tx.ExecContext(
			ctx, insertQ,
			user.ID,
			user.GoogleSub,
			user.Name,
			user.Email,
			user.AvatarURL,
			boolToInt(user.GeminiAccess),
			formatTime(user.CreatedAt),
			formatTime(user.UpdatedAt),
		); err != nil {
			return domain.User{}, fmt.Errorf("insert user %s: %w", user.ID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return domain.User{}, fmt.Errorf("commit upsert user %s: %w", user.ID, err)
	}
	return user, nil
}

// GetUserByID loads a User by primary ID.
func (r *Repo) GetUserByID(ctx context.Context, id string) (domain.User, error) {
	const q = `
SELECT id, google_sub, name, email, avatar_url, gemini_access, created_at, updated_at
FROM users
WHERE id = ?;
`
	user, err := scanUser(r.db.QueryRowContext(ctx, q, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.User{}, fmt.Errorf("get user by id %s: %w", id, ErrNotFound)
		}
		return domain.User{}, fmt.Errorf("get user by id %s: %w", id, err)
	}
	return user, nil
}

// GetUserByEmail loads a User by email address (case-insensitive).
func (r *Repo) GetUserByEmail(ctx context.Context, email string) (domain.User, error) {
	normalized := strings.ToLower(strings.TrimSpace(email))
	const q = `
SELECT id, google_sub, name, email, avatar_url, gemini_access, created_at, updated_at
FROM users
WHERE LOWER(email) = ?;
`
	user, err := scanUser(r.db.QueryRowContext(ctx, q, normalized))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.User{}, fmt.Errorf("get user by email %s: %w", normalized, ErrNotFound)
		}
		return domain.User{}, fmt.Errorf("get user by email %s: %w", normalized, err)
	}
	return user, nil
}

// ListPathsByUser returns all LearningPaths associated with profiles owned by userID,
// ordered most recently updated first, including their ordered steps.
func (r *Repo) ListPathsByUser(ctx context.Context, userID string) (paths []domain.LearningPath, retErr error) {
	const q = `
SELECT lp.id, lp.profile_id, lp.capstone_project, lp.total_mins, lp.created_at, lp.updated_at
FROM learning_paths lp
INNER JOIN profiles p ON p.id = lp.profile_id
WHERE p.user_id = ?
ORDER BY lp.updated_at DESC, lp.id ASC;
`
	rows, err := r.db.QueryContext(ctx, q, userID)
	if err != nil {
		return nil, fmt.Errorf("list paths for user %s: %w", userID, err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close user paths rows: %w", closeErr)
		}
	}()

	for rows.Next() {
		lp, err := scanPath(rows)
		if err != nil {
			return nil, fmt.Errorf("scan path for user %s: %w", userID, err)
		}
		paths = append(paths, lp)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate paths for user %s: %w", userID, err)
	}

	if len(paths) == 0 {
		return paths, nil
	}

	for i := range paths {
		steps, err := loadStepsForPath(ctx, r.db, paths[i].ID)
		if err != nil {
			return nil, fmt.Errorf("load steps for user %s path %s: %w", userID, paths[i].ID, err)
		}
		paths[i].Steps = steps
	}
	return paths, nil
}

// LatestExamByUser returns the most recently updated DiagnosticExam owned by userID.
func (r *Repo) LatestExamByUser(ctx context.Context, userID string) (domain.DiagnosticExam, error) {
	const q = `
SELECT id, status
FROM diagnostic_exams
WHERE user_id = ?
ORDER BY updated_at DESC, id ASC
LIMIT 1;
`
	var (
		id     string
		status string
	)
	if err := r.db.QueryRowContext(ctx, q, userID).Scan(&id, &status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.DiagnosticExam{}, ErrNotFound
		}
		return domain.DiagnosticExam{}, fmt.Errorf("latest exam for user %s: %w", userID, err)
	}
	return domain.DiagnosticExam{
		ID:     id,
		Status: domain.ExamStatus(status),
	}, nil
}

// ListAnonymousPaths returns only LearningPaths not owned by any signed-in user
// (profiles with empty user_id or NULL profile_id).
func (r *Repo) ListAnonymousPaths(ctx context.Context) (paths []domain.LearningPath, retErr error) {
	const q = `
SELECT lp.id, lp.profile_id, lp.capstone_project, lp.total_mins, lp.created_at, lp.updated_at
FROM learning_paths lp
LEFT JOIN profiles p ON p.id = lp.profile_id
WHERE lp.profile_id IS NULL OR p.user_id = ''
ORDER BY lp.updated_at DESC, lp.id ASC;
`
	rows, err := r.db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list anonymous paths: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close anonymous paths rows: %w", closeErr)
		}
	}()

	for rows.Next() {
		lp, err := scanPath(rows)
		if err != nil {
			return nil, fmt.Errorf("scan anonymous path: %w", err)
		}
		paths = append(paths, lp)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate anonymous paths: %w", err)
	}

	for i := range paths {
		steps, err := loadStepsForPath(ctx, r.db, paths[i].ID)
		if err != nil {
			return nil, fmt.Errorf("load steps for anonymous path %s: %w", paths[i].ID, err)
		}
		paths[i].Steps = steps
	}
	return paths, nil
}

// ClaimExamForGrading atomically transitions a diagnostic exam from pending to
// submitted. Returns (false, nil) if the exam was already claimed or graded.
func (r *Repo) ClaimExamForGrading(ctx context.Context, examID string) (bool, error) {
	const q = `
UPDATE diagnostic_exams
SET status = ?, updated_at = ?
WHERE id = ? AND status = ?;
`
	res, err := r.db.ExecContext(ctx, q, string(domain.ExamStatusSubmitted), formatTime(time.Now().UTC()), examID, string(domain.ExamStatusPending))
	if err != nil {
		return false, fmt.Errorf("claim exam %s for grading: %w", examID, err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("claim exam %s rows affected: %w", examID, err)
	}
	return rows > 0, nil
}

// RevertExamToPending conditionally reverts a submitted exam back to pending if
// grading failed before a result was persisted.
func (r *Repo) RevertExamToPending(ctx context.Context, examID string) error {
	const q = `
UPDATE diagnostic_exams
SET status = ?, updated_at = ?
WHERE id = ? AND status = ?;
`
	if _, err := r.db.ExecContext(ctx, q, string(domain.ExamStatusPending), formatTime(time.Now().UTC()), examID, string(domain.ExamStatusSubmitted)); err != nil {
		return fmt.Errorf("revert exam %s to pending: %w", examID, err)
	}
	return nil
}

// SaveExamResultAndMarkGraded persists the ExamResult and marks the exam graded
// atomically within a single SQLite transaction.
func (r *Repo) SaveExamResultAndMarkGraded(ctx context.Context, result domain.ExamResult) error {
	return r.SaveExamResultAndSetStatus(ctx, result, domain.ExamStatusGraded)
}

// SaveExamResultAndSetStatus persists the ExamResult and sets diagnostic_exams.status
// (graded, incomplete, or failed) atomically within a single SQLite transaction.
func (r *Repo) SaveExamResultAndSetStatus(ctx context.Context, result domain.ExamResult, finalStatus domain.ExamStatus) (retErr error) {
	if strings.TrimSpace(result.ExamID) == "" {
		return fmt.Errorf("save exam result: exam_id is required")
	}
	if finalStatus == "" {
		finalStatus = domain.ExamStatusGraded
	}
	if err := result.Validate(); err != nil {
		return fmt.Errorf("save exam result %s: %w", result.ExamID, err)
	}

	known := result.KnownConcepts
	if known == nil {
		known = []string{}
	}
	knownJSON, err := json.Marshal(known)
	if err != nil {
		return fmt.Errorf("marshal known_concepts for exam %s: %w", result.ExamID, err)
	}

	missing := result.MissingConcepts
	if missing == nil {
		missing = []string{}
	}
	missingJSON, err := json.Marshal(missing)
	if err != nil {
		return fmt.Errorf("marshal missing_concepts for exam %s: %w", result.ExamID, err)
	}

	mastery := result.ConceptMastery
	if mastery == nil {
		mastery = []domain.ConceptMastery{}
	}
	masteryJSON, err := json.Marshal(mastery)
	if err != nil {
		return fmt.Errorf("marshal concept_mastery for exam %s: %w", result.ExamID, err)
	}

	feedback := result.QuestionFeedback
	if feedback == nil {
		feedback = []domain.QuestionFeedback{}
	}
	feedbackJSON, err := json.Marshal(feedback)
	if err != nil {
		return fmt.Errorf("marshal question_feedback for exam %s: %w", result.ExamID, err)
	}

	gradedAt := result.GradedAt
	if gradedAt.IsZero() {
		gradedAt = time.Now().UTC()
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx save exam result %s: %w", result.ExamID, err)
	}
	defer rollbackTx(tx, &retErr)

	const upsertQ = `
INSERT INTO exam_results (
	exam_id, profile_id, overall_score, readiness_summary,
	known_concepts_json, missing_concepts_json, concept_mastery_json,
	question_feedback_json, recommended_focus, graded_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(exam_id) DO UPDATE SET
	profile_id = excluded.profile_id,
	overall_score = excluded.overall_score,
	readiness_summary = excluded.readiness_summary,
	known_concepts_json = excluded.known_concepts_json,
	missing_concepts_json = excluded.missing_concepts_json,
	concept_mastery_json = excluded.concept_mastery_json,
	question_feedback_json = excluded.question_feedback_json,
	recommended_focus = excluded.recommended_focus,
	graded_at = excluded.graded_at;
`
	if _, err := tx.ExecContext(
		ctx, upsertQ,
		result.ExamID,
		result.ProfileID,
		result.OverallScore,
		result.ReadinessSummary,
		string(knownJSON),
		string(missingJSON),
		string(masteryJSON),
		string(feedbackJSON),
		result.RecommendedFocus,
		formatTime(gradedAt),
	); err != nil {
		return fmt.Errorf("upsert exam result %s: %w", result.ExamID, err)
	}

	const statusQ = `UPDATE diagnostic_exams SET status = ?, updated_at = ? WHERE id = ?;`
	if _, err := tx.ExecContext(ctx, statusQ, string(finalStatus), formatTime(gradedAt), result.ExamID); err != nil {
		return fmt.Errorf("mark exam %s %s: %w", result.ExamID, finalStatus, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit exam result %s: %w", result.ExamID, err)
	}
	return nil
}

// SaveExam inserts or updates a DiagnosticExam.
func (r *Repo) SaveExam(ctx context.Context, exam domain.DiagnosticExam) error {
	if strings.TrimSpace(exam.ID) == "" {
		return fmt.Errorf("save exam: id is required")
	}
	if err := exam.Validate(); err != nil {
		return fmt.Errorf("save exam %s: %w", exam.ID, err)
	}

	status := exam.Status
	if status == "" {
		status = domain.ExamStatusPending
	}
	if err := validateExamStatus(status); err != nil {
		return fmt.Errorf("save exam %s: %w", exam.ID, err)
	}

	now := time.Now().UTC()
	createdAt := exam.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = now
	}
	updatedAt := exam.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = now
	}

	schemaVersion := strings.TrimSpace(exam.SchemaVersion)
	if schemaVersion == "" {
		schemaVersion = domain.ExamSchemaVersion
	}
	durationMins := domain.NormalizeExamDuration(exam.DurationMins)

	questionsJSON, err := json.Marshal(exam.Questions)
	if err != nil {
		return fmt.Errorf("marshal questions for exam %s: %w", exam.ID, err)
	}

	const q = `
INSERT INTO diagnostic_exams (
	id, schema_version, exam_kind, path_id, profile_id, user_id, target_language,
	duration_mins, total_points, summary, questions_json, status, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	schema_version  = excluded.schema_version,
	exam_kind       = excluded.exam_kind,
	path_id         = excluded.path_id,
	profile_id      = excluded.profile_id,
	user_id         = excluded.user_id,
	target_language = excluded.target_language,
	duration_mins   = excluded.duration_mins,
	total_points    = excluded.total_points,
	summary         = excluded.summary,
	questions_json  = excluded.questions_json,
	status          = excluded.status,
	updated_at      = excluded.updated_at;
`
	if _, err := r.db.ExecContext(
		ctx, q,
		exam.ID,
		schemaVersion,
		string(exam.EffectiveKind()),
		strings.TrimSpace(exam.PathID),
		exam.ProfileID,
		exam.UserID,
		exam.TargetLanguage,
		durationMins,
		exam.TotalPoints,
		exam.Summary,
		string(questionsJSON),
		string(status),
		formatTime(createdAt),
		formatTime(updatedAt),
	); err != nil {
		return fmt.Errorf("save exam %s: %w", exam.ID, err)
	}
	return nil
}

// GetExam loads a DiagnosticExam by ID.
func (r *Repo) GetExam(ctx context.Context, examID string) (domain.DiagnosticExam, error) {
	const q = `
SELECT id, schema_version, exam_kind, path_id, profile_id, user_id, target_language,
       duration_mins, total_points, summary, questions_json, status, created_at, updated_at
FROM diagnostic_exams
WHERE id = ?;
`
	var (
		exam          domain.DiagnosticExam
		examKindRaw   string
		questionsJSON string
		statusRaw     string
		createdAtRaw  string
		updatedAtRaw  string
	)
	if err := r.db.QueryRowContext(ctx, q, examID).Scan(
		&exam.ID,
		&exam.SchemaVersion,
		&examKindRaw,
		&exam.PathID,
		&exam.ProfileID,
		&exam.UserID,
		&exam.TargetLanguage,
		&exam.DurationMins,
		&exam.TotalPoints,
		&exam.Summary,
		&questionsJSON,
		&statusRaw,
		&createdAtRaw,
		&updatedAtRaw,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.DiagnosticExam{}, fmt.Errorf("get exam %s: %w", examID, ErrNotFound)
		}
		return domain.DiagnosticExam{}, fmt.Errorf("get exam %s: %w", examID, err)
	}

	if err := json.Unmarshal([]byte(questionsJSON), &exam.Questions); err != nil {
		return domain.DiagnosticExam{}, fmt.Errorf("unmarshal questions for exam %s: %w", examID, err)
	}
	exam.Kind = domain.ExamKind(strings.TrimSpace(examKindRaw))
	exam.Status = domain.ExamStatus(statusRaw)

	var err error
	if exam.CreatedAt, err = parseTime(createdAtRaw); err != nil {
		return domain.DiagnosticExam{}, fmt.Errorf("parse exam %s created_at: %w", examID, err)
	}
	if exam.UpdatedAt, err = parseTime(updatedAtRaw); err != nil {
		return domain.DiagnosticExam{}, fmt.Errorf("parse exam %s updated_at: %w", examID, err)
	}
	return exam, nil
}

// UpdateExamStatus transitions a DiagnosticExam's lifecycle status.
func (r *Repo) UpdateExamStatus(ctx context.Context, examID string, status domain.ExamStatus) error {
	if err := validateExamStatus(status); err != nil {
		return fmt.Errorf("update exam status %s: %w", examID, err)
	}

	res, err := r.db.ExecContext(
		ctx,
		`UPDATE diagnostic_exams SET status = ?, updated_at = ? WHERE id = ?;`,
		string(status), formatTime(time.Now().UTC()), examID,
	)
	if err != nil {
		return fmt.Errorf("update exam status %s: %w", examID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected update exam status %s: %w", examID, err)
	}
	if affected == 0 {
		return fmt.Errorf("update exam status %s: %w", examID, ErrNotFound)
	}
	return nil
}

// SaveExamResult inserts or updates the graded ExamResult for an exam.
func (r *Repo) SaveExamResult(ctx context.Context, result domain.ExamResult) error {
	if strings.TrimSpace(result.ExamID) == "" {
		return fmt.Errorf("save exam result: exam_id is required")
	}
	if err := result.Validate(); err != nil {
		return fmt.Errorf("save exam result %s: %w", result.ExamID, err)
	}

	gradedAt := result.GradedAt.UTC()
	if gradedAt.IsZero() {
		gradedAt = time.Now().UTC()
	}

	known := result.KnownConcepts
	if known == nil {
		known = []string{}
	}
	missing := result.MissingConcepts
	if missing == nil {
		missing = []string{}
	}
	mastery := result.ConceptMastery
	if mastery == nil {
		mastery = []domain.ConceptMastery{}
	}
	feedback := result.QuestionFeedback
	if feedback == nil {
		feedback = []domain.QuestionFeedback{}
	}

	knownJSON, err := json.Marshal(known)
	if err != nil {
		return fmt.Errorf("marshal known_concepts for exam %s: %w", result.ExamID, err)
	}
	missingJSON, err := json.Marshal(missing)
	if err != nil {
		return fmt.Errorf("marshal missing_concepts for exam %s: %w", result.ExamID, err)
	}
	masteryJSON, err := json.Marshal(mastery)
	if err != nil {
		return fmt.Errorf("marshal concept_mastery for exam %s: %w", result.ExamID, err)
	}
	feedbackJSON, err := json.Marshal(feedback)
	if err != nil {
		return fmt.Errorf("marshal question_feedback for exam %s: %w", result.ExamID, err)
	}

	const q = `
INSERT INTO exam_results (
	exam_id, profile_id, overall_score, readiness_summary,
	known_concepts_json, missing_concepts_json, concept_mastery_json, question_feedback_json,
	recommended_focus, graded_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(exam_id) DO UPDATE SET
	profile_id             = excluded.profile_id,
	overall_score          = excluded.overall_score,
	readiness_summary      = excluded.readiness_summary,
	known_concepts_json    = excluded.known_concepts_json,
	missing_concepts_json  = excluded.missing_concepts_json,
	concept_mastery_json   = excluded.concept_mastery_json,
	question_feedback_json = excluded.question_feedback_json,
	recommended_focus      = excluded.recommended_focus,
	graded_at              = excluded.graded_at;
`
	if _, err := r.db.ExecContext(
		ctx, q,
		result.ExamID,
		result.ProfileID,
		result.OverallScore,
		result.ReadinessSummary,
		string(knownJSON),
		string(missingJSON),
		string(masteryJSON),
		string(feedbackJSON),
		result.RecommendedFocus,
		formatTime(gradedAt),
	); err != nil {
		return fmt.Errorf("save exam result %s: %w", result.ExamID, err)
	}
	return nil
}

// GetExamResult loads the ExamResult for examID.
func (r *Repo) GetExamResult(ctx context.Context, examID string) (domain.ExamResult, error) {
	const q = `
SELECT exam_id, profile_id, overall_score, readiness_summary,
       known_concepts_json, missing_concepts_json, concept_mastery_json, question_feedback_json,
       recommended_focus, graded_at
FROM exam_results
WHERE exam_id = ?;
`
	var (
		res          domain.ExamResult
		knownJSON    string
		missingJSON  string
		masteryJSON  string
		feedbackJSON string
		gradedAtRaw  string
	)
	if err := r.db.QueryRowContext(ctx, q, examID).Scan(
		&res.ExamID,
		&res.ProfileID,
		&res.OverallScore,
		&res.ReadinessSummary,
		&knownJSON,
		&missingJSON,
		&masteryJSON,
		&feedbackJSON,
		&res.RecommendedFocus,
		&gradedAtRaw,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ExamResult{}, fmt.Errorf("get exam result %s: %w", examID, ErrNotFound)
		}
		return domain.ExamResult{}, fmt.Errorf("get exam result %s: %w", examID, err)
	}

	if err := json.Unmarshal([]byte(knownJSON), &res.KnownConcepts); err != nil {
		return domain.ExamResult{}, fmt.Errorf("unmarshal known_concepts for exam %s: %w", examID, err)
	}
	if err := json.Unmarshal([]byte(missingJSON), &res.MissingConcepts); err != nil {
		return domain.ExamResult{}, fmt.Errorf("unmarshal missing_concepts for exam %s: %w", examID, err)
	}
	if err := json.Unmarshal([]byte(masteryJSON), &res.ConceptMastery); err != nil {
		return domain.ExamResult{}, fmt.Errorf("unmarshal concept_mastery for exam %s: %w", examID, err)
	}
	if err := json.Unmarshal([]byte(feedbackJSON), &res.QuestionFeedback); err != nil {
		return domain.ExamResult{}, fmt.Errorf("unmarshal question_feedback for exam %s: %w", examID, err)
	}

	var err error
	if res.GradedAt, err = parseTime(gradedAtRaw); err != nil {
		return domain.ExamResult{}, fmt.Errorf("parse exam result %s graded_at: %w", examID, err)
	}
	return res, nil
}

func findExistingUser(ctx context.Context, q queryExecer, id, email string) (domain.User, bool, error) {
	const byIDQ = `
SELECT id, google_sub, name, email, avatar_url, gemini_access, created_at, updated_at
FROM users
WHERE id = ?;
`
	u, err := scanUser(q.QueryRowContext(ctx, byIDQ, id))
	if err == nil {
		return u, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return domain.User{}, false, err
	}

	const byEmailQ = `
SELECT id, google_sub, name, email, avatar_url, gemini_access, created_at, updated_at
FROM users
WHERE LOWER(email) = ?;
`
	u, err = scanUser(q.QueryRowContext(ctx, byEmailQ, email))
	if err == nil {
		return u, true, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return domain.User{}, false, nil
	}
	return domain.User{}, false, err
}

func scanUser(s rowScanner) (domain.User, error) {
	var (
		u            domain.User
		geminiInt    int
		createdAtRaw string
		updatedAtRaw string
	)
	if err := s.Scan(
		&u.ID,
		&u.GoogleSub,
		&u.Name,
		&u.Email,
		&u.AvatarURL,
		&geminiInt,
		&createdAtRaw,
		&updatedAtRaw,
	); err != nil {
		return domain.User{}, err
	}
	u.GeminiAccess = geminiInt != 0
	var err error
	if u.CreatedAt, err = parseTime(createdAtRaw); err != nil {
		return domain.User{}, fmt.Errorf("parse user created_at: %w", err)
	}
	if u.UpdatedAt, err = parseTime(updatedAtRaw); err != nil {
		return domain.User{}, fmt.Errorf("parse user updated_at: %w", err)
	}
	return u, nil
}

// ListTracksByUser builds a deduplicated list of TargetLanguageTracks for userID
// (one per target language, e.g. "PHP", "Go", ordered most recently updated first)
// combining each profile with its latest diagnostic exam, exam score, and learning path.
func (r *Repo) ListTracksByUser(ctx context.Context, userID string) (tracks []domain.TargetLanguageTrack, retErr error) {
	const profQ = `
SELECT id, target_language, target_goal, updated_at
FROM profiles
WHERE user_id = ?
ORDER BY updated_at DESC, id ASC;
`
	rows, err := r.db.QueryContext(ctx, profQ, userID)
	if err != nil {
		return nil, fmt.Errorf("list profiles for tracks %s: %w", userID, err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close track profiles rows: %w", closeErr)
		}
	}()

	type profRow struct {
		id             string
		targetLanguage string
		targetGoal     string
		updatedAt      time.Time
	}
	var profs []profRow
	for rows.Next() {
		var (
			p          profRow
			updatedRaw string
		)
		if err := rows.Scan(&p.id, &p.targetLanguage, &p.targetGoal, &updatedRaw); err != nil {
			return nil, fmt.Errorf("scan profile track: %w", err)
		}
		if t, err := parseTime(updatedRaw); err == nil {
			p.updatedAt = t
		}
		profs = append(profs, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate profile tracks: %w", err)
	}

	paths, err := r.ListPathsByUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list paths for tracks %s: %w", userID, err)
	}
	pathByProfile := make(map[string]domain.LearningPath, len(paths))
	for _, lp := range paths {
		if _, exists := pathByProfile[lp.ProfileID]; !exists {
			pathByProfile[lp.ProfileID] = lp
		}
	}

	const examQ = `
SELECT e.id, e.profile_id, e.target_language, e.status, e.duration_mins, e.updated_at,
       COALESCE(er.overall_score, -1)
FROM diagnostic_exams e
LEFT JOIN exam_results er ON er.exam_id = e.id
WHERE e.user_id = ? AND (e.exam_kind = '' OR e.exam_kind = 'diagnostic')
ORDER BY e.updated_at DESC, e.id ASC;
`
	examRows, err := r.db.QueryContext(ctx, examQ, userID)
	if err != nil {
		return nil, fmt.Errorf("list exams for tracks %s: %w", userID, err)
	}
	defer func() {
		if closeErr := examRows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close track exams rows: %w", closeErr)
		}
	}()

	type examRow struct {
		id             string
		profileID      string
		targetLanguage string
		status         domain.ExamStatus
		durationMins   int
		updatedAt      time.Time
		score          int
	}
	examByProfile := make(map[string]examRow)
	var orphanExams []examRow
	for examRows.Next() {
		var (
			e          examRow
			statusRaw  string
			updatedRaw string
		)
		if err := examRows.Scan(&e.id, &e.profileID, &e.targetLanguage, &statusRaw, &e.durationMins, &updatedRaw, &e.score); err != nil {
			return nil, fmt.Errorf("scan exam track: %w", err)
		}
		e.status = domain.ExamStatus(statusRaw)
		if t, err := parseTime(updatedRaw); err == nil {
			e.updatedAt = t
		}
		if e.profileID != "" {
			if _, exists := examByProfile[e.profileID]; !exists {
				examByProfile[e.profileID] = e
			}
		} else {
			orphanExams = append(orphanExams, e)
		}
	}
	if err := examRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate exam tracks: %w", err)
	}

	seenLang := make(map[string]bool)
	for _, p := range profs {
		lang := strings.TrimSpace(p.targetLanguage)
		ex, hasExam := examByProfile[p.id]
		if lang == "" && hasExam {
			lang = strings.TrimSpace(ex.targetLanguage)
		}
		if lang == "" {
			lang = strings.TrimSpace(p.targetGoal)
		}
		if lang == "" {
			lang = "Target Stack"
		}
		key := strings.ToLower(lang)
		if seenLang[key] {
			continue
		}
		seenLang[key] = true

		tr := domain.TargetLanguageTrack{
			TargetLanguage: lang,
			TargetGoal:     strings.TrimSpace(p.targetGoal),
			ProfileID:      p.id,
			UpdatedAt:      p.updatedAt,
		}
		if hasExam {
			tr.ExamID = ex.id
			tr.ExamStatus = ex.status
			tr.ExamDurationMins = domain.NormalizeExamDuration(ex.durationMins)
			if ex.score >= 0 {
				tr.ExamScore = ex.score
				tr.HasExamResult = true
			}
			if ex.updatedAt.After(tr.UpdatedAt) {
				tr.UpdatedAt = ex.updatedAt
			}
		}
		if lp, hasPath := pathByProfile[p.id]; hasPath {
			tr.PathID = lp.ID
			tr.CapstoneTitle = lp.CapstoneProject
			tr.TotalSteps = len(lp.Steps)
			tr.TotalMins = lp.TotalMins
			for _, st := range lp.Steps {
				if st.Status == domain.StepCompleted || st.Status == domain.StepSkipped {
					tr.CompletedSteps++
				}
			}
			if lp.UpdatedAt.After(tr.UpdatedAt) {
				tr.UpdatedAt = lp.UpdatedAt
			}
			if cert, cErr := r.GetCertificateByPath(ctx, lp.ID); cErr == nil {
				tr.CertificateCode = cert.CredentialCode
			}
		}
		tracks = append(tracks, tr)
	}

	for _, ex := range orphanExams {
		lang := strings.TrimSpace(ex.targetLanguage)
		if lang == "" {
			lang = "Target Stack"
		}
		key := strings.ToLower(lang)
		if seenLang[key] {
			continue
		}
		seenLang[key] = true
		tracks = append(tracks, domain.TargetLanguageTrack{
			TargetLanguage:   lang,
			ExamID:           ex.id,
			ExamStatus:       ex.status,
			ExamDurationMins: domain.NormalizeExamDuration(ex.durationMins),
			ExamScore:        max(ex.score, 0),
			HasExamResult:    ex.score >= 0,
			UpdatedAt:        ex.updatedAt,
		})
	}
	return tracks, nil
}

// RecoverStaleGeneratingExams marks any exams left in "generating" state from a
// prior interrupted server run as "error" so users can immediately click Rerun.
func (r *Repo) RecoverStaleGeneratingExams(ctx context.Context) (int64, error) {
	now := formatTime(time.Now().UTC())
	res, err := r.db.ExecContext(
		ctx,
		`UPDATE diagnostic_exams SET status = ?, summary = ?, updated_at = ? WHERE status = ?;`,
		string(domain.ExamStatusError),
		"Exam generation was interrupted by a server restart. Click Rerun AI Generation to retry.",
		now,
		string(domain.ExamStatusGenerating),
	)
	if err != nil {
		return 0, fmt.Errorf("recover stale generating exams: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func validateExamStatus(status domain.ExamStatus) error {
	switch status {
	case domain.ExamStatusGenerating,
		domain.ExamStatusPending,
		domain.ExamStatusSubmitted,
		domain.ExamStatusGraded,
		domain.ExamStatusIncomplete,
		domain.ExamStatusFailed,
		domain.ExamStatusError:
		return nil
	default:
		return fmt.Errorf("invalid exam status %q", status)
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
