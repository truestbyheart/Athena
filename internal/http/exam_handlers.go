package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	stdhttp "net/http"
	"strings"
	"time"

	"athena/internal/domain"
	"athena/internal/repo"
	"athena/internal/ui"
)

func (s *Server) parseOnboardingProfile(w stdhttp.ResponseWriter, r *stdhttp.Request, user *domain.User) (domain.SkillProfile, error) {
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		return domain.SkillProfile{}, errors.New("Invalid form submission.")
	}

	stack := collectStackSkills(r.Form["current_stack"], r.FormValue("custom_stack"))
	targetLang := strings.TrimSpace(r.FormValue("target_language"))
	targetGoal := strings.TrimSpace(r.FormValue("target_goal"))
	if targetGoal == "" && targetLang != "" {
		targetGoal = fmt.Sprintf("Master %s for production engineering", targetLang)
	}
	if targetLang == "" && targetGoal != "" {
		targetLang = targetGoal
	}

	name := strings.TrimSpace(r.FormValue("name"))
	email := strings.TrimSpace(r.FormValue("email"))
	var userID string
	if user != nil {
		userID = user.ID
		if name == "" {
			name = user.Name
		}
		if email == "" {
			email = user.Email
		}
	}

	now := time.Now().UTC()
	profile := domain.SkillProfile{
		ID:             newID("prof"),
		UserID:         userID,
		Name:           name,
		Email:          email,
		FocusField:     strings.TrimSpace(r.FormValue("focus_field")),
		Industry:       strings.TrimSpace(r.FormValue("industry")),
		TargetLanguage: targetLang,
		CurrentStack:   stack,
		Experience:     strings.TrimSpace(r.FormValue("experience")),
		TargetGoal:     targetGoal,
		TargetDocs:     strings.TrimSpace(r.FormValue("target_docs")),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := profile.Validate(); err != nil {
		return domain.SkillProfile{}, err
	}
	return profile, nil
}

func (s *Server) handleGenerateExam(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	user := s.currentUser(r)
	profile, err := s.parseOnboardingProfile(w, r, user)
	if err != nil {
		renderComponent(r.Context(), w, stdhttp.StatusBadRequest, ui.ErrorBanner(err.Error(), false))
		return
	}

	if !s.acquireJobSlot() {
		renderComponent(r.Context(), w, stdhttp.StatusTooManyRequests, ui.ErrorBanner("Athena is currently busy processing other requests. Please retry in a moment.", false))
		return
	}

	if err := s.repo.SaveProfile(r.Context(), profile); err != nil {
		s.releaseJobSlot()
		slog.Error("save profile for exam", "profile_id", profile.ID, "err", err)
		renderComponent(r.Context(), w, stdhttp.StatusInternalServerError, ui.ErrorBanner("Failed to save developer profile.", false))
		return
	}

	jobID := newID("job")
	examID := newID("exam")
	s.registerExamJob(jobID, profile.UserID, profile.ID, examID)

	slog.Info("diagnostic_exam_generation_started",
		"req_id", RequestIDFromContext(r.Context()),
		"job_id", jobID,
		"exam_id", examID,
		"profile_id", profile.ID,
		"target_language", profile.TargetLanguage,
		"focus_field", profile.FocusField,
		"industry", profile.Industry,
	)

	s.wg.Add(1)
	go s.runExamGenerationJob(jobID, examID, profile)

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.ExamStreamPanel(jobID, examID))
}

func (s *Server) runExamGenerationJob(jobID, examID string, profile domain.SkillProfile) {
	defer s.wg.Done()
	defer s.releaseJobSlot()
	start := time.Now()

	bgCtx, cancel := s.newBackgroundContext()
	defer cancel()

	exam, usedFallback, err := s.runner.GenerateExam(bgCtx, profile.ID, jobID, profile, s.graph)
	if err != nil {
		slog.Error("generate diagnostic exam failed", "job_id", jobID, "exam_id", examID, "err", err)
		if s.broker != nil {
			s.broker.Publish(domain.AgentEvent{
				JobID:     jobID,
				Type:      domain.EventError,
				Payload:   err.Error(),
				Timestamp: time.Now().UTC(),
			})
		}
		s.completeJob(jobID, true, true, "Failed to generate diagnostic exam.")
		return
	}

	exam.ID = examID
	exam.ProfileID = profile.ID
	exam.UserID = profile.UserID
	if exam.Status == "" {
		exam.Status = domain.ExamStatusPending
	}

	saveCtx, saveCancel := context.WithTimeout(context.Background(), persistTimeout)
	defer saveCancel()

	if err := s.repo.SaveExam(saveCtx, exam); err != nil {
		slog.Error("save diagnostic exam", "job_id", jobID, "exam_id", examID, "err", err)
		if s.broker != nil {
			s.broker.Publish(domain.AgentEvent{
				JobID:     jobID,
				Type:      domain.EventError,
				Payload:   "Failed to save diagnostic exam.",
				Timestamp: time.Now().UTC(),
			})
		}
		s.completeJob(jobID, usedFallback, true, "Failed to save diagnostic exam.")
		return
	}

	slog.Info("diagnostic_exam_generation_completed",
		"job_id", jobID,
		"exam_id", examID,
		"profile_id", profile.ID,
		"questions_count", len(exam.Questions),
		"used_fallback", usedFallback,
		"duration_ms", time.Since(start).Milliseconds(),
	)

	if s.broker != nil {
		s.broker.Publish(domain.AgentEvent{
			JobID:     jobID,
			Type:      domain.EventDone,
			Payload:   "persisted",
			Timestamp: time.Now().UTC(),
		})
	}
	s.completeJob(jobID, usedFallback, false, "")
}

func (s *Server) handleExamPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	examID := strings.TrimSpace(r.PathValue("id"))
	exam, err := s.repo.GetExam(r.Context(), examID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "diagnostic exam not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("get diagnostic exam", "exam_id", examID, "err", err)
		stdhttp.Error(w, "failed to load diagnostic exam", stdhttp.StatusInternalServerError)
		return
	}

	if !s.requireOwner(w, r, exam.UserID) {
		return
	}

	profile, err := s.repo.GetProfile(r.Context(), exam.ProfileID)
	if err != nil && !errors.Is(err, repo.ErrNotFound) {
		slog.Error("get profile for exam", "profile_id", exam.ProfileID, "err", err)
	}

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.ExamPage(s.currentUser(r), profile, exam))
}

func (s *Server) handleSubmitExam(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	examID := strings.TrimSpace(r.PathValue("id"))
	exam, err := s.repo.GetExam(r.Context(), examID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "diagnostic exam not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("get exam for submit", "exam_id", examID, "err", err)
		stdhttp.Error(w, "failed to load diagnostic exam", stdhttp.StatusInternalServerError)
		return
	}
	if !s.requireOwner(w, r, exam.UserID) {
		return
	}

	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		stdhttp.Error(w, "invalid exam submission", stdhttp.StatusBadRequest)
		return
	}

	claimed, err := s.repo.ClaimExamForGrading(r.Context(), exam.ID)
	if err != nil {
		slog.Error("claim exam for grading", "exam_id", exam.ID, "err", err)
		stdhttp.Error(w, "failed to claim diagnostic exam", stdhttp.StatusInternalServerError)
		return
	}
	if !claimed {
		stdhttp.Error(w, "diagnostic exam has already been submitted or graded", stdhttp.StatusConflict)
		return
	}

	if !s.acquireJobSlot() {
		revertCtx, revertCancel := context.WithTimeout(context.Background(), persistTimeout)
		_ = s.repo.RevertExamToPending(revertCtx, exam.ID)
		revertCancel()
		stdhttp.Error(w, "server busy; please retry submitting shortly", stdhttp.StatusTooManyRequests)
		return
	}
	defer s.releaseJobSlot()

	answers := make([]domain.ExamAnswer, 0, len(exam.Questions))
	for _, q := range exam.Questions {
		ans := strings.TrimSpace(r.FormValue("answer_" + q.ID))
		if note := strings.TrimSpace(r.FormValue("note_" + q.ID)); note != "" {
			if ans != "" {
				ans = ans + "\n" + note
			} else {
				ans = note
			}
		}
		answers = append(answers, domain.ExamAnswer{
			QuestionID: q.ID,
			Answer:     ans,
		})
	}

	profile, _ := s.repo.GetProfile(r.Context(), exam.ProfileID)
	submission := domain.ExamSubmission{
		ExamID:      exam.ID,
		Answers:     answers,
		SubmittedAt: time.Now().UTC(),
	}

	jobID := newID("grade")
	result, usedFallback, err := s.runner.GradeExam(r.Context(), exam.ProfileID, jobID, profile, exam, submission)
	if err != nil {
		slog.Error("grade exam failed", "exam_id", exam.ID, "err", err)
		revertCtx, revertCancel := context.WithTimeout(context.Background(), persistTimeout)
		_ = s.repo.RevertExamToPending(revertCtx, exam.ID)
		revertCancel()
		stdhttp.Error(w, "failed to grade diagnostic exam", stdhttp.StatusInternalServerError)
		return
	}

	result.ExamID = exam.ID
	result.ProfileID = exam.ProfileID
	saveCtx, saveCancel := context.WithTimeout(context.Background(), persistTimeout)
	defer saveCancel()
	if err := s.repo.SaveExamResultAndMarkGraded(saveCtx, result); err != nil {
		slog.Error("save exam result and mark graded", "exam_id", exam.ID, "err", err)
		_ = s.repo.RevertExamToPending(saveCtx, exam.ID)
		stdhttp.Error(w, "failed to save exam results", stdhttp.StatusInternalServerError)
		return
	}

	slog.Info("diagnostic_exam_graded",
		"req_id", RequestIDFromContext(r.Context()),
		"exam_id", exam.ID,
		"overall_score", result.OverallScore,
		"known_count", len(result.KnownConcepts),
		"missing_count", len(result.MissingConcepts),
		"used_fallback", usedFallback,
	)

	redirectURL := fmt.Sprintf("/exams/%s/results", exam.ID)
	if usedFallback {
		redirectURL += "?fallback=1"
	}
	stdhttp.Redirect(w, r, redirectURL, stdhttp.StatusSeeOther)
}

func (s *Server) handleExamResultsPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	examID := strings.TrimSpace(r.PathValue("id"))
	exam, err := s.repo.GetExam(r.Context(), examID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "diagnostic exam not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("get exam for results", "exam_id", examID, "err", err)
		stdhttp.Error(w, "failed to load diagnostic exam", stdhttp.StatusInternalServerError)
		return
	}
	if !s.requireOwner(w, r, exam.UserID) {
		return
	}

	result, err := s.repo.GetExamResult(r.Context(), examID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Redirect(w, r, "/exams/"+examID, stdhttp.StatusSeeOther)
			return
		}
		slog.Error("get exam result", "exam_id", examID, "err", err)
		stdhttp.Error(w, "failed to load exam results", stdhttp.StatusInternalServerError)
		return
	}

	profile, _ := s.repo.GetProfile(r.Context(), exam.ProfileID)
	usedFallback := r.URL.Query().Get("fallback") == "1"
	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.ExamResultPage(s.currentUser(r), profile, exam, result, usedFallback))
}

func (s *Server) handleGeneratePlanFromExam(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	examID := strings.TrimSpace(r.PathValue("id"))
	exam, err := s.repo.GetExam(r.Context(), examID)
	if err != nil {
		renderComponent(r.Context(), w, stdhttp.StatusNotFound, ui.ErrorBanner("Diagnostic exam not found.", false))
		return
	}
	if !s.requireOwner(w, r, exam.UserID) {
		return
	}
	if !s.acquireJobSlot() {
		renderComponent(r.Context(), w, stdhttp.StatusTooManyRequests, ui.ErrorBanner("Athena is currently busy. Please retry in a moment.", false))
		return
	}
	result, err := s.repo.GetExamResult(r.Context(), examID)
	if err != nil {
		s.releaseJobSlot()
		renderComponent(r.Context(), w, stdhttp.StatusBadRequest, ui.ErrorBanner("Please complete and submit the diagnostic exam first.", false))
		return
	}
	profile, err := s.repo.GetProfile(r.Context(), exam.ProfileID)
	if err != nil {
		s.releaseJobSlot()
		renderComponent(r.Context(), w, stdhttp.StatusNotFound, ui.ErrorBanner("Developer profile not found.", false))
		return
	}

	jobID := newID("job")
	pathID := jobID
	s.registerJob(jobID, profile.UserID, profile.ID, pathID)

	slog.Info("exam_grounded_plan_started",
		"req_id", RequestIDFromContext(r.Context()),
		"job_id", jobID,
		"exam_id", examID,
		"path_id", pathID,
		"profile_id", profile.ID,
		"exam_score", result.OverallScore,
	)

	s.wg.Add(1)
	go s.runGenerationJobWithExam(jobID, pathID, profile, &result)

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.LiveStreamPanel(jobID, pathID))
}
