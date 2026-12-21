package http

import (
	"errors"
	"fmt"
	"log/slog"
	stdhttp "net/http"
	"net/url"
	"strings"

	"athena/internal/agent"
	"athena/internal/domain"
	"athena/internal/repo"
	"athena/internal/ui"
)

func (s *Server) findPathAndStep(r *stdhttp.Request, w stdhttp.ResponseWriter) (domain.LearningPath, domain.SkillProfile, domain.LearningStep, int, bool) {
	pathID := strings.TrimSpace(r.PathValue("id"))
	stepID := strings.TrimSpace(r.PathValue("step_id"))
	if pathID == "" || stepID == "" {
		stdhttp.Error(w, "path id and chapter id are required", stdhttp.StatusBadRequest)
		return domain.LearningPath{}, domain.SkillProfile{}, domain.LearningStep{}, -1, false
	}

	lp, err := s.repo.GetPath(r.Context(), pathID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "learning path not found", stdhttp.StatusNotFound)
			return domain.LearningPath{}, domain.SkillProfile{}, domain.LearningStep{}, -1, false
		}
		slog.Error("get path for chapter", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to load learning path", stdhttp.StatusInternalServerError)
		return domain.LearningPath{}, domain.SkillProfile{}, domain.LearningStep{}, -1, false
	}

	var profile domain.SkillProfile
	if strings.TrimSpace(lp.ProfileID) != "" {
		p, pErr := s.repo.GetProfile(r.Context(), lp.ProfileID)
		if pErr != nil {
			if errors.Is(pErr, repo.ErrNotFound) {
				stdhttp.Error(w, "profile not found", stdhttp.StatusNotFound)
				return domain.LearningPath{}, domain.SkillProfile{}, domain.LearningStep{}, -1, false
			}
			slog.Error("get profile for chapter", "profile_id", lp.ProfileID, "err", pErr)
			stdhttp.Error(w, "failed to load profile", stdhttp.StatusInternalServerError)
			return domain.LearningPath{}, domain.SkillProfile{}, domain.LearningStep{}, -1, false
		}
		if !s.requireOwner(w, r, p.UserID) {
			return domain.LearningPath{}, domain.SkillProfile{}, domain.LearningStep{}, -1, false
		}
		profile = p
	}

	for idx, step := range lp.Steps {
		if step.ID == stepID {
			return lp, profile, step, idx, true
		}
	}

	stdhttp.Error(w, "chapter not found", stdhttp.StatusNotFound)
	return domain.LearningPath{}, domain.SkillProfile{}, domain.LearningStep{}, -1, false
}

func (s *Server) ensureStepUnlocked(w stdhttp.ResponseWriter, r *stdhttp.Request, lp domain.LearningPath, step domain.LearningStep, idx int, isAPI bool) bool {
	unlocked, blocker := lp.IsStepIndexUnlocked(idx)
	if unlocked {
		return true
	}

	msg := fmt.Sprintf("Lesson locked: complete Chapter %d (%s) before starting Chapter %d (%s).",
		idx, "previous chapter", step.Order, step.Title)
	if blocker != nil {
		msg = fmt.Sprintf("Lesson locked: complete Chapter %d (%s) before starting Chapter %d (%s).",
			blocker.Order, blocker.Title, step.Order, step.Title)
	}

	if isAPI || wantsJSON(r) || strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true") {
		if wantsJSON(r) {
			writeExamJSONError(w, stdhttp.StatusForbidden, msg)
			return false
		}
		stdhttp.Error(w, msg, stdhttp.StatusForbidden)
		return false
	}

	stdhttp.Redirect(w, r, fmt.Sprintf("/dashboard/%s?notice=%s", url.PathEscape(lp.ID), url.QueryEscape(msg)), stdhttp.StatusSeeOther)
	return false
}

// handleChapterStudyPage serves GET /paths/{id}/chapters/{step_id}.
func (s *Server) handleChapterStudyPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	lp, profile, step, idx, ok := s.findPathAndStep(r, w)
	if !ok {
		return
	}
	if !s.ensureStepUnlocked(w, r, lp, step, idx, false) {
		return
	}
	user := s.currentUser(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := ui.ChapterStudyPage(user, profile, lp, step, idx, len(lp.Steps)).Render(r.Context(), w); err != nil {
		slog.Error("render_chapter_study_error", "error", err, "path_id", lp.ID, "step_id", step.ID)
	}
}

// handleChapterTestPage serves GET /paths/{id}/chapters/{step_id}/test.
func (s *Server) handleChapterTestPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	lp, profile, step, idx, ok := s.findPathAndStep(r, w)
	if !ok {
		return
	}
	if !s.ensureStepUnlocked(w, r, lp, step, idx, false) {
		return
	}
	user := s.currentUser(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := ui.ChapterTestPage(user, profile, lp, step, idx, len(lp.Steps)).Render(r.Context(), w); err != nil {
		slog.Error("render_chapter_test_error", "error", err, "path_id", lp.ID, "step_id", step.ID)
	}
}

// handleSubmitChapterTest serves POST /api/paths/{id}/chapters/{step_id}/submit.
func (s *Server) handleSubmitChapterTest(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		stdhttp.Error(w, "invalid chapter test submission", stdhttp.StatusBadRequest)
		return
	}

	lp, profile, step, idx, ok := s.findPathAndStep(r, w)
	if !ok {
		return
	}
	if !s.ensureStepUnlocked(w, r, lp, step, idx, true) {
		return
	}

	targetLang := strings.TrimSpace(profile.TargetLanguage)
	if targetLang == "" {
		targetLang = "Go"
	}
	questions := step.EffectiveMasteryQuestions(targetLang)
	for _, q := range questions {
		if q.EffectiveType() == domain.ChapterQuestionCoding {
			if !s.requireAgyLogin(w, r) {
				return
			}
			break
		}
	}
	// Pre-collect all non-trivial coding submissions and grade them in a single
	// batched fast-model agy call instead of 1 call per coding question.
	var codingBatch []agent.ChapterCodingSubmission
	for _, q := range questions {
		if q.EffectiveType() != domain.ChapterQuestionCoding {
			continue
		}
		code := strings.TrimSpace(r.FormValue("code_" + q.ID))
		starter := strings.TrimSpace(q.StarterCode)
		if code != "" && code != starter && len(code) >= 16 {
			evalStep := step
			if strings.TrimSpace(q.Concept) != "" {
				evalStep.Title = q.Concept
			}
			if strings.TrimSpace(q.Prompt) != "" {
				evalStep.KataPrompt = q.Prompt
				if len(q.Constraints) > 0 {
					evalStep.KataPrompt += "\nRequirements: " + strings.Join(q.Constraints, "; ")
				}
			}
			if strings.TrimSpace(q.Explanation) != "" {
				evalStep.FeynmanQuestion = q.Explanation
			}
			codingBatch = append(codingBatch, agent.ChapterCodingSubmission{
				QuestionID: q.ID,
				Step:       evalStep,
				Submission: code,
			})
		}
	}

	var (
		batchResults map[string]domain.SkillTestResult
		batchErr     error
	)
	if len(codingBatch) > 0 && s.runner != nil {
		siloUser := s.resolveSiloOwner(r, profile, lp.ProfileID)
		batchResults, _, batchErr = s.runner.TestChapterCodingBatch(r.Context(), siloUser, targetLang, step, codingBatch)
		if batchErr != nil {
			slog.Warn("chapter_coding_batch_grade_failed", "path_id", lp.ID, "step_id", step.ID, "count", len(codingBatch), "err", batchErr)
		}
	}

	items := make([]domain.ChapterQuestionResult, 0, len(questions))
	totalScore := 0
	passedCount := 0

	for _, q := range questions {
		timedOut := strings.EqualFold(strings.TrimSpace(r.FormValue("timed_out_"+q.ID)), "true")
		if q.EffectiveType() == domain.ChapterQuestionCoding {
			code := strings.TrimSpace(r.FormValue("code_" + q.ID))
			starter := strings.TrimSpace(q.StarterCode)
			passed := false
			score := 0
			feedback := "No code submitted."
			if timedOut {
				feedback = "No code submitted before the adaptive coding timer expired."
			}
			if code != "" && code != starter && len(code) >= 16 {
				if s.runner == nil {
					feedback = "AI code grader is unavailable; please retry when the AI runner is connected."
				} else if batchErr != nil {
					feedback = "AI code grading failed (" + batchErr.Error() + "). Please check AI Auth Settings and retry."
				} else if res, ok := batchResults[q.ID]; ok {
					passed = res.Passed
					if passed {
						score = 100
					} else {
						score = 45
					}
					feedback = res.Feedback
				}
			} else if code != "" {
				score = 35
				feedback = "Code submission appears incomplete or unchanged from the starter template."
			}
			if passed {
				passedCount++
			}
			totalScore += score
			items = append(items, domain.ChapterQuestionResult{
				QuestionID:  q.ID,
				Type:        domain.ChapterQuestionCoding,
				Concept:     q.Concept,
				Passed:      passed,
				TimedOut:    timedOut,
				Score:       score,
				Feedback:    feedback,
				Explanation: q.Explanation,
			})
			continue
		}

		// MCQ grading (strict 30s question).
		chosen := strings.TrimSpace(r.FormValue("choice_" + q.ID))
		expected := strings.TrimSpace(q.CorrectChoice)
		choices := q.EffectiveChoices()
		passed := false
		if chosen != "" && expected != "" {
			if strings.EqualFold(chosen, expected) {
				passed = true
			} else {
				for _, ch := range choices {
					if strings.EqualFold(strings.TrimSpace(ch.Label), chosen) &&
						(strings.EqualFold(strings.TrimSpace(ch.Text), expected) || strings.EqualFold(strings.TrimSpace(ch.ID), expected)) {
						passed = true
						break
					}
				}
			}
		}
		score := 0
		var feedback string
		if passed {
			score = 100
			passedCount++
			if timedOut {
				feedback = fmt.Sprintf("Correct! Your selected option %s was auto-locked when the timer expired.", chosen)
			} else {
				feedback = fmt.Sprintf("Correct! You selected option %s within the time limit.", chosen)
			}
		} else if chosen != "" {
			if timedOut {
				feedback = fmt.Sprintf("Time expired with option %s selected; the expected answer is %s.", chosen, expected)
			} else {
				feedback = fmt.Sprintf("You selected %s; the expected answer is %s.", chosen, expected)
			}
		} else {
			if timedOut {
				feedback = "No option selected before the 30-second timer expired."
			} else {
				feedback = "Question skipped with no option selected."
			}
		}
		totalScore += score
		items = append(items, domain.ChapterQuestionResult{
			QuestionID:  q.ID,
			Type:        domain.ChapterQuestionMCQ,
			Concept:     q.Concept,
			Passed:      passed,
			TimedOut:    timedOut,
			Score:       score,
			Feedback:    feedback,
			Explanation: q.Explanation,
		})
	}

	overallScore := 0
	if len(questions) > 0 {
		overallScore = totalScore / len(questions)
	}
	passedChapter := overallScore >= domain.ChapterPassThresholdPct

	nextStepID := ""
	if idx+1 < len(lp.Steps) {
		nextStepID = lp.Steps[idx+1].ID
	}

	if passedChapter {
		if err := s.repo.UpdateStepStatus(r.Context(), lp.ID, step.ID, domain.StepCompleted); err != nil {
			slog.Error("save_chapter_completion_error", "error", err, "path_id", lp.ID, "step_id", step.ID)
			stdhttp.Error(w, "failed to save chapter completion status", stdhttp.StatusInternalServerError)
			return
		}
		lp.Steps[idx].Status = domain.StepCompleted
	}

	res := domain.ChapterTestResult{
		PathID:      lp.ID,
		StepID:      step.ID,
		ChapterNum:  idx + 1,
		Title:       step.Title,
		Score:       overallScore,
		Passed:      passedChapter,
		PassedCount: passedCount,
		TotalCount:  len(questions),
		NextStepID:  nextStepID,
		Items:       items,
	}

	user := s.currentUser(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := ui.ChapterTestResultPage(user, profile, lp, lp.Steps[idx], res).Render(r.Context(), w); err != nil {
		slog.Error("render_chapter_test_result_error", "error", err, "path_id", lp.ID, "step_id", step.ID)
	}
}
