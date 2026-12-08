package http

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	stdhttp "net/http"
	"net/url"
	"strings"
	"time"

	"athena/internal/domain"
	"athena/internal/repo"
	"athena/internal/ui"
)

// handleGenerateFinalExam serves POST /api/paths/{id}/final-exam.
// Strictly requires 100% of learning path chapters to be completed before
// generating a 30-minute Final Mastery Certification Exam.
func (s *Server) handleGenerateFinalExam(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if !s.requireAgyLogin(w, r) {
		return
	}
	jsonResp := wantsJSON(r)
	pathID := strings.TrimSpace(r.PathValue("id"))
	lp, err := s.repo.GetPath(r.Context(), pathID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			if jsonResp {
				writeExamJSONError(w, stdhttp.StatusNotFound, "learning path not found")
				return
			}
			stdhttp.Error(w, "learning path not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("get path for final exam", "path_id", pathID, "err", err)
		if jsonResp {
			writeExamJSONError(w, stdhttp.StatusInternalServerError, "failed to load learning path")
			return
		}
		stdhttp.Error(w, "failed to load learning path", stdhttp.StatusInternalServerError)
		return
	}

	if !s.requireProfileOwner(w, r, lp.ProfileID) {
		return
	}

	if !lp.IsAllStepsCompleted() {
		const msg = "Final Certification Exam is locked: complete all chapters (100%) before taking the final exam."
		if jsonResp {
			writeExamJSONError(w, stdhttp.StatusForbidden, msg)
			return
		}
		stdhttp.Error(w, msg, stdhttp.StatusForbidden)
		return
	}

	profile, err := s.repo.GetProfile(r.Context(), lp.ProfileID)
	if err != nil {
		slog.Error("get profile for final exam", "profile_id", lp.ProfileID, "err", err)
		if jsonResp {
			writeExamJSONError(w, stdhttp.StatusNotFound, "developer profile not found")
			return
		}
		stdhttp.Error(w, "developer profile not found", stdhttp.StatusNotFound)
		return
	}

	// Prevent duplicate concurrent final-exam generation jobs for the same path.
	s.jobsMu.RLock()
	alreadyGenerating := false
	for _, jm := range s.jobs {
		if !jm.done && jm.kind == "exam" && jm.pathID == lp.ID {
			alreadyGenerating = true
			break
		}
	}
	s.jobsMu.RUnlock()
	if alreadyGenerating {
		const dupMsg = "A final certification exam is already being generated for this learning path."
		if jsonResp {
			writeExamJSONError(w, stdhttp.StatusConflict, dupMsg)
			return
		}
		renderComponent(r.Context(), w, stdhttp.StatusConflict, ui.ErrorBanner(dupMsg, false))
		return
	}

	if !s.acquireJobSlot() {
		const busyMsg = "Athena is currently busy processing other requests. Please retry in a moment."
		if jsonResp {
			writeExamJSONError(w, stdhttp.StatusTooManyRequests, busyMsg)
			return
		}
		renderComponent(r.Context(), w, stdhttp.StatusTooManyRequests, ui.ErrorBanner(busyMsg, false))
		return
	}

	jobID := newID("job")
	examID := newID("final")
	now := time.Now().UTC()
	placeholder := domain.DiagnosticExam{
		SchemaVersion:  domain.ExamSchemaVersion,
		ID:             examID,
		Kind:           domain.ExamKindFinal,
		PathID:         lp.ID,
		ProfileID:      profile.ID,
		UserID:         profile.UserID,
		TargetLanguage: profile.TargetLanguage,
		DurationMins:   domain.DefaultFinalExamDurationMins,
		Summary:        fmt.Sprintf("Generating %d-minute Final Mastery Certification Exam for %s...", domain.DefaultFinalExamDurationMins, lp.CapstoneProject),
		Status:         domain.ExamStatusGenerating,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.repo.SaveExam(r.Context(), placeholder); err != nil {
		s.releaseJobSlot()
		slog.Error("save generating final exam placeholder", "exam_id", examID, "err", err)
		if jsonResp {
			writeExamJSONError(w, stdhttp.StatusInternalServerError, "failed to initialize final certification exam")
			return
		}
		renderComponent(r.Context(), w, stdhttp.StatusInternalServerError, ui.ErrorBanner("Failed to initialize final certification exam.", false))
		return
	}

	meta := s.registerExamJob(jobID, profile.UserID, profile.ID, examID)
	s.jobsMu.Lock()
	meta.pathID = lp.ID
	s.jobsMu.Unlock()
	slog.Info("final_exam_generation_started",
		"req_id", RequestIDFromContext(r.Context()),
		"job_id", jobID,
		"exam_id", examID,
		"path_id", lp.ID,
		"profile_id", profile.ID,
		"target_language", profile.TargetLanguage,
	)

	s.wg.Add(1)
	go s.runFinalExamGenerationJob(jobID, examID, profile, lp)

	if jsonResp {
		writeExamJSON(w, stdhttp.StatusAccepted, map[string]any{
			"schema_version": domain.ExamSchemaVersion,
			"job_id":         jobID,
			"exam_id":        examID,
			"path_id":        lp.ID,
			"kind":           domain.ExamKindFinal,
			"duration_mins":  domain.DefaultFinalExamDurationMins,
			"exam_url":       "/api/exams/" + examID,
			"stream_url":     "/api/jobs/" + jobID + "/stream",
		})
		return
	}

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.ExamStreamPanel(jobID, examID))
}

func (s *Server) runFinalExamGenerationJob(jobID, examID string, profile domain.SkillProfile, lp domain.LearningPath) {
	defer s.wg.Done()
	defer s.releaseJobSlot()
	start := time.Now()

	bgCtx, cancel := s.newBackgroundContext()
	defer cancel()

	exam, usedFallback, err := s.runner.GenerateFinalExam(bgCtx, siloOwnerID(profile), jobID, profile, lp, s.graph)
	if err != nil {
		slog.Error("generate final exam failed", "job_id", jobID, "exam_id", examID, "path_id", lp.ID, "err", err)
		saveCtx, saveCancel := context.WithTimeout(context.Background(), persistTimeout)
		_ = s.repo.UpdateExamStatus(saveCtx, examID, domain.ExamStatusError)
		saveCancel()
		if s.broker != nil {
			s.broker.Publish(domain.AgentEvent{
				JobID:     jobID,
				Type:      domain.EventError,
				Payload:   err.Error(),
				Timestamp: time.Now().UTC(),
			})
		}
		s.completeJob(jobID, true, true, "Final certification exam generation failed: "+err.Error())
		return
	}

	exam.ID = examID
	exam.Kind = domain.ExamKindFinal
	exam.PathID = lp.ID
	exam.ProfileID = profile.ID
	exam.UserID = profile.UserID
	if strings.TrimSpace(exam.SchemaVersion) == "" {
		exam.SchemaVersion = domain.ExamSchemaVersion
	}
	if exam.DurationMins <= 0 {
		exam.DurationMins = domain.DefaultFinalExamDurationMins
	}
	exam.Status = domain.ExamStatusPending

	saveCtx, saveCancel := context.WithTimeout(context.Background(), persistTimeout)
	defer saveCancel()
	if err := s.repo.SaveExam(saveCtx, exam); err != nil {
		slog.Error("save final exam", "job_id", jobID, "exam_id", examID, "err", err)
		_ = s.repo.UpdateExamStatus(saveCtx, examID, domain.ExamStatusError)
		if s.broker != nil {
			s.broker.Publish(domain.AgentEvent{
				JobID:     jobID,
				Type:      domain.EventError,
				Payload:   "Failed to save final certification exam.",
				Timestamp: time.Now().UTC(),
			})
		}
		s.completeJob(jobID, usedFallback, true, "Failed to save final certification exam.")
		return
	}

	slog.Info("final_exam_generation_completed",
		"job_id", jobID,
		"exam_id", examID,
		"path_id", lp.ID,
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

func (s *Server) mintCertificateForFinalExam(ctx context.Context, profile domain.SkillProfile, exam domain.DiagnosticExam, result domain.ExamResult) (domain.Certificate, error) {
	if exam.EffectiveKind() != domain.ExamKindFinal || strings.TrimSpace(exam.PathID) == "" {
		return domain.Certificate{}, nil
	}
	if result.OverallScore < domain.FinalExamPassThresholdPct {
		return domain.Certificate{}, nil
	}
	lp, err := s.repo.GetPath(ctx, exam.PathID)
	if err != nil {
		return domain.Certificate{}, fmt.Errorf("load path %s for certificate: %w", exam.PathID, err)
	}
	if !lp.IsAllStepsCompleted() {
		return domain.Certificate{}, fmt.Errorf("path %s does not have all chapters completed", lp.ID)
	}

	recipient := strings.TrimSpace(profile.Name)
	if recipient == "" && strings.TrimSpace(exam.UserID) != "" {
		if u, uErr := s.repo.GetUserByID(ctx, exam.UserID); uErr == nil && strings.TrimSpace(u.Name) != "" {
			recipient = strings.TrimSpace(u.Name)
		}
	}
	if recipient == "" {
		recipient = "Athena Certified Engineer"
	}

	targetLang := strings.TrimSpace(exam.TargetLanguage)
	if targetLang == "" {
		targetLang = strings.TrimSpace(profile.TargetLanguage)
	}
	if targetLang == "" {
		targetLang = "Software Engineering"
	}

	trackTitle := strings.TrimSpace(profile.TargetGoal)
	if trackTitle == "" {
		trackTitle = fmt.Sprintf("Production %s Engineering", targetLang)
	}

	diagScore := 0
	diagConceptScores := make(map[string]int)
	if diagRes, dErr := s.repo.GetLatestDiagnosticExamResultByProfile(ctx, exam.ProfileID); dErr == nil {
		diagScore = diagRes.OverallScore
		for _, cm := range diagRes.ConceptMastery {
			key := strings.ToLower(strings.TrimSpace(cm.Concept))
			if key != "" {
				diagConceptScores[key] = cm.Score
			}
		}
	}

	transcript := make([]domain.CompetencyDelta, 0, len(result.ConceptMastery))
	masteredSet := make(map[string]struct{})
	mastered := make([]string, 0, len(result.KnownConcepts)+len(result.ConceptMastery))
	addMastered := func(name string) {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			return
		}
		key := strings.ToLower(trimmed)
		if _, exists := masteredSet[key]; exists {
			return
		}
		masteredSet[key] = struct{}{}
		mastered = append(mastered, trimmed)
	}

	for _, c := range result.KnownConcepts {
		addMastered(c)
	}
	for _, cm := range result.ConceptMastery {
		key := strings.ToLower(strings.TrimSpace(cm.Concept))
		before, ok := diagConceptScores[key]
		if !ok {
			before = diagScore
		}
		transcript = append(transcript, domain.CompetencyDelta{
			Concept:         cm.Concept,
			DiagnosticScore: before,
			FinalScore:      cm.Score,
			Level:           cm.Level,
		})
		if cm.Level == domain.MasteryMastered || cm.Score >= 70 {
			addMastered(cm.Concept)
		}
	}
	if len(mastered) == 0 {
		for _, st := range lp.Steps {
			addMastered(st.Title)
		}
	}

	now := time.Now().UTC()
	certID := newID("cert")
	credCode := domain.FormatCredentialCode(targetLang, now, randomHexChars(6))
	if existing, eErr := s.repo.GetCertificateByPath(ctx, lp.ID); eErr == nil {
		certID = existing.ID
		credCode = existing.CredentialCode
	}

	cert := domain.Certificate{
		ID:                certID,
		CredentialCode:    credCode,
		UserID:            exam.UserID,
		ProfileID:         exam.ProfileID,
		PathID:            lp.ID,
		FinalExamID:       exam.ID,
		RecipientName:     recipient,
		TargetLanguage:    targetLang,
		TrackTitle:        trackTitle,
		CapstoneProject:   lp.CapstoneProject,
		DiagnosticScore:   diagScore,
		FinalScore:        result.OverallScore,
		ChaptersCompleted: len(lp.Steps),
		TotalChapters:     len(lp.Steps),
		MasteredConcepts:  mastered,
		Transcript:        transcript,
		IssuedAt:          now,
	}
	if err := s.repo.SaveCertificate(ctx, cert); err != nil {
		return domain.Certificate{}, err
	}
	slog.Info("mastery_certificate_minted",
		"cert_id", cert.ID,
		"credential_code", cert.CredentialCode,
		"path_id", cert.PathID,
		"final_exam_id", cert.FinalExamID,
		"diagnostic_score", cert.DiagnosticScore,
		"final_score", cert.FinalScore,
	)
	return cert, nil
}

// handlePathCertificate serves GET /paths/{id}/certificate (authenticated owner).
func (s *Server) handlePathCertificate(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	pathID := strings.TrimSpace(r.PathValue("id"))
	lp, err := s.repo.GetPath(r.Context(), pathID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "learning path not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("get path for certificate", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to load learning path", stdhttp.StatusInternalServerError)
		return
	}
	if !s.requireProfileOwner(w, r, lp.ProfileID) {
		return
	}
	cert, err := s.repo.GetCertificateByPath(r.Context(), lp.ID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			// Idempotent recovery: if a passing graded Final Exam exists for this path
			// (e.g. a transient minting error occurred right after grading), mint it now.
			if lp.IsAllStepsCompleted() {
				if finalExam, finalRes, fErr := s.repo.GetLatestPassingFinalExamByPath(r.Context(), lp.ID); fErr == nil {
					profile, _ := s.repo.GetProfile(r.Context(), lp.ProfileID)
					if recovered, mErr := s.mintCertificateForFinalExam(r.Context(), profile, finalExam, finalRes); mErr == nil && recovered.CredentialCode != "" {
						stdhttp.Redirect(w, r, "/certificates/"+url.PathEscape(recovered.CredentialCode), stdhttp.StatusSeeOther)
						return
					}
				}
			}
			msg := fmt.Sprintf("Complete all chapters and pass the Final Certification Exam (>=%d%%) to earn your Athena Mastery Certificate.", domain.FinalExamPassThresholdPct)
			stdhttp.Redirect(w, r, fmt.Sprintf("/dashboard/%s?notice=%s", url.PathEscape(lp.ID), url.QueryEscape(msg)), stdhttp.StatusSeeOther)
			return
		}
		slog.Error("get certificate by path", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to load certificate", stdhttp.StatusInternalServerError)
		return
	}
	stdhttp.Redirect(w, r, "/certificates/"+url.PathEscape(cert.CredentialCode), stdhttp.StatusSeeOther)
}

// handlePublicCertificatePage serves GET /certificates/{code} (public read-only verification).
func (s *Server) handlePublicCertificatePage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	code := strings.TrimSpace(r.PathValue("code"))
	cert, err := s.repo.GetCertificateByCode(r.Context(), code)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			if wantsJSON(r) {
				writeExamJSONError(w, stdhttp.StatusNotFound, "certificate not found")
				return
			}
			stdhttp.Error(w, "certificate not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("get certificate by code", "code", code, "err", err)
		if wantsJSON(r) {
			writeExamJSONError(w, stdhttp.StatusInternalServerError, "failed to load certificate")
			return
		}
		stdhttp.Error(w, "failed to load certificate", stdhttp.StatusInternalServerError)
		return
	}

	if wantsJSON(r) {
		// Strip internal IDs for public JSON verification responses.
		publicCert := cert
		publicCert.UserID = ""
		publicCert.ProfileID = ""
		writeExamJSON(w, stdhttp.StatusOK, publicCert)
		return
	}

	verifyURL := "/certificates/" + url.PathEscape(cert.CredentialCode)
	if s.authMgr != nil && strings.TrimSpace(s.authMgr.RedirectURL) != "" {
		if u, uErr := url.Parse(strings.TrimSpace(s.authMgr.RedirectURL)); uErr == nil && u.Scheme != "" && u.Host != "" {
			verifyURL = fmt.Sprintf("%s://%s/certificates/%s", u.Scheme, u.Host, url.PathEscape(cert.CredentialCode))
		}
	}

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.CertificatePage(s.currentUser(r), cert, verifyURL))
}

func randomHexChars(n int) string {
	b := make([]byte, (n+1)/2)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%06X", time.Now().UTC().UnixNano()%0xFFFFFF)
	}
	s := strings.ToUpper(hex.EncodeToString(b))
	if len(s) > n {
		return s[:n]
	}
	return s
}
