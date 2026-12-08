package http_test

import (
	"context"
	"encoding/json"
	stdhttp "net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"athena/internal/domain"
)

func TestFinalCertificationExamAndPublicCertificateFlow(t *testing.T) {
	env := newTestEnv(t, "nonexistent-agy-bin")
	lp := seedSequentialPath(t, env)
	ctx := context.Background()

	// Seed an initial graded diagnostic exam (50%) so the certificate records Before -> After growth.
	diagExam := domain.DiagnosticExam{
		ID:             "exam-diag-baseline",
		Kind:           domain.ExamKindDiagnostic,
		ProfileID:      lp.ProfileID,
		UserID:         env.userID,
		TargetLanguage: "Go",
		DurationMins:   60,
		Summary:        "Initial Go Diagnostic",
		Status:         domain.ExamStatusGraded,
		Questions: []domain.ExamQuestion{
			{ID: "dq1", Category: domain.ExamCategoryGeneral, QuestionType: domain.QuestionTypeMultipleChoice, Concept: "Channels", Prompt: "Q?", Choices: []domain.ExamChoice{{ID: "opt-1", Label: "A", Text: "Yes"}}, CorrectChoiceIDs: []string{"opt-1"}},
		},
	}
	if err := env.repo.SaveExam(ctx, diagExam); err != nil {
		t.Fatalf("save diagnostic exam: %v", err)
	}
	if err := env.repo.SaveExamResult(ctx, domain.ExamResult{
		ExamID:           diagExam.ID,
		ProfileID:        lp.ProfileID,
		OverallScore:     50,
		ReadinessSummary: "Baseline 50%",
		ConceptMastery: []domain.ConceptMastery{
			{Concept: "Channels", Level: domain.MasteryPartial, Score: 50, Evidence: "Partial"},
		},
		GradedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("save diagnostic result: %v", err)
	}

	// 1. Attempting to start Final Certification Exam before 100% completion is blocked (403).
	lockedReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/final-exam", nil)
	lockedReq.Header.Set("Accept", "application/json")
	lockedRec := httptest.NewRecorder()
	env.doAuth(lockedRec, lockedReq)
	if lockedRec.Code != stdhttp.StatusForbidden {
		t.Fatalf("POST /api/paths/%s/final-exam before 100%% completion: expected 403, got %d", lp.ID, lockedRec.Code)
	}

	// 2. Complete all chapters in the path.
	for _, st := range lp.Steps {
		if err := env.repo.UpdateStepStatus(ctx, lp.ID, st.ID, domain.StepCompleted); err != nil {
			t.Fatalf("complete step %s: %v", st.ID, err)
		}
	}

	// 3. Starting Final Certification Exam now succeeds (202 Accepted) and creates a 30-min final exam.
	startReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/final-exam", nil)
	startReq.Header.Set("Accept", "application/json")
	startRec := httptest.NewRecorder()
	env.doAuth(startRec, startReq)
	if startRec.Code != stdhttp.StatusAccepted {
		t.Fatalf("POST /api/paths/%s/final-exam after 100%%: expected 202, got %d: %s", lp.ID, startRec.Code, startRec.Body.String())
	}
	var startPayload struct {
		ExamID       string `json:"exam_id"`
		Kind         string `json:"kind"`
		DurationMins int    `json:"duration_mins"`
	}
	if err := json.Unmarshal(startRec.Body.Bytes(), &startPayload); err != nil {
		t.Fatalf("decode final exam start json: %v", err)
	}
	if startPayload.ExamID == "" || startPayload.Kind != string(domain.ExamKindFinal) || startPayload.DurationMins != domain.DefaultFinalExamDurationMins {
		t.Fatalf("unexpected final exam payload: %+v", startPayload)
	}

	// 4. Seed a deterministic single-MCQ final exam linked to this path and submit the correct answer -> 100% -> mints Certificate!
	finalExam := domain.DiagnosticExam{
		ID:             "final-pass-1",
		Kind:           domain.ExamKindFinal,
		PathID:         lp.ID,
		ProfileID:      lp.ProfileID,
		UserID:         env.userID,
		TargetLanguage: "Go",
		DurationMins:   domain.DefaultFinalExamDurationMins,
		Summary:        "Final Go Mastery Exam",
		Status:         domain.ExamStatusPending,
		Questions: []domain.ExamQuestion{
			{
				ID:               "fq1",
				Category:         domain.ExamCategoryGeneral,
				QuestionType:     domain.QuestionTypeMultipleChoice,
				Concept:          "Channels",
				Prompt:           "How do unbuffered channels synchronize goroutines?",
				Choices:          []domain.ExamChoice{{ID: "opt-1", Label: "A", Text: "Send blocks until a receiver is ready"}, {ID: "opt-2", Label: "B", Text: "They buffer infinitely"}},
				CorrectChoiceIDs: []string{"opt-1"},
				Points:           100,
				Rubric:           "Correct choice is opt-1 (A).",
			},
		},
	}
	if err := env.repo.SaveExam(ctx, finalExam); err != nil {
		t.Fatalf("save final exam: %v", err)
	}

	submitForm := url.Values{
		"choice_fq1": {"Send blocks until a receiver is ready"},
	}
	submitReq := httptest.NewRequest(stdhttp.MethodPost, "/api/exams/"+finalExam.ID+"/submit", strings.NewReader(submitForm.Encode()))
	submitReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	submitReq.Header.Set("Accept", "application/json")
	submitRec := httptest.NewRecorder()
	env.doAuth(submitRec, submitReq)
	if submitRec.Code != stdhttp.StatusOK {
		t.Fatalf("POST /api/exams/%s/submit: expected 200, got %d: %s", finalExam.ID, submitRec.Code, submitRec.Body.String())
	}

	// 5. GET /paths/{id}/certificate redirects to the public /certificates/{code} URL.
	pathCertReq := httptest.NewRequest(stdhttp.MethodGet, "/paths/"+lp.ID+"/certificate", nil)
	pathCertRec := httptest.NewRecorder()
	env.doAuth(pathCertRec, pathCertReq)
	if pathCertRec.Code != stdhttp.StatusSeeOther {
		t.Fatalf("GET /paths/%s/certificate: expected 303 redirect, got %d", lp.ID, pathCertRec.Code)
	}
	certURL := pathCertRec.Header().Get("Location")
	if !strings.HasPrefix(certURL, "/certificates/ATH-") {
		t.Fatalf("expected redirect to /certificates/ATH-..., got %q", certURL)
	}

	// 6. Unauthenticated public verification GET /certificates/{code} succeeds (200 OK).
	pubReq := httptest.NewRequest(stdhttp.MethodGet, certURL, nil)
	pubRec := httptest.NewRecorder()
	env.server.ServeHTTP(pubRec, pubReq)
	if pubRec.Code != stdhttp.StatusOK {
		t.Fatalf("public GET %s: expected 200 OK, got %d", certURL, pubRec.Code)
	}
	pubHTML := pubRec.Body.String()
	for _, want := range []string{
		"ATHENA TECHNICAL CERTIFICATION",
		"Test Dev",
		"Concurrent Worker Pool",
		"CERTIFIED",
		"100%",
		"50%",
		"+50% Growth",
		"Verified Competency Transcript",
		"Channels",
	} {
		if !strings.Contains(pubHTML, want) {
			t.Fatalf("public certificate page missing %q", want)
		}
	}

	// 7. Public JSON verification strips private user_id/profile_id.
	pubJSONReq := httptest.NewRequest(stdhttp.MethodGet, certURL, nil)
	pubJSONReq.Header.Set("Accept", "application/json")
	pubJSONRec := httptest.NewRecorder()
	env.server.ServeHTTP(pubJSONRec, pubJSONReq)
	if pubJSONRec.Code != stdhttp.StatusOK {
		t.Fatalf("public JSON GET %s: expected 200, got %d", certURL, pubJSONRec.Code)
	}
	var pubCert domain.Certificate
	if err := json.Unmarshal(pubJSONRec.Body.Bytes(), &pubCert); err != nil {
		t.Fatalf("decode public cert json: %v", err)
	}
	if pubCert.UserID != "" || pubCert.ProfileID != "" {
		t.Fatalf("public certificate JSON must strip user_id/profile_id, got user_id=%q profile_id=%q", pubCert.UserID, pubCert.ProfileID)
	}
	if pubCert.FinalScore != 100 || pubCert.DiagnosticScore != 50 {
		t.Fatalf("unexpected public cert scores: diag=%d final=%d", pubCert.DiagnosticScore, pubCert.FinalScore)
	}
}
