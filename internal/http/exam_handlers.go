package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	stdhttp "net/http"
	"strconv"
	"strings"
	"time"

	"athena/internal/domain"
	"athena/internal/repo"
	"athena/internal/ui"
)

const (
	maxSelectedOptionsPerAnswer = 16
	maxAnswerFieldBytes         = 32 * 1024
	maxAudioDurationSecs        = 3600
)

type onboardingProfileRequest struct {
	Name               string                      `json:"name"`
	Email              string                      `json:"email"`
	Experience         string                      `json:"experience"`
	ExperienceYears    int                         `json:"experience_years"`
	FocusField         string                      `json:"focus_field"`
	Industry           string                      `json:"industry"`
	CurrentStack       []string                    `json:"current_stack"`
	LanguageExperience []domain.LanguageExperience `json:"language_experience"`
	TargetLanguage     string                      `json:"target_language"`
	TargetGoal         string                      `json:"target_goal"`
	ExamDurationMins   int                         `json:"exam_duration_mins"`
	TargetDocs         string                      `json:"target_docs"`
}

type examSubmitJSONRequest struct {
	Answers  []domain.ExamAnswer `json:"answers"`
	TimedOut bool                `json:"timed_out,omitempty"`
}

func wantsJSON(r *stdhttp.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true") {
		return false
	}
	if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/json") {
		return true
	}
	return isJSONContentType(r)
}

func isJSONContentType(r *stdhttp.Request) bool {
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	return strings.HasPrefix(ct, "application/json")
}

func writeExamJSON(w stdhttp.ResponseWriter, statusCode int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(statusCode)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Error("encode exam json response", "status", statusCode, "err", err)
	}
}

func writeExamJSONError(w stdhttp.ResponseWriter, statusCode int, message string) {
	writeExamJSON(w, statusCode, map[string]string{
		"error": message,
	})
}

func synthesizeExperienceLabel(years int) string {
	switch {
	case years <= 0:
		return ""
	case years == 1:
		return "Junior Engineer (1 yr)"
	case years < 5:
		return fmt.Sprintf("Mid-Level Engineer (%d yrs)", years)
	case years < 10:
		return fmt.Sprintf("Senior Engineer (%d yrs)", years)
	default:
		return fmt.Sprintf("Staff / Principal Engineer (%d yrs)", years)
	}
}

func mergeStackWithLanguageExperience(stack []string, langExp []domain.LanguageExperience) []string {
	merged := make([]string, 0, len(stack)+len(langExp))
	merged = append(merged, stack...)
	for _, le := range langExp {
		if name := strings.TrimSpace(le.Language); name != "" {
			merged = append(merged, name)
		}
	}
	return collectStackSkills(merged, "")
}

func formValuesEither(r *stdhttp.Request, primary, fallback string) []string {
	if vals := r.Form[primary]; len(vals) > 0 {
		return vals
	}
	return r.Form[fallback]
}

func (s *Server) parseOnboardingProfile(w stdhttp.ResponseWriter, r *stdhttp.Request, user *domain.User) (domain.SkillProfile, error) {
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxFormBodyBytes)

	var (
		name             string
		email            string
		focusField       string
		industry         string
		targetLang       string
		targetGoal       string
		targetDocs       string
		experience       string
		experienceYears  int
		examDurationMins int
		stack            []string
		langExp          []domain.LanguageExperience
	)

	if isJSONContentType(r) {
		var req onboardingProfileRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return domain.SkillProfile{}, errors.New("Invalid JSON onboarding payload.")
		}
		name = strings.TrimSpace(req.Name)
		email = strings.TrimSpace(req.Email)
		focusField = strings.TrimSpace(req.FocusField)
		industry = strings.TrimSpace(req.Industry)
		targetLang = strings.TrimSpace(req.TargetLanguage)
		targetGoal = strings.TrimSpace(req.TargetGoal)
		targetDocs = strings.TrimSpace(req.TargetDocs)
		experience = strings.TrimSpace(req.Experience)
		experienceYears = req.ExperienceYears
		examDurationMins = domain.NormalizeExamDuration(req.ExamDurationMins)

		for _, le := range req.LanguageExperience {
			if len(langExp) >= domain.MaxLanguageExperienceEntries {
				break
			}
			lang := strings.TrimSpace(le.Language)
			if lang == "" {
				continue
			}
			langExp = append(langExp, domain.LanguageExperience{
				Language:    lang,
				YearsUsed:   le.YearsUsed,
				Proficiency: strings.TrimSpace(le.Proficiency),
			})
		}
		stack = mergeStackWithLanguageExperience(req.CurrentStack, langExp)
	} else {
		if err := r.ParseForm(); err != nil {
			return domain.SkillProfile{}, errors.New("Invalid form submission.")
		}

		langNames := formValuesEither(r, "lang_exp_name[]", "lang_exp_name")
		langYears := formValuesEither(r, "lang_exp_years[]", "lang_exp_years")
		langLevels := formValuesEither(r, "lang_exp_level[]", "lang_exp_level")

		for i, rawName := range langNames {
			if len(langExp) >= domain.MaxLanguageExperienceEntries {
				break
			}
			lang := strings.TrimSpace(rawName)
			if lang == "" {
				continue
			}
			var yrs float64
			if i < len(langYears) {
				if rawYrs := strings.TrimSpace(langYears[i]); rawYrs != "" {
					parsed, err := strconv.ParseFloat(rawYrs, 64)
					if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
						return domain.SkillProfile{}, fmt.Errorf("invalid years for language %q", lang)
					}
					yrs = parsed
				}
			}
			var level string
			if i < len(langLevels) {
				level = strings.TrimSpace(langLevels[i])
			}
			langExp = append(langExp, domain.LanguageExperience{
				Language:    lang,
				YearsUsed:   yrs,
				Proficiency: level,
			})
		}

		baseStack := collectStackSkills(r.Form["current_stack"], r.FormValue("custom_stack"))
		stack = mergeStackWithLanguageExperience(baseStack, langExp)

		if rawYears := strings.TrimSpace(r.FormValue("experience_years")); rawYears != "" {
			parsed, err := strconv.Atoi(rawYears)
			if err != nil {
				return domain.SkillProfile{}, errors.New("experience_years must be a whole number")
			}
			experienceYears = parsed
		}

		var rawDuration int
		if rawDur := strings.TrimSpace(r.FormValue("exam_duration_mins")); rawDur != "" {
			parsed, err := strconv.Atoi(rawDur)
			if err != nil {
				return domain.SkillProfile{}, errors.New("exam_duration_mins must be a whole number")
			}
			rawDuration = parsed
		}
		examDurationMins = domain.NormalizeExamDuration(rawDuration)

		name = strings.TrimSpace(r.FormValue("name"))
		email = strings.TrimSpace(r.FormValue("email"))
		focusField = strings.TrimSpace(r.FormValue("focus_field"))
		industry = strings.TrimSpace(r.FormValue("industry"))
		targetLang = strings.TrimSpace(r.FormValue("target_language"))
		targetGoal = strings.TrimSpace(r.FormValue("target_goal"))
		targetDocs = strings.TrimSpace(r.FormValue("target_docs"))
		experience = strings.TrimSpace(r.FormValue("experience"))
	}

	if len(langExp) > domain.MaxLanguageExperienceEntries {
		langExp = langExp[:domain.MaxLanguageExperienceEntries]
	}
	if len(stack) > domain.MaxCurrentStackEntries {
		stack = stack[:domain.MaxCurrentStackEntries]
	}

	if experience == "" && experienceYears > 0 {
		experience = synthesizeExperienceLabel(experienceYears)
	}
	if targetGoal == "" && targetLang != "" {
		targetGoal = fmt.Sprintf("Master %s for production engineering", targetLang)
	}
	if targetLang == "" && targetGoal != "" {
		targetLang = targetGoal
	}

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
		ID:                 newID("prof"),
		UserID:             userID,
		Name:               name,
		Email:              email,
		FocusField:         focusField,
		Industry:           industry,
		TargetLanguage:     targetLang,
		CurrentStack:       stack,
		LanguageExperience: langExp,
		Experience:         experience,
		ExperienceYears:    experienceYears,
		ExamDurationMins:   examDurationMins,
		TargetGoal:         targetGoal,
		TargetDocs:         targetDocs,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	if err := profile.Validate(); err != nil {
		return domain.SkillProfile{}, err
	}
	return profile, nil
}

func (s *Server) handleGenerateExam(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if !s.requireAgyLogin(w, r) {
		return
	}
	jsonResp := wantsJSON(r)
	user := s.currentUser(r)
	profile, err := s.parseOnboardingProfile(w, r, user)
	if err != nil {
		if jsonResp {
			writeExamJSONError(w, stdhttp.StatusBadRequest, err.Error())
			return
		}
		renderComponent(r.Context(), w, stdhttp.StatusBadRequest, ui.ErrorBanner(err.Error(), false))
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

	if err := s.repo.SaveProfile(r.Context(), profile); err != nil {
		s.releaseJobSlot()
		slog.Error("save profile for exam", "profile_id", profile.ID, "err", err)
		if jsonResp {
			writeExamJSONError(w, stdhttp.StatusInternalServerError, "Failed to save developer profile.")
			return
		}
		renderComponent(r.Context(), w, stdhttp.StatusInternalServerError, ui.ErrorBanner("Failed to save developer profile.", false))
		return
	}

	jobID := newID("job")
	examID := newID("exam")
	s.registerExamJob(jobID, profile.UserID, profile.ID, examID)

	// Persist an immediate placeholder exam in "generating" state so the
	// Dashboard Hub card displays "Generating testing criteria..." right away.
	targetLang := strings.TrimSpace(profile.TargetLanguage)
	if targetLang == "" {
		targetLang = strings.TrimSpace(profile.TargetGoal)
	}
	if targetLang == "" {
		targetLang = "Target Stack"
	}
	now := time.Now().UTC()
	placeholderExam := domain.DiagnosticExam{
		SchemaVersion:  domain.ExamSchemaVersion,
		ID:             examID,
		ProfileID:      profile.ID,
		UserID:         profile.UserID,
		TargetLanguage: targetLang,
		DurationMins:   domain.NormalizeExamDuration(profile.ExamDurationMins),
		Summary:        "Generating diagnostic testing criteria...",
		Questions:      []domain.ExamQuestion{},
		Status:         domain.ExamStatusGenerating,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.repo.SaveExam(r.Context(), placeholderExam); err != nil {
		slog.Warn("save generating placeholder exam", "exam_id", examID, "err", err)
	}

	slog.Info("diagnostic_exam_generation_started",
		"req_id", RequestIDFromContext(r.Context()),
		"job_id", jobID,
		"exam_id", examID,
		"profile_id", profile.ID,
		"target_language", profile.TargetLanguage,
		"focus_field", profile.FocusField,
		"industry", profile.Industry,
		"duration_mins", profile.ExamDurationMins,
	)

	s.wg.Add(1)
	go s.runExamGenerationJob(jobID, examID, profile)

	if jsonResp {
		writeExamJSON(w, stdhttp.StatusAccepted, map[string]any{
			"schema_version": domain.ExamSchemaVersion,
			"job_id":         jobID,
			"exam_id":        examID,
			"profile_id":     profile.ID,
			"status":         domain.ExamStatusGenerating,
			"duration_mins":  domain.NormalizeExamDuration(profile.ExamDurationMins),
			"exam_url":       "/api/exams/" + examID,
			"stream_url":     "/api/jobs/" + jobID + "/stream",
		})
		return
	}

	if r.FormValue("async") == "1" {
		if isHTMXRequest(r) {
			w.Header().Set("HX-Redirect", "/")
			w.WriteHeader(stdhttp.StatusOK)
			return
		}
		stdhttp.Redirect(w, r, "/", stdhttp.StatusSeeOther)
		return
	}

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.ExamStreamPanel(jobID, examID))
}

func (s *Server) runExamGenerationJob(jobID, examID string, profile domain.SkillProfile) {
	defer s.wg.Done()
	defer s.releaseJobSlot()
	start := time.Now()

	bgCtx, cancel := s.newBackgroundContext()
	defer cancel()

	exam, usedFallback, err := s.runner.GenerateExam(bgCtx, siloOwnerID(profile), jobID, profile, s.graph)
	if err != nil {
		slog.Error("generate diagnostic exam failed", "job_id", jobID, "exam_id", examID, "err", err)
		errCtx, errCancel := context.WithTimeout(context.Background(), persistTimeout)
		targetLang := strings.TrimSpace(profile.TargetLanguage)
		if targetLang == "" {
			targetLang = "Target Stack"
		}
		_ = s.repo.SaveExam(errCtx, domain.DiagnosticExam{
			SchemaVersion:  domain.ExamSchemaVersion,
			ID:             examID,
			ProfileID:      profile.ID,
			UserID:         profile.UserID,
			TargetLanguage: targetLang,
			DurationMins:   domain.NormalizeExamDuration(profile.ExamDurationMins),
			Summary:        "AI generation failed — click Rerun Processing to try again.",
			Questions:      []domain.ExamQuestion{},
			Status:         domain.ExamStatusError,
			UpdatedAt:      time.Now().UTC(),
		})
		errCancel()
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
	if strings.TrimSpace(exam.SchemaVersion) == "" {
		exam.SchemaVersion = domain.ExamSchemaVersion
	}
	if exam.DurationMins <= 0 {
		exam.DurationMins = domain.NormalizeExamDuration(profile.ExamDurationMins)
	}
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

func (s *Server) handleGetExamJSON(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	examID := strings.TrimSpace(r.PathValue("id"))
	exam, err := s.repo.GetExam(r.Context(), examID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			writeExamJSONError(w, stdhttp.StatusNotFound, "diagnostic exam not found")
			return
		}
		slog.Error("get diagnostic exam json", "exam_id", examID, "err", err)
		writeExamJSONError(w, stdhttp.StatusInternalServerError, "failed to load diagnostic exam")
		return
	}

	if !s.requireOwner(w, r, exam.UserID) {
		return
	}
	if !s.requireProfileOwner(w, r, exam.ProfileID) {
		return
	}

	writeExamJSON(w, stdhttp.StatusOK, exam.ToPublicEnvelope())
}

func (s *Server) handleExamPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	jsonResp := wantsJSON(r)
	examID := strings.TrimSpace(r.PathValue("id"))
	exam, err := s.repo.GetExam(r.Context(), examID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			if jsonResp {
				writeExamJSONError(w, stdhttp.StatusNotFound, "diagnostic exam not found")
				return
			}
			stdhttp.Error(w, "diagnostic exam not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("get diagnostic exam", "exam_id", examID, "err", err)
		if jsonResp {
			writeExamJSONError(w, stdhttp.StatusInternalServerError, "failed to load diagnostic exam")
			return
		}
		stdhttp.Error(w, "failed to load diagnostic exam", stdhttp.StatusInternalServerError)
		return
	}

	if !s.requireOwner(w, r, exam.UserID) {
		return
	}
	if !s.requireProfileOwner(w, r, exam.ProfileID) {
		return
	}

	if jsonResp {
		writeExamJSON(w, stdhttp.StatusOK, exam.ToPublicEnvelope())
		return
	}

	if exam.Status == domain.ExamStatusGraded || exam.Status == domain.ExamStatusIncomplete || exam.Status == domain.ExamStatusFailed {
		stdhttp.Redirect(w, r, "/exams/"+exam.ID+"/results", stdhttp.StatusSeeOther)
		return
	}
	if exam.Status == domain.ExamStatusGenerating || exam.Status == domain.ExamStatusSubmitted || exam.Status == domain.ExamStatusError {
		stdhttp.Redirect(w, r, "/", stdhttp.StatusSeeOther)
		return
	}

	profile, err := s.repo.GetProfile(r.Context(), exam.ProfileID)
	if err != nil && !errors.Is(err, repo.ErrNotFound) {
		slog.Error("get profile for exam", "profile_id", exam.ProfileID, "err", err)
	}

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.ExamPage(s.currentUser(r), profile, exam))
}

func normalizeSubmittedCode(code, starterCode string) string {
	normCode := strings.ReplaceAll(code, "\r\n", "\n")
	trimmedCode := strings.TrimSpace(normCode)
	if trimmedCode == "" {
		return ""
	}
	normStarter := strings.ReplaceAll(starterCode, "\r\n", "\n")
	if trimmedStarter := strings.TrimSpace(normStarter); trimmedStarter != "" && trimmedCode == trimmedStarter {
		return ""
	}
	return normCode
}

func clampAudioDuration(secs int) int {
	if secs < 0 {
		return 0
	}
	if secs > maxAudioDurationSecs {
		return maxAudioDurationSecs
	}
	return secs
}

func validateAnswerFieldLengths(qID string, ans domain.ExamAnswer) error {
	if len(ans.Answer) > maxAnswerFieldBytes {
		return fmt.Errorf("answer for question %q exceeds maximum length of %d bytes", qID, maxAnswerFieldBytes)
	}
	if len(ans.Code) > maxAnswerFieldBytes {
		return fmt.Errorf("code for question %q exceeds maximum length of %d bytes", qID, maxAnswerFieldBytes)
	}
	if len(ans.AudioTranscript) > maxAnswerFieldBytes {
		return fmt.Errorf("audio transcript for question %q exceeds maximum length of %d bytes", qID, maxAnswerFieldBytes)
	}
	return nil
}

func isExamAnswerProvided(ans domain.ExamAnswer) bool {
	return len(ans.SelectedOptions) > 0 ||
		strings.TrimSpace(ans.Code) != "" ||
		strings.TrimSpace(ans.AudioTranscript) != "" ||
		ans.AudioDurationSecs > 0 ||
		strings.TrimSpace(ans.Answer) != ""
}

func countAnsweredExamQuestions(answers []domain.ExamAnswer) int {
	count := 0
	for _, a := range answers {
		if isExamAnswerProvided(a) {
			count++
		}
	}
	return count
}

func parseExamSubmissionAnswers(w stdhttp.ResponseWriter, r *stdhttp.Request, exam domain.DiagnosticExam) ([]domain.ExamAnswer, bool, error) {
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxFormBodyBytes)

	if isJSONContentType(r) {
		var req examSubmitJSONRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, false, errors.New("invalid JSON exam submission")
		}

		byID := make(map[string]domain.ExamAnswer, len(req.Answers))
		for _, a := range req.Answers {
			qid := strings.TrimSpace(a.QuestionID)
			if qid == "" {
				continue
			}
			byID[qid] = a
		}

		answers := make([]domain.ExamAnswer, 0, len(exam.Questions))
		for _, q := range exam.Questions {
			ans, ok := byID[q.ID]
			if !ok {
				ans = domain.ExamAnswer{QuestionID: q.ID}
			}
			ans.QuestionID = q.ID
			ans.QuestionType = q.EffectiveQuestionType()
			if len(ans.SelectedOptions) > 0 {
				limit := len(ans.SelectedOptions)
				if limit > maxSelectedOptionsPerAnswer {
					limit = maxSelectedOptionsPerAnswer
				}
				cleaned := make([]string, 0, limit)
				for _, opt := range ans.SelectedOptions {
					if trimmed := strings.TrimSpace(opt); trimmed != "" {
						cleaned = append(cleaned, trimmed)
						if len(cleaned) >= maxSelectedOptionsPerAnswer {
							break
						}
					}
				}
				ans.SelectedOptions = cleaned
			}
			ans.Code = normalizeSubmittedCode(ans.Code, q.StarterCode)
			ans.AudioTranscript = strings.TrimSpace(ans.AudioTranscript)
			ans.AudioDurationSecs = clampAudioDuration(ans.AudioDurationSecs)
			ans.AudioMimeType = strings.TrimSpace(ans.AudioMimeType)
			if err := validateAnswerFieldLengths(q.ID, ans); err != nil {
				return nil, false, err
			}
			ans.Answer = ans.EffectiveText()
			answers = append(answers, ans)
		}
		return answers, req.TimedOut, nil
	}

	if err := r.ParseForm(); err != nil {
		return nil, false, errors.New("invalid exam submission")
	}
	timedOut := strings.EqualFold(strings.TrimSpace(r.FormValue("timed_out")), "true") || strings.TrimSpace(r.FormValue("timed_out")) == "1"

	answers := make([]domain.ExamAnswer, 0, len(exam.Questions))
	for _, q := range exam.Questions {
		ansText := strings.TrimSpace(r.FormValue("answer_" + q.ID))
		note := strings.TrimSpace(r.FormValue("notes_" + q.ID))
		if note == "" {
			note = strings.TrimSpace(r.FormValue("note_" + q.ID))
		}
		if note != "" {
			if ansText != "" {
				ansText = ansText + "\n" + note
			} else {
				ansText = note
			}
		}

		var selectedOptions []string
		for _, rawOpt := range r.Form["choice_"+q.ID] {
			if trimmed := strings.TrimSpace(rawOpt); trimmed != "" {
				selectedOptions = append(selectedOptions, trimmed)
				if len(selectedOptions) >= maxSelectedOptionsPerAnswer {
					break
				}
			}
		}

		code := normalizeSubmittedCode(r.FormValue("code_"+q.ID), q.StarterCode)

		audioTranscript := strings.TrimSpace(r.FormValue("audio_transcript_" + q.ID))
		var audioDuration int
		if rawDur := strings.TrimSpace(r.FormValue("audio_duration_" + q.ID)); rawDur != "" {
			if parsed, err := strconv.Atoi(rawDur); err == nil {
				audioDuration = clampAudioDuration(parsed)
			}
		}
		audioMime := strings.TrimSpace(r.FormValue("audio_mime_" + q.ID))

		ans := domain.ExamAnswer{
			QuestionID:        q.ID,
			QuestionType:      q.EffectiveQuestionType(),
			Answer:            ansText,
			SelectedOptions:   selectedOptions,
			Code:              code,
			AudioTranscript:   audioTranscript,
			AudioDurationSecs: audioDuration,
			AudioMimeType:     audioMime,
		}
		if err := validateAnswerFieldLengths(q.ID, ans); err != nil {
			return nil, false, err
		}
		ans.Answer = ans.EffectiveText()
		answers = append(answers, ans)
	}
	return answers, timedOut, nil
}

func (s *Server) handleSubmitExam(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if !s.requireAgyLogin(w, r) {
		return
	}
	jsonResp := wantsJSON(r)
	examID := strings.TrimSpace(r.PathValue("id"))
	exam, err := s.repo.GetExam(r.Context(), examID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			if jsonResp {
				writeExamJSONError(w, stdhttp.StatusNotFound, "diagnostic exam not found")
				return
			}
			stdhttp.Error(w, "diagnostic exam not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("get exam for submit", "exam_id", examID, "err", err)
		if jsonResp {
			writeExamJSONError(w, stdhttp.StatusInternalServerError, "failed to load diagnostic exam")
			return
		}
		stdhttp.Error(w, "failed to load diagnostic exam", stdhttp.StatusInternalServerError)
		return
	}
	if !s.requireOwner(w, r, exam.UserID) {
		return
	}
	if !s.requireProfileOwner(w, r, exam.ProfileID) {
		return
	}

	answers, timedOut, err := parseExamSubmissionAnswers(w, r, exam)
	if err != nil {
		if jsonResp {
			writeExamJSONError(w, stdhttp.StatusBadRequest, err.Error())
			return
		}
		stdhttp.Error(w, err.Error(), stdhttp.StatusBadRequest)
		return
	}

	claimed, err := s.repo.ClaimExamForGrading(r.Context(), exam.ID)
	if err != nil {
		slog.Error("claim exam for grading", "exam_id", exam.ID, "err", err)
		if jsonResp {
			writeExamJSONError(w, stdhttp.StatusInternalServerError, "failed to claim diagnostic exam")
			return
		}
		stdhttp.Error(w, "failed to claim diagnostic exam", stdhttp.StatusInternalServerError)
		return
	}
	if !claimed {
		if jsonResp {
			writeExamJSONError(w, stdhttp.StatusConflict, "diagnostic exam has already been submitted or graded")
			return
		}
		stdhttp.Error(w, "diagnostic exam has already been submitted or graded", stdhttp.StatusConflict)
		return
	}

	if !s.acquireJobSlot() {
		revertCtx, revertCancel := context.WithTimeout(context.Background(), persistTimeout)
		_ = s.repo.RevertExamToPending(revertCtx, exam.ID)
		revertCancel()
		if jsonResp {
			writeExamJSONError(w, stdhttp.StatusTooManyRequests, "server busy; please retry submitting shortly")
			return
		}
		stdhttp.Error(w, "server busy; please retry submitting shortly", stdhttp.StatusTooManyRequests)
		return
	}

	profile, _ := s.repo.GetProfile(r.Context(), exam.ProfileID)
	jobID := newID("grade")
	siloUser := s.resolveSiloOwner(r, profile, exam.UserID)

	// Browser submissions with async=1 run grading asynchronously in the
	// background (indefinite timeout) and return the learner straight to the
	// Dashboard Hub where the card shows "Analyzing and populating results...".
	if !jsonResp && r.FormValue("async") == "1" {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer s.releaseJobSlot()
			bgCtx, cancel := s.newBackgroundContext()
			defer cancel()
			if _, _, _, _, _, err := s.executeExamGrading(bgCtx, jobID, siloUser, profile, exam, answers, timedOut); err != nil {
				slog.Error("async grade exam failed", "exam_id", exam.ID, "job_id", jobID, "err", err)
			}
		}()
		if isHTMXRequest(r) {
			w.Header().Set("HX-Redirect", "/")
			w.WriteHeader(stdhttp.StatusOK)
			return
		}
		stdhttp.Redirect(w, r, "/", stdhttp.StatusSeeOther)
		return
	}
	defer s.releaseJobSlot()

	result, finalStatus, answeredQ, totalQ, usedFallback, err := s.executeExamGrading(r.Context(), jobID, siloUser, profile, exam, answers, timedOut)
	if err != nil {
		slog.Error("grade exam failed", "exam_id", exam.ID, "err", err)
		if jsonResp {
			writeExamJSONError(w, stdhttp.StatusInternalServerError, "failed to grade diagnostic exam")
			return
		}
		stdhttp.Error(w, "failed to grade diagnostic exam", stdhttp.StatusInternalServerError)
		return
	}

	if jsonResp {
		writeExamJSON(w, stdhttp.StatusOK, map[string]any{
			"schema_version":  domain.ExamSchemaVersion,
			"exam_id":         exam.ID,
			"status":          finalStatus,
			"answered_count":  answeredQ,
			"total_questions": totalQ,
			"timed_out":       timedOut,
			"retake_required": finalStatus == domain.ExamStatusIncomplete || finalStatus == domain.ExamStatusFailed,
			"result":          result,
			"used_fallback":   usedFallback,
		})
		return
	}

	redirectURL := fmt.Sprintf("/exams/%s/results", exam.ID)
	if usedFallback {
		redirectURL += "?fallback=1"
	}
	stdhttp.Redirect(w, r, redirectURL, stdhttp.StatusSeeOther)
}

func (s *Server) executeExamGrading(
	ctx context.Context,
	jobID, siloUser string,
	profile domain.SkillProfile,
	exam domain.DiagnosticExam,
	answers []domain.ExamAnswer,
	timedOut bool,
) (domain.ExamResult, domain.ExamStatus, int, int, bool, error) {
	submission := domain.ExamSubmission{
		ExamID:      exam.ID,
		Answers:     answers,
		SubmittedAt: time.Now().UTC(),
	}

	result, usedFallback, err := s.runner.GradeExam(ctx, siloUser, jobID, profile, exam, submission)
	if err != nil {
		revertCtx, revertCancel := context.WithTimeout(context.Background(), persistTimeout)
		_ = s.repo.RevertExamToPending(revertCtx, exam.ID)
		revertCancel()
		return domain.ExamResult{}, "", 0, 0, usedFallback, err
	}

	result.ExamID = exam.ID
	result.ProfileID = exam.ProfileID

	totalQ := len(exam.Questions)
	answeredQ := countAnsweredExamQuestions(answers)
	answeredPct := 100
	if totalQ > 0 {
		answeredPct = (answeredQ * 100) / totalQ
	}
	finalStatus := domain.ExamStatusGraded
	if timedOut {
		finalStatus = domain.ExamStatusIncomplete
		result.ReadinessSummary = fmt.Sprintf("Incomplete — the %d-minute time limit expired before completion (%d/%d answered). Retake required. %s",
			domain.NormalizeExamDuration(exam.DurationMins), answeredQ, totalQ, result.ReadinessSummary)
		result.RecommendedFocus = fmt.Sprintf("Retake Required — Time Limit Exceeded (%d min)", domain.NormalizeExamDuration(exam.DurationMins))
	} else if totalQ > 0 && ((totalQ == 1 && answeredQ == 0) || (totalQ > 1 && answeredQ*100 <= 60*totalQ)) {
		finalStatus = domain.ExamStatusFailed
		result.ReadinessSummary = fmt.Sprintf("Failed — Retake Required: only %d of %d questions (%d%%) were answered; more than 60%% must be answered. %s",
			answeredQ, totalQ, answeredPct, result.ReadinessSummary)
		result.RecommendedFocus = fmt.Sprintf("Retake Required — Only %d%% Answered (>60%% required)", answeredPct)
	}

	saveCtx, saveCancel := context.WithTimeout(context.Background(), persistTimeout)
	defer saveCancel()
	if err := s.repo.SaveExamResultAndSetStatus(saveCtx, result, finalStatus); err != nil {
		_ = s.repo.RevertExamToPending(saveCtx, exam.ID)
		return domain.ExamResult{}, "", answeredQ, totalQ, usedFallback, err
	}

	if exam.EffectiveKind() == domain.ExamKindFinal && finalStatus == domain.ExamStatusGraded && result.OverallScore >= domain.FinalExamPassThresholdPct {
		mintCtx, mintCancel := context.WithTimeout(context.Background(), persistTimeout)
		if _, certErr := s.mintCertificateForFinalExam(mintCtx, profile, exam, result); certErr != nil {
			slog.Warn("mint_certificate_failed", "exam_id", exam.ID, "path_id", exam.PathID, "err", certErr)
		}
		mintCancel()
	}

	slog.Info("diagnostic_exam_graded",
		"job_id", jobID,
		"exam_id", exam.ID,
		"status", finalStatus,
		"answered_count", answeredQ,
		"total_questions", totalQ,
		"timed_out", timedOut,
		"overall_score", result.OverallScore,
		"known_count", len(result.KnownConcepts),
		"missing_count", len(result.MissingConcepts),
		"used_fallback", usedFallback,
	)

	return result, finalStatus, answeredQ, totalQ, usedFallback, nil
}

func (s *Server) handleRetakeExam(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	examID := strings.TrimSpace(r.PathValue("id"))
	oldExam, err := s.repo.GetExam(r.Context(), examID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "diagnostic exam not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("get exam for retake", "exam_id", examID, "err", err)
		stdhttp.Error(w, "failed to load diagnostic exam", stdhttp.StatusInternalServerError)
		return
	}
	if !s.requireOwner(w, r, oldExam.UserID) {
		return
	}
	if !s.requireProfileOwner(w, r, oldExam.ProfileID) {
		return
	}
	if oldExam.Status == domain.ExamStatusGenerating || oldExam.Status == domain.ExamStatusError || len(oldExam.Questions) == 0 {
		stdhttp.Error(w, "exam cannot be retaken until it has been generated", stdhttp.StatusConflict)
		return
	}
	if oldExam.EffectiveKind() == domain.ExamKindFinal && strings.TrimSpace(oldExam.PathID) != "" {
		lp, lpErr := s.repo.GetPath(r.Context(), oldExam.PathID)
		if lpErr != nil || !lp.IsAllStepsCompleted() {
			stdhttp.Error(w, "complete all chapters before retaking the Final Certification Exam", stdhttp.StatusForbidden)
			return
		}
	}

	now := time.Now().UTC()
	duration := oldExam.DurationMins
	if duration <= 0 {
		duration = 60
	}
	newExam := oldExam
	newExam.ID = newID("exam")
	newExam.DurationMins = duration
	newExam.Status = domain.ExamStatusPending
	newExam.CreatedAt = now
	newExam.UpdatedAt = now

	if err := s.repo.SaveExam(r.Context(), newExam); err != nil {
		slog.Error("save retake exam", "old_exam_id", examID, "new_exam_id", newExam.ID, "err", err)
		stdhttp.Error(w, "failed to create retake exam", stdhttp.StatusInternalServerError)
		return
	}

	slog.Info("diagnostic_exam_retake_created",
		"req_id", RequestIDFromContext(r.Context()),
		"old_exam_id", examID,
		"new_exam_id", newExam.ID,
		"target_language", newExam.TargetLanguage,
		"duration_mins", newExam.DurationMins,
	)

	if wantsJSON(r) {
		writeExamJSON(w, stdhttp.StatusCreated, map[string]any{
			"exam_id":  newExam.ID,
			"exam_url": "/exams/" + newExam.ID,
		})
		return
	}
	stdhttp.Redirect(w, r, "/exams/"+newExam.ID, stdhttp.StatusSeeOther)
}

func (s *Server) handleGetExamResultsJSON(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	examID := strings.TrimSpace(r.PathValue("id"))
	exam, err := s.repo.GetExam(r.Context(), examID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			writeExamJSONError(w, stdhttp.StatusNotFound, "diagnostic exam not found")
			return
		}
		slog.Error("get exam for results json", "exam_id", examID, "err", err)
		writeExamJSONError(w, stdhttp.StatusInternalServerError, "failed to load diagnostic exam")
		return
	}
	if !s.requireOwner(w, r, exam.UserID) {
		return
	}
	if !s.requireProfileOwner(w, r, exam.ProfileID) {
		return
	}

	result, err := s.repo.GetExamResult(r.Context(), examID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			writeExamJSONError(w, stdhttp.StatusNotFound, "exam results not found")
			return
		}
		slog.Error("get exam result json", "exam_id", examID, "err", err)
		writeExamJSONError(w, stdhttp.StatusInternalServerError, "failed to load exam results")
		return
	}

	writeExamJSON(w, stdhttp.StatusOK, map[string]any{
		"schema_version": domain.ExamSchemaVersion,
		"exam":           exam.ToPublicEnvelope(),
		"result":         result,
	})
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
	if !s.requireProfileOwner(w, r, exam.ProfileID) {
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
	if !s.requireAgyLogin(w, r) {
		return
	}
	examID := strings.TrimSpace(r.PathValue("id"))
	exam, err := s.repo.GetExam(r.Context(), examID)
	if err != nil {
		renderComponent(r.Context(), w, stdhttp.StatusNotFound, ui.ErrorBanner("Diagnostic exam not found.", false))
		return
	}
	if !s.requireOwner(w, r, exam.UserID) {
		return
	}
	if !s.requireProfileOwner(w, r, exam.ProfileID) {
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

	// Prevent duplicate concurrent path-generation jobs for the same profile.
	s.jobsMu.RLock()
	alreadyGenerating := false
	for _, jm := range s.jobs {
		if !jm.done && jm.kind == "path" && jm.profileID == profile.ID {
			alreadyGenerating = true
			break
		}
	}
	s.jobsMu.RUnlock()
	if alreadyGenerating {
		s.releaseJobSlot()
		if r.FormValue("async") == "1" {
			if isHTMXRequest(r) {
				w.Header().Set("HX-Redirect", "/")
				w.WriteHeader(stdhttp.StatusOK)
				return
			}
			stdhttp.Redirect(w, r, "/", stdhttp.StatusSeeOther)
			return
		}
		renderComponent(r.Context(), w, stdhttp.StatusConflict, ui.ErrorBanner("A learning path is already being generated for this track.", false))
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

	if r.FormValue("async") == "1" {
		if isHTMXRequest(r) {
			w.Header().Set("HX-Redirect", "/")
			w.WriteHeader(stdhttp.StatusOK)
			return
		}
		stdhttp.Redirect(w, r, "/", stdhttp.StatusSeeOther)
		return
	}

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.LiveStreamPanel(jobID, pathID))
}

func isHTMXRequest(r *stdhttp.Request) bool {
	return r != nil && strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true")
}

// handleRerunExam resets an errored or pending exam to ExamStatusGenerating and
// re-runs AI exam generation asynchronously with the active model/mode settings.
func (s *Server) handleRerunExam(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if !s.requireAgyLogin(w, r) {
		return
	}
	examID := strings.TrimSpace(r.PathValue("id"))
	exam, err := s.repo.GetExam(r.Context(), examID)
	if err != nil {
		stdhttp.Error(w, "diagnostic exam not found", stdhttp.StatusNotFound)
		return
	}
	if !s.requireOwner(w, r, exam.UserID) {
		return
	}
	if !s.requireProfileOwner(w, r, exam.ProfileID) {
		return
	}
	if exam.Status != domain.ExamStatusError && exam.Status != domain.ExamStatusPending {
		stdhttp.Error(w, "only errored or pending exams can be rerun", stdhttp.StatusConflict)
		return
	}
	if !s.acquireJobSlot() {
		stdhttp.Error(w, "Athena is busy; please retry shortly", stdhttp.StatusTooManyRequests)
		return
	}
	profile, err := s.repo.GetProfile(r.Context(), exam.ProfileID)
	if err != nil {
		s.releaseJobSlot()
		stdhttp.Error(w, "developer profile not found", stdhttp.StatusNotFound)
		return
	}

	now := time.Now().UTC()
	exam.Status = domain.ExamStatusGenerating
	exam.Questions = []domain.ExamQuestion{}
	exam.Summary = "Re-running AI testing criteria generation..."
	exam.UpdatedAt = now
	if err := s.repo.SaveExam(r.Context(), exam); err != nil {
		s.releaseJobSlot()
		slog.Error("save rerun placeholder exam", "exam_id", exam.ID, "err", err)
		stdhttp.Error(w, "failed to queue exam rerun", stdhttp.StatusInternalServerError)
		return
	}

	jobID := newID("job")
	if exam.EffectiveKind() == domain.ExamKindFinal && strings.TrimSpace(exam.PathID) != "" {
		lp, lpErr := s.repo.GetPath(r.Context(), exam.PathID)
		if lpErr != nil || !lp.IsAllStepsCompleted() {
			s.releaseJobSlot()
			stdhttp.Error(w, "complete all chapters before rerunning the Final Certification Exam", stdhttp.StatusForbidden)
			return
		}
		meta := s.registerExamJob(jobID, profile.UserID, profile.ID, exam.ID)
		s.jobsMu.Lock()
		meta.pathID = lp.ID
		s.jobsMu.Unlock()
		s.wg.Add(1)
		go s.runFinalExamGenerationJob(jobID, exam.ID, profile, lp)
	} else {
		s.registerExamJob(jobID, profile.UserID, profile.ID, exam.ID)
		s.wg.Add(1)
		go s.runExamGenerationJob(jobID, exam.ID, profile)
	}

	if isHTMXRequest(r) {
		w.Header().Set("HX-Redirect", "/")
		w.WriteHeader(stdhttp.StatusOK)
		return
	}
	stdhttp.Redirect(w, r, "/", stdhttp.StatusSeeOther)
}
