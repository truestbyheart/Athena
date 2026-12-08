package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// FinalExamPassThresholdPct is the minimum score on the Final Certification Exam
	// required to mint an Athena Mastery Certificate.
	FinalExamPassThresholdPct = 80
	// DefaultFinalExamDurationMins is the default duration (30 min) for a Final Certification Exam.
	DefaultFinalExamDurationMins = 30
)

// ExamKind distinguishes an up-front diagnostic exam from a post-completion final certification exam.
type ExamKind string

const (
	ExamKindDiagnostic ExamKind = "diagnostic"
	ExamKindFinal      ExamKind = "final"
)

// CompetencyDelta compares a learner's initial diagnostic score against their
// final certification mastery score for a single concept.
type CompetencyDelta struct {
	Concept         string       `json:"concept"`
	DiagnosticScore int          `json:"diagnostic_score"`
	FinalScore      int          `json:"final_score"`
	Level           MasteryLevel `json:"level"`
}

// Certificate represents a verifiable Athena Technical Mastery Credential minted
// after a developer completes 100% of a learning path's chapters and passes the
// proctored Final Certification Exam (>= 80%).
type Certificate struct {
	ID                string            `json:"id"`
	CredentialCode    string            `json:"credential_code"`
	UserID            string            `json:"user_id,omitempty"`
	ProfileID         string            `json:"profile_id,omitempty"`
	PathID            string            `json:"path_id"`
	FinalExamID       string            `json:"final_exam_id"`
	RecipientName     string            `json:"recipient_name"`
	TargetLanguage    string            `json:"target_language"`
	TrackTitle        string            `json:"track_title"`
	CapstoneProject   string            `json:"capstone_project"`
	DiagnosticScore   int               `json:"diagnostic_score"`
	FinalScore        int               `json:"final_score"`
	ChaptersCompleted int               `json:"chapters_completed"`
	TotalChapters     int               `json:"total_chapters"`
	MasteredConcepts  []string          `json:"mastered_concepts"`
	Transcript        []CompetencyDelta `json:"transcript"`
	IssuedAt          time.Time         `json:"issued_at"`
}

// ScoreGrowth returns the improvement from DiagnosticScore to FinalScore.
func (c Certificate) ScoreGrowth() int {
	return c.FinalScore - c.DiagnosticScore
}

// Validate checks required Certificate fields.
func (c Certificate) Validate() error {
	if strings.TrimSpace(c.ID) == "" {
		return errors.New("certificate id is required")
	}
	if strings.TrimSpace(c.CredentialCode) == "" {
		return errors.New("credential_code is required")
	}
	if strings.TrimSpace(c.PathID) == "" {
		return errors.New("path_id is required")
	}
	if strings.TrimSpace(c.FinalExamID) == "" {
		return errors.New("final_exam_id is required")
	}
	if strings.TrimSpace(c.RecipientName) == "" {
		return errors.New("recipient_name is required")
	}
	if strings.TrimSpace(c.TargetLanguage) == "" {
		return errors.New("target_language is required")
	}
	if c.FinalScore < FinalExamPassThresholdPct || c.FinalScore > 100 {
		return fmt.Errorf("final_score must be %d..100, got %d", FinalExamPassThresholdPct, c.FinalScore)
	}
	return nil
}

// FormatCredentialCode builds a readable, URL-safe credential code like ATH-2026-GO-8F3A9C.
func FormatCredentialCode(targetLang string, issuedAt time.Time, hexSuffix string) string {
	year := issuedAt.UTC().Year()
	if year <= 0 {
		year = time.Now().UTC().Year()
	}
	var langTag strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(targetLang)) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			langTag.WriteRune(r)
			if langTag.Len() >= 4 {
				break
			}
		}
	}
	tag := langTag.String()
	if tag == "" {
		tag = "DEV"
	}
	suf := strings.ToUpper(strings.TrimSpace(hexSuffix))
	if len(suf) > 6 {
		suf = suf[:6]
	}
	if suf == "" {
		suf = "000000"
	}
	return fmt.Sprintf("ATH-%d-%s-%s", year, tag, suf)
}
