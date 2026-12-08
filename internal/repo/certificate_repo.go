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

// SaveCertificate atomically inserts or updates a verifiable Athena Mastery Certificate
// keyed uniquely by path_id. When a certificate already exists for path_id, its
// immutable ID, CredentialCode, and IssuedAt are preserved and the payload is only
// upgraded when the new FinalScore is >= the existing score (never downgrading).
func (r *Repo) SaveCertificate(ctx context.Context, cert domain.Certificate) (retErr error) {
	cert.ID = strings.TrimSpace(cert.ID)
	cert.CredentialCode = strings.ToUpper(strings.TrimSpace(cert.CredentialCode))
	cert.UserID = strings.TrimSpace(cert.UserID)
	cert.ProfileID = strings.TrimSpace(cert.ProfileID)
	cert.PathID = strings.TrimSpace(cert.PathID)
	cert.FinalExamID = strings.TrimSpace(cert.FinalExamID)

	if err := cert.Validate(); err != nil {
		return fmt.Errorf("save certificate: %w", err)
	}
	issuedAt := cert.IssuedAt.UTC()
	if issuedAt.IsZero() {
		issuedAt = time.Now().UTC()
		cert.IssuedAt = issuedAt
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx save certificate %s: %w", cert.ID, err)
	}
	defer rollbackTx(tx, &retErr)

	var existingRaw string
	err = tx.QueryRowContext(ctx, `SELECT payload_json FROM certificates WHERE path_id = ?;`, cert.PathID).Scan(&existingRaw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("lookup existing certificate for path %s: %w", cert.PathID, err)
	}
	if err == nil {
		var existing domain.Certificate
		if uErr := json.Unmarshal([]byte(existingRaw), &existing); uErr == nil {
			// Never downgrade a higher score or break already-shared credential links.
			if cert.FinalScore < existing.FinalScore {
				return tx.Commit()
			}
			cert.ID = existing.ID
			cert.CredentialCode = strings.ToUpper(strings.TrimSpace(existing.CredentialCode))
			if !existing.IssuedAt.IsZero() {
				cert.IssuedAt = existing.IssuedAt
				issuedAt = existing.IssuedAt.UTC()
			}
		}
		raw, mErr := json.Marshal(cert)
		if mErr != nil {
			return fmt.Errorf("marshal updated certificate %s: %w", cert.ID, mErr)
		}
		if _, uErr := tx.ExecContext(
			ctx,
			`UPDATE certificates SET final_exam_id = ?, payload_json = ? WHERE path_id = ?;`,
			cert.FinalExamID, string(raw), cert.PathID,
		); uErr != nil {
			return fmt.Errorf("update certificate %s: %w", cert.ID, uErr)
		}
		return tx.Commit()
	}

	raw, err := json.Marshal(cert)
	if err != nil {
		return fmt.Errorf("marshal certificate %s: %w", cert.ID, err)
	}
	const insertQ = `
INSERT INTO certificates (
	id, credential_code, user_id, profile_id, path_id, final_exam_id, payload_json, issued_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?);
`
	if _, err := tx.ExecContext(
		ctx, insertQ,
		cert.ID,
		cert.CredentialCode,
		cert.UserID,
		cert.ProfileID,
		cert.PathID,
		cert.FinalExamID,
		string(raw),
		formatTime(issuedAt),
	); err != nil {
		return fmt.Errorf("insert certificate %s: %w", cert.ID, err)
	}
	return tx.Commit()
}

// GetCertificateByPath loads the Certificate minted for pathID.
func (r *Repo) GetCertificateByPath(ctx context.Context, pathID string) (domain.Certificate, error) {
	return r.loadCertificateByQuery(ctx, `SELECT payload_json FROM certificates WHERE path_id = ?;`, strings.TrimSpace(pathID))
}

// GetCertificateByCode loads a Certificate by its public credential code using idx_certificates_code.
func (r *Repo) GetCertificateByCode(ctx context.Context, code string) (domain.Certificate, error) {
	normalized := strings.ToUpper(strings.TrimSpace(code))
	return r.loadCertificateByQuery(ctx, `SELECT payload_json FROM certificates WHERE credential_code = ?;`, normalized)
}

func (r *Repo) loadCertificateByQuery(ctx context.Context, q, arg string) (domain.Certificate, error) {
	if arg == "" {
		return domain.Certificate{}, fmt.Errorf("load certificate: %w", ErrNotFound)
	}
	var raw string
	if err := r.db.QueryRowContext(ctx, q, arg).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Certificate{}, fmt.Errorf("load certificate %q: %w", arg, ErrNotFound)
		}
		return domain.Certificate{}, fmt.Errorf("load certificate %q: %w", arg, err)
	}
	var cert domain.Certificate
	if err := json.Unmarshal([]byte(raw), &cert); err != nil {
		return domain.Certificate{}, fmt.Errorf("unmarshal certificate %q: %w", arg, err)
	}
	return cert, nil
}

// GetLatestDiagnosticExamResultByProfile returns the most recent graded diagnostic
// (non-final) ExamResult for profileID so certificates can show Before vs After growth.
func (r *Repo) GetLatestDiagnosticExamResultByProfile(ctx context.Context, profileID string) (domain.ExamResult, error) {
	profileID = strings.TrimSpace(profileID)
	if profileID == "" {
		return domain.ExamResult{}, fmt.Errorf("get latest diagnostic result: %w", ErrNotFound)
	}
	const q = `
SELECT de.id
FROM diagnostic_exams de
JOIN exam_results er ON er.exam_id = de.id
WHERE de.profile_id = ? AND (de.exam_kind = '' OR de.exam_kind = 'diagnostic')
ORDER BY er.graded_at DESC, de.created_at DESC
LIMIT 1;
`
	var examID string
	if err := r.db.QueryRowContext(ctx, q, profileID).Scan(&examID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ExamResult{}, fmt.Errorf("latest diagnostic result for profile %s: %w", profileID, ErrNotFound)
		}
		return domain.ExamResult{}, fmt.Errorf("latest diagnostic result for profile %s: %w", profileID, err)
	}
	return r.GetExamResult(ctx, examID)
}

// GetLatestPassingFinalExamByPath returns the highest-scoring passing graded Final
// Certification Exam and its ExamResult for pathID (used for idempotent certificate recovery).
func (r *Repo) GetLatestPassingFinalExamByPath(ctx context.Context, pathID string) (domain.DiagnosticExam, domain.ExamResult, error) {
	pathID = strings.TrimSpace(pathID)
	if pathID == "" {
		return domain.DiagnosticExam{}, domain.ExamResult{}, fmt.Errorf("get passing final exam: %w", ErrNotFound)
	}
	const q = `
SELECT de.id
FROM diagnostic_exams de
JOIN exam_results er ON er.exam_id = de.id
WHERE de.path_id = ? AND de.exam_kind = 'final' AND de.status = 'graded' AND er.overall_score >= ?
ORDER BY er.overall_score DESC, er.graded_at DESC
LIMIT 1;
`
	var examID string
	if err := r.db.QueryRowContext(ctx, q, pathID, domain.FinalExamPassThresholdPct).Scan(&examID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.DiagnosticExam{}, domain.ExamResult{}, fmt.Errorf("passing final exam for path %s: %w", pathID, ErrNotFound)
		}
		return domain.DiagnosticExam{}, domain.ExamResult{}, fmt.Errorf("passing final exam for path %s: %w", pathID, err)
	}
	exam, err := r.GetExam(ctx, examID)
	if err != nil {
		return domain.DiagnosticExam{}, domain.ExamResult{}, err
	}
	res, err := r.GetExamResult(ctx, examID)
	if err != nil {
		return domain.DiagnosticExam{}, domain.ExamResult{}, err
	}
	return exam, res, nil
}
