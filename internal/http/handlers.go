package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	stdhttp "net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"athena/internal/agent"
	"athena/internal/domain"
	"athena/internal/repo"
	"athena/internal/ui"
)

const persistTimeout = 10 * time.Second

func (s *Server) handleHealthz(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	agyStatus := "ok"
	if _, err := exec.LookPath(s.agyBin); err != nil {
		agyStatus = "missing"
	}

	dbStatus := "ok"
	statusCode := stdhttp.StatusOK
	overallStatus := "ok"
	if s.repo == nil || s.repo.DB() == nil {
		dbStatus = "error"
		overallStatus = "error"
		statusCode = stdhttp.StatusServiceUnavailable
	} else if err := s.repo.DB().PingContext(r.Context()); err != nil {
		slog.Error("healthz db ping failed", "err", err)
		dbStatus = "error"
		overallStatus = "error"
		statusCode = stdhttp.StatusServiceUnavailable
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status": overallStatus,
		"db":     dbStatus,
		"agy":    agyStatus,
	})
}

func (s *Server) handleOnboarding(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	user := s.currentUser(r)
	wantsNew := r.URL.Query().Get("new") == "1" || strings.EqualFold(r.URL.Query().Get("new"), "true")

	if user != nil && !wantsNew {
		tracks, err := s.repo.ListTracksByUser(r.Context(), user.ID)
		if err != nil {
			slog.Error("list target language tracks for dashboard hub", "user_id", user.ID, "err", err)
			stdhttp.Error(w, "failed to load learning tracks", stdhttp.StatusInternalServerError)
			return
		}
		if len(tracks) > 0 {
			s.annotateActivePathJobs(tracks)
			renderComponent(r.Context(), w, stdhttp.StatusOK, ui.DashboardHubPage(user, tracks))
			return
		}
	}

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.OnboardingPageForUser(user, s.graph.All(), nil))
}

func (s *Server) annotateActivePathJobs(tracks []domain.TargetLanguageTrack) {
	s.jobsMu.RLock()
	activeProfiles := make(map[string]bool)
	for _, meta := range s.jobs {
		if meta != nil && meta.kind == "path" && !meta.done && strings.TrimSpace(meta.profileID) != "" {
			activeProfiles[meta.profileID] = true
		}
	}
	s.jobsMu.RUnlock()

	for i := range tracks {
		if tracks[i].PathID == "" && activeProfiles[tracks[i].ProfileID] {
			tracks[i].GeneratingPath = true
		}
	}
}

// handleTracksStatus returns the authenticated user's language tracks and active
// async job states (generating exam, grading exam, building learning path) so the
// Dashboard Hub and global browser notifier stay synchronized across pages.
func (s *Server) handleTracksStatus(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	user := s.currentUser(r)
	if user == nil {
		writeExamJSONError(w, stdhttp.StatusUnauthorized, "authentication required")
		return
	}
	tracks, err := s.repo.ListTracksByUser(r.Context(), user.ID)
	if err != nil {
		slog.Error("list tracks status", "user_id", user.ID, "err", err)
		writeExamJSONError(w, stdhttp.StatusInternalServerError, "failed to load tracks")
		return
	}
	s.annotateActivePathJobs(tracks)
	if tracks == nil {
		tracks = []domain.TargetLanguageTrack{}
	}
	writeExamJSON(w, stdhttp.StatusOK, map[string]any{
		"tracks": tracks,
	})
}

func (s *Server) handleGeneratePath(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if !s.requireAgyLogin(w, r) {
		return
	}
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
		slog.Error("save profile", "profile_id", profile.ID, "err", err)
		renderComponent(r.Context(), w, stdhttp.StatusInternalServerError, ui.ErrorBanner("Failed to save skill profile.", false))
		return
	}

	jobID := newID("job")
	pathID := jobID
	s.registerJob(jobID, profile.UserID, profile.ID, pathID)
	slog.Info("path_generation_started",
		"req_id", RequestIDFromContext(r.Context()),
		"job_id", jobID,
		"profile_id", profile.ID,
		"path_id", pathID,
		"target_goal", profile.TargetGoal,
		"stack_count", len(profile.CurrentStack),
		"has_target_docs", strings.TrimSpace(profile.TargetDocs) != "",
	)

	s.wg.Add(1)
	go s.runGenerationJobWithExam(jobID, pathID, profile, nil)

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.LiveStreamPanel(jobID, pathID))
}

func (s *Server) runGenerationJobWithExam(jobID, pathID string, profile domain.SkillProfile, examResult *domain.ExamResult) {
	defer s.wg.Done()
	defer s.releaseJobSlot()
	start := time.Now()

	bgCtx, cancel := s.newBackgroundContext()
	defer cancel()

	gaps, lp, usedFallback, err := s.runner.GeneratePathWithExam(bgCtx, siloOwnerID(profile), jobID, profile, s.graph, examResult)
	if err != nil {
		slog.Error("generate path failed", "job_id", jobID, "err", err)
		if s.broker != nil {
			s.broker.Publish(domain.AgentEvent{
				JobID:     jobID,
				Type:      domain.EventError,
				Payload:   err.Error(),
				Timestamp: time.Now().UTC(),
			})
		}
		s.completeJob(jobID, true, true, "Failed to generate learning path.")
		return
	}

	lp.ID = pathID
	lp.ProfileID = profile.ID
	lp.RecalculateTotalMins()
	gaps.RecalculateCounts()

	saveCtx, saveCancel := context.WithTimeout(context.Background(), persistTimeout)
	defer saveCancel()

	if err := s.repo.SaveGapAnalysis(saveCtx, profile.ID, gaps); err != nil {
		slog.Error("save gap analysis", "job_id", jobID, "profile_id", profile.ID, "err", err)
	}
	if err := s.repo.SavePath(saveCtx, lp); err != nil {
		slog.Error("save learning path", "job_id", jobID, "path_id", pathID, "err", err)
		if s.broker != nil {
			s.broker.Publish(domain.AgentEvent{
				JobID:     jobID,
				Type:      domain.EventError,
				Payload:   "Failed to save learning path.",
				Timestamp: time.Now().UTC(),
			})
		}
		s.completeJob(jobID, usedFallback, true, "Failed to save learning path.")
		return
	}

	slog.Info("path_generation_completed",
		"job_id", jobID,
		"profile_id", profile.ID,
		"path_id", pathID,
		"used_fallback", usedFallback,
		"steps_count", len(lp.Steps),
		"total_mins", lp.TotalMins,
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

func (s *Server) handleJobStream(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	flusher, ok := w.(stdhttp.Flusher)
	if !ok {
		stdhttp.Error(w, "streaming unsupported", stdhttp.StatusInternalServerError)
		return
	}

	jobID := strings.TrimSpace(r.PathValue("id"))
	meta, exists := s.getJob(jobID)
	if !exists {
		stdhttp.Error(w, "job not found", stdhttp.StatusNotFound)
		return
	}
	if !s.requireOwner(w, r, meta.userID) {
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	reqID := RequestIDFromContext(r.Context())
	streamStart := time.Now()
	eventsSent := 0
	closeReason := "completed"
	slog.Info("sse_connected", "req_id", reqID, "job_id", jobID, "path_id", meta.pathID)
	defer func() {
		slog.Info("sse_closed",
			"req_id", reqID,
			"job_id", jobID,
			"path_id", meta.pathID,
			"events_sent", eventsSent,
			"reason", closeReason,
			"duration_ms", time.Since(streamStart).Milliseconds(),
		)
	}()

	doneBanner := func(m jobMeta) templ.Component {
		if m.failed {
			msg := m.failMsg
			if msg == "" {
				msg = "Generation failed."
			}
			return ui.ErrorBanner(msg, false)
		}
		if m.kind == "exam" {
			return ui.ExamReadyBanner(m.examID)
		}
		return ui.StreamDoneBanner(m.pathID)
	}

	if meta.done {
		eventsSent++
		closeReason = "already_done"
		_ = writeSSEComponent(r.Context(), w, flusher, "done", doneBanner(meta))
		return
	}

	events, unsub := s.broker.Subscribe(jobID)
	defer unsub()

	// Re-check completion after subscribing so fast jobs that finished before
	// Subscribe() never hang the SSE connection.
	if latest, ok := s.getJob(jobID); ok && latest.done {
		eventsSent++
		closeReason = "already_done"
		_ = writeSSEComponent(r.Context(), w, flusher, "done", doneBanner(latest))
		return
	}

	for {
		select {
		case <-r.Context().Done():
			closeReason = "client_disconnected"
			return
		case <-s.shutdownCh:
			closeReason = "server_shutdown"
			return
		case <-meta.doneCh:
			latest, _ := s.getJob(jobID)
			eventsSent++
			closeReason = "done_channel"
			_ = writeSSEComponent(r.Context(), w, flusher, "done", doneBanner(latest))
			return
		case ev, ok := <-events:
			if !ok {
				if !waitForDone(r.Context(), meta.doneCh) {
					closeReason = "client_disconnected"
					return
				}
				latest, _ := s.getJob(jobID)
				eventsSent++
				closeReason = "broker_closed"
				_ = writeSSEComponent(r.Context(), w, flusher, "done", doneBanner(latest))
				return
			}

			switch ev.Type {
			case domain.EventThought:
				if err := writeSSEComponent(r.Context(), w, flusher, "thought", ui.ThoughtLine(ev.Payload)); err != nil {
					closeReason = "write_error"
					return
				}
				eventsSent++
			case domain.EventArtifact:
				comp, ok := renderArtifactComponent(meta, ev.ArtifactName, ev.Payload)
				if !ok {
					continue
				}
				if err := writeSSEComponent(r.Context(), w, flusher, "artifact", comp); err != nil {
					closeReason = "write_error"
					return
				}
				eventsSent++
			case domain.EventError:
				if err := writeSSEComponent(r.Context(), w, flusher, "error", ui.ErrorBanner(ev.Payload, true)); err != nil {
					closeReason = "write_error"
					return
				}
				eventsSent++
			case domain.EventDone:
				if !waitForDone(r.Context(), meta.doneCh) {
					closeReason = "client_disconnected"
					return
				}
				if latest, ok := s.getJob(jobID); ok {
					meta = latest
				}
				eventsSent++
				_ = writeSSEComponent(r.Context(), w, flusher, "done", doneBanner(meta))
				return
			}
		}
	}
}

func (s *Server) handleDashboard(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	pathID := strings.TrimSpace(r.PathValue("path_id"))
	lp, err := s.repo.GetPath(r.Context(), pathID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "learning path not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("get learning path", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to load learning path", stdhttp.StatusInternalServerError)
		return
	}

	var profile domain.SkillProfile
	var ga domain.GapAnalysis
	if lp.ProfileID != "" {
		if p, err := s.repo.GetProfile(r.Context(), lp.ProfileID); err == nil {
			if !s.requireOwner(w, r, p.UserID) {
				return
			}
			profile = p
		} else if !errors.Is(err, repo.ErrNotFound) {
			slog.Error("get profile for dashboard", "profile_id", lp.ProfileID, "err", err)
		}

		if g, err := s.repo.GetGapAnalysis(r.Context(), lp.ProfileID); err == nil {
			ga = g
		} else if !errors.Is(err, repo.ErrNotFound) {
			slog.Error("get gap analysis for dashboard", "profile_id", lp.ProfileID, "err", err)
		}
	}

	frictions, err := s.repo.ListFrictionLogs(r.Context(), pathID)
	if err != nil {
		slog.Error("list friction logs", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to load friction logs", stdhttp.StatusInternalServerError)
		return
	}

	preStandup := domain.NextPreStandupSteps(lp, 20)
	notice := strings.TrimSpace(r.URL.Query().Get("notice"))
	if notice == "" {
		if meta, ok := s.getJob(pathID); ok && meta.fallback {
			notice = "Generated with deterministic fallback because the agy runtime was unavailable."
		}
	}

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.DashboardPage(profile, ga, lp, preStandup, frictions, notice))
}

func (s *Server) handleAddGapSkill(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	profileID := strings.TrimSpace(r.PathValue("profile_id"))
	if !s.requireProfileOwner(w, r, profileID) {
		return
	}
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		stdhttp.Error(w, "invalid form data", stdhttp.StatusBadRequest)
		return
	}

	concept := strings.TrimSpace(r.FormValue("concept"))
	status := domain.ConceptStatus(strings.ToLower(strings.TrimSpace(r.FormValue("status"))))
	if status == "" {
		status = domain.ConceptStatusLearn
	}
	reason := strings.TrimSpace(r.FormValue("reason"))
	if reason == "" {
		reason = "Manually added by learner."
	}

	estimatedMins := 20
	switch status {
	case domain.ConceptStatusSkip:
		estimatedMins = 0
	case domain.ConceptStatusDiff:
		estimatedMins = 15
	}

	item := domain.ConceptDiff{
		Concept:       concept,
		Status:        status,
		MappedFrom:    strings.TrimSpace(r.FormValue("mapped_from")),
		Reason:        reason,
		EstimatedMins: estimatedMins,
		Manual:        true,
	}
	if err := item.Validate(); err != nil {
		stdhttp.Error(w, err.Error(), stdhttp.StatusBadRequest)
		return
	}

	ga, err := s.repo.AddGapSkill(r.Context(), profileID, item)
	if err != nil {
		slog.Error("add gap skill", "profile_id", profileID, "concept", concept, "err", err)
		stdhttp.Error(w, "failed to add gap skill", stdhttp.StatusInternalServerError)
		return
	}

	pathID := strings.TrimSpace(r.FormValue("path_id"))
	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.GapSummaryCardWithSync(profileID, pathID, ga, pathID != ""))
}

func (s *Server) handleRemoveGapSkill(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	profileID := strings.TrimSpace(r.PathValue("profile_id"))
	if !s.requireProfileOwner(w, r, profileID) {
		return
	}
	concept := strings.TrimSpace(r.URL.Query().Get("concept"))
	if concept == "" {
		stdhttp.Error(w, "concept query parameter is required", stdhttp.StatusBadRequest)
		return
	}

	ga, err := s.repo.RemoveGapSkill(r.Context(), profileID, concept)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "gap concept not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("remove gap skill", "profile_id", profileID, "concept", concept, "err", err)
		stdhttp.Error(w, "failed to remove gap skill", stdhttp.StatusInternalServerError)
		return
	}

	pathID := strings.TrimSpace(r.URL.Query().Get("path_id"))
	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.GapSummaryCardWithSync(profileID, pathID, ga, pathID != ""))
}

func (s *Server) handleSyncPathFromGaps(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	pathID := strings.TrimSpace(r.PathValue("id"))
	existing, err := s.repo.GetPath(r.Context(), pathID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "learning path not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("get path for gap sync", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to load learning path", stdhttp.StatusInternalServerError)
		return
	}
	if !s.requireProfileOwner(w, r, existing.ProfileID) {
		return
	}

	synced, ga, err := s.repo.SyncPathFromGaps(r.Context(), pathID, domain.SyncUnfinishedStepsWithGaps)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "gap analysis not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("sync path from gaps", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to sync learning path", stdhttp.StatusInternalServerError)
		return
	}

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.LearningTimelineWithGapSyncOOB(synced, synced.ProfileID, ga))
}

func (s *Server) handleUpdateStepStatus(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	pathID := strings.TrimSpace(r.PathValue("id"))
	stepID := strings.TrimSpace(r.PathValue("step_id"))
	existing, err := s.repo.GetPath(r.Context(), pathID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "learning path not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("get path for status update", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to load learning path", stdhttp.StatusInternalServerError)
		return
	}
	if !s.requireProfileOwner(w, r, existing.ProfileID) {
		return
	}
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		stdhttp.Error(w, "invalid form data", stdhttp.StatusBadRequest)
		return
	}

	status := domain.StepStatus(strings.TrimSpace(r.FormValue("status")))
	switch status {
	case domain.StepPending, domain.StepInProgress, domain.StepCompleted:
	case domain.StepSkipped:
		stdhttp.Error(w, "skipping lessons is disabled: complete each chapter to unlock the next", stdhttp.StatusForbidden)
		return
	default:
		stdhttp.Error(w, fmt.Sprintf("invalid status %q", status), stdhttp.StatusBadRequest)
		return
	}

	stepIdx := -1
	var targetStep domain.LearningStep
	for i, st := range existing.Steps {
		if st.ID == stepID {
			stepIdx = i
			targetStep = st
			break
		}
	}
	if stepIdx < 0 {
		stdhttp.Error(w, "step not found", stdhttp.StatusNotFound)
		return
	}
	if !s.ensureStepUnlocked(w, r, existing, targetStep, stepIdx, true) {
		return
	}
	// Prevent reverting an already-completed step when a later step is already completed
	// (which would violate the strict sequential completion invariant).
	if status != domain.StepCompleted {
		for i := stepIdx + 1; i < len(existing.Steps); i++ {
			if existing.Steps[i].Status == domain.StepCompleted {
				stdhttp.Error(w, "cannot revert a chapter while subsequent chapters are already completed", stdhttp.StatusConflict)
				return
			}
		}
	}

	if err := s.repo.UpdateStepStatus(r.Context(), pathID, stepID, status); err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "step not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("update step status", "path_id", pathID, "step_id", stepID, "err", err)
		stdhttp.Error(w, "failed to update step status", stdhttp.StatusInternalServerError)
		return
	}

	lp, err := s.repo.GetPath(r.Context(), pathID)
	if err != nil {
		slog.Error("reload path after status update", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to reload learning path", stdhttp.StatusInternalServerError)
		return
	}

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.LearningTimeline(lp))
}

func (s *Server) handleReorderSteps(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	pathID := strings.TrimSpace(r.PathValue("id"))
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		stdhttp.Error(w, "invalid form data", stdhttp.StatusBadRequest)
		return
	}

	lp, err := s.repo.GetPath(r.Context(), pathID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "learning path not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("get path for reorder", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to load learning path", stdhttp.StatusInternalServerError)
		return
	}
	if !s.requireProfileOwner(w, r, lp.ProfileID) {
		return
	}

	proposedOrder, err := parseProposedOrder(lp.Steps, r.FormValue("order"), r.FormValue("step_id"), r.FormValue("direction"))
	if err != nil {
		stdhttp.Error(w, err.Error(), stdhttp.StatusBadRequest)
		return
	}
	// Preserve strict sequential progression: completed chapters are locked in place
	// and cannot be moved or displaced by incomplete chapters.
	if lp.IsAllStepsCompleted() {
		stdhttp.Error(w, "cannot reorder a completed learning path", stdhttp.StatusForbidden)
		return
	}
	stepByID := make(map[string]domain.LearningStep, len(lp.Steps))
	for _, st := range lp.Steps {
		stepByID[st.ID] = st
	}
	seenIncomplete := false
	for i, id := range proposedOrder {
		st := stepByID[id]
		if st.Status == domain.StepCompleted {
			if seenIncomplete || lp.Steps[i].ID != id {
				stdhttp.Error(w, "completed chapters are locked in sequential order and cannot be reordered", stdhttp.StatusForbidden)
				return
			}
		} else {
			seenIncomplete = true
		}
	}
	proposedOrderCSV := strings.Join(proposedOrder, ",")

	forceRaw := strings.TrimSpace(r.FormValue("force"))
	force := strings.EqualFold(forceRaw, "true") || forceRaw == "1"

	if !force {
		if violations := lp.CheckReorderPrerequisites(proposedOrder); len(violations) > 0 {
			if !s.requireAgyLogin(w, r) {
				return
			}
			justification := strings.TrimSpace(r.FormValue("justification"))
			var profile domain.SkillProfile
			if p, pErr := s.repo.GetProfile(r.Context(), lp.ProfileID); pErr == nil {
				profile = p
			}
			siloUser := s.resolveSiloOwner(r, profile, lp.ProfileID)
			result, _, err := s.runner.DebateReorderForLanguage(r.Context(), siloUser, profile.TargetLanguage, lp, proposedOrder, justification)
			if err != nil {
				slog.Error("debate reorder failed", "path_id", pathID, "err", err)
				stdhttp.Error(w, "failed to evaluate reorder", stdhttp.StatusInternalServerError)
				return
			}
			// Code already determined prerequisites break; never apply without force=true.
			result.Approved = false
			renderComponent(r.Context(), w, stdhttp.StatusOK, ui.MentorDebateDrawer(pathID, proposedOrderCSV, result))
			return
		}
	}

	if err := s.repo.ReorderSteps(r.Context(), pathID, proposedOrder); err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "learning path not found", stdhttp.StatusNotFound)
			return
		}
		if errors.Is(err, repo.ErrCompletedStepLocked) {
			stdhttp.Error(w, "completed chapters are locked in sequential order and cannot be reordered", stdhttp.StatusForbidden)
			return
		}
		slog.Error("reorder steps", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to reorder steps", stdhttp.StatusBadRequest)
		return
	}

	updated, err := s.repo.GetPath(r.Context(), pathID)
	if err != nil {
		slog.Error("reload path after reorder", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to reload learning path", stdhttp.StatusInternalServerError)
		return
	}

	w.Header().Set("HX-Retarget", "#learning-timeline")
	w.Header().Set("HX-Reswap", "outerHTML")
	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.LearningTimeline(updated))
}

func (s *Server) handleVerifyStep(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if !s.requireAgyLogin(w, r) {
		return
	}
	pathID := strings.TrimSpace(r.PathValue("id"))
	stepID := strings.TrimSpace(r.PathValue("step_id"))
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		stdhttp.Error(w, "invalid form data", stdhttp.StatusBadRequest)
		return
	}

	lp, err := s.repo.GetPath(r.Context(), pathID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "learning path not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("get path for verify", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to load learning path", stdhttp.StatusInternalServerError)
		return
	}
	if !s.requireProfileOwner(w, r, lp.ProfileID) {
		return
	}

	stepIdx := -1
	var step domain.LearningStep
	for i, st := range lp.Steps {
		if st.ID == stepID {
			stepIdx = i
			step = st
			break
		}
	}
	if stepIdx < 0 {
		stdhttp.Error(w, "step not found", stdhttp.StatusNotFound)
		return
	}
	if !s.ensureStepUnlocked(w, r, lp, step, stepIdx, true) {
		return
	}

	answer := r.FormValue("answer")
	var profile domain.SkillProfile
	if p, pErr := s.repo.GetProfile(r.Context(), lp.ProfileID); pErr == nil {
		profile = p
	}
	siloUser := s.resolveSiloOwner(r, profile, lp.ProfileID)
	result, _, err := s.runner.TestSkillForLanguage(r.Context(), siloUser, profile.TargetLanguage, step, answer)
	if err != nil {
		slog.Error("test skill failed", "path_id", pathID, "step_id", stepID, "err", err)
		stdhttp.Error(w, "failed to evaluate answer", stdhttp.StatusInternalServerError)
		return
	}

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.SkillTestCard(result))
}

func (s *Server) handleRecalibratePath(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	pathID := strings.TrimSpace(r.PathValue("id"))
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		stdhttp.Error(w, "invalid form data", stdhttp.StatusBadRequest)
		return
	}

	missedDays, err := strconv.Atoi(strings.TrimSpace(r.FormValue("missed_days")))
	if err != nil || missedDays < 0 {
		stdhttp.Error(w, "missed_days must be a non-negative integer", stdhttp.StatusBadRequest)
		return
	}

	lp, err := s.repo.GetPath(r.Context(), pathID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "learning path not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("get path for recalibrate", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to load learning path", stdhttp.StatusInternalServerError)
		return
	}
	if !s.requireProfileOwner(w, r, lp.ProfileID) {
		return
	}

	recalibrated, _ := domain.RecalibratePath(lp, missedDays)
	if err := s.repo.SavePath(r.Context(), recalibrated); err != nil {
		slog.Error("save recalibrated path", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to save recalibrated path", stdhttp.StatusInternalServerError)
		return
	}

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.LearningTimeline(recalibrated))
}

func (s *Server) handleLogFriction(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if !s.requireAgyLogin(w, r) {
		return
	}
	pathID := strings.TrimSpace(r.PathValue("id"))
	stepID := strings.TrimSpace(r.PathValue("step_id"))
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		stdhttp.Error(w, "invalid form data", stdhttp.StatusBadRequest)
		return
	}

	blocker := strings.TrimSpace(r.FormValue("blocker"))
	if blocker == "" {
		stdhttp.Error(w, "blocker is required", stdhttp.StatusBadRequest)
		return
	}

	lp, err := s.repo.GetPath(r.Context(), pathID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			stdhttp.Error(w, "learning path not found", stdhttp.StatusNotFound)
			return
		}
		slog.Error("get path for friction", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to load learning path", stdhttp.StatusInternalServerError)
		return
	}
	if !s.requireProfileOwner(w, r, lp.ProfileID) {
		return
	}

	stepIdx := -1
	var step domain.LearningStep
	for i, st := range lp.Steps {
		if st.ID == stepID {
			stepIdx = i
			step = st
			break
		}
	}
	if stepIdx < 0 {
		stdhttp.Error(w, "step not found", stdhttp.StatusNotFound)
		return
	}
	if !s.ensureStepUnlocked(w, r, lp, step, stepIdx, true) {
		return
	}

	// Reuse an already-generated hint for the exact same (step_id, blocker)
	// without spending another Gemini call.
	var hint string
	if existingLogs, listErr := s.repo.ListFrictionLogs(r.Context(), pathID); listErr == nil {
		for _, prev := range existingLogs {
			if prev.StepID == stepID && strings.EqualFold(strings.TrimSpace(prev.Blocker), blocker) && strings.TrimSpace(prev.Hint) != "" {
				hint = prev.Hint
				slog.Info("friction_hint_cache_hit", "path_id", pathID, "step_id", stepID)
				break
			}
		}
	}
	if hint == "" {
		targetLang := ""
		var profile domain.SkillProfile
		if p, pErr := s.repo.GetProfile(r.Context(), lp.ProfileID); pErr == nil {
			profile = p
			targetLang = p.TargetLanguage
		}
		siloUser := s.resolveSiloOwner(r, profile, lp.ProfileID)
		var err error
		hint, _, err = s.runner.UnblockFrictionForLanguage(r.Context(), siloUser, targetLang, step, blocker)
		if err != nil {
			slog.Error("unblock friction failed", "path_id", pathID, "step_id", stepID, "err", err)
			stdhttp.Error(w, "failed to generate unblock hint", stdhttp.StatusInternalServerError)
			return
		}
	}

	entry := domain.FrictionLog{
		ID:        newID("fric"),
		PathID:    pathID,
		StepID:    stepID,
		Blocker:   blocker,
		Hint:      hint,
		CreatedAt: time.Now().UTC(),
	}
	if err := s.repo.SaveFrictionLog(r.Context(), entry); err != nil {
		slog.Error("save friction log", "path_id", pathID, "step_id", stepID, "err", err)
		stdhttp.Error(w, "failed to save friction log", stdhttp.StatusInternalServerError)
		return
	}

	logs, err := s.repo.ListFrictionLogs(r.Context(), pathID)
	if err != nil {
		slog.Error("list friction logs after save", "path_id", pathID, "err", err)
		stdhttp.Error(w, "failed to load friction logs", stdhttp.StatusInternalServerError)
		return
	}

	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.FrictionList(logs))
}

func renderComponent(ctx context.Context, w stdhttp.ResponseWriter, statusCode int, c templ.Component) {
	var buf bytes.Buffer
	if err := c.Render(ctx, &buf); err != nil {
		slog.Error("render templ component", "err", err)
		stdhttp.Error(w, "render error", stdhttp.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(statusCode)
	if _, err := w.Write(buf.Bytes()); err != nil {
		slog.Error("write rendered component", "err", err)
	}
}

func writeSSEComponent(ctx context.Context, w stdhttp.ResponseWriter, flusher stdhttp.Flusher, eventName string, c templ.Component) error {
	var buf bytes.Buffer
	if err := c.Render(ctx, &buf); err != nil {
		return fmt.Errorf("render sse component %q: %w", eventName, err)
	}

	normalized := strings.ReplaceAll(buf.String(), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	var frame bytes.Buffer
	fmt.Fprintf(&frame, "event: %s\n", eventName)
	for _, line := range lines {
		fmt.Fprintf(&frame, "data: %s\n", line)
	}
	frame.WriteByte('\n')

	if _, err := w.Write(frame.Bytes()); err != nil {
		return fmt.Errorf("write sse frame %q: %w", eventName, err)
	}
	flusher.Flush()
	return nil
}

func renderArtifactComponent(meta jobMeta, artifactName, payload string) (templ.Component, bool) {
	switch artifactName {
	case agent.ArtifactGaps:
		var ga domain.GapAnalysis
		if err := json.Unmarshal([]byte(payload), &ga); err != nil {
			slog.Error("decode gaps artifact for sse", "err", err)
			return nil, false
		}
		ga.RecalculateCounts()
		return ui.GapSummaryCard(meta.profileID, ga), true
	case agent.ArtifactLearningPath:
		var lp domain.LearningPath
		if err := json.Unmarshal([]byte(payload), &lp); err != nil {
			slog.Error("decode learning path artifact for sse", "err", err)
			return nil, false
		}
		if strings.TrimSpace(lp.ID) == "" {
			lp.ID = meta.pathID
		}
		if strings.TrimSpace(lp.ProfileID) == "" {
			lp.ProfileID = meta.profileID
		}
		lp.RecalculateTotalMins()
		return ui.LearningTimeline(lp), true
	default:
		return nil, false
	}
}

func waitForDone(ctx context.Context, doneCh <-chan struct{}) bool {
	if doneCh == nil {
		return true
	}
	select {
	case <-doneCh:
		return true
	case <-ctx.Done():
		return false
	}
}

func collectStackSkills(selected []string, customCSV string) []string {
	seen := make(map[string]struct{}, len(selected)+4)
	out := make([]string, 0, len(selected)+4)

	add := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		key := strings.ToLower(trimmed)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, trimmed)
	}

	for _, s := range selected {
		add(s)
	}
	for _, part := range strings.Split(customCSV, ",") {
		add(part)
	}
	return out
}

func parseProposedOrder(steps []domain.LearningStep, orderCSV, stepID, direction string) ([]string, error) {
	if trimmed := strings.TrimSpace(orderCSV); trimmed != "" {
		parts := strings.Split(trimmed, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if id := strings.TrimSpace(p); id != "" {
				out = append(out, id)
			}
		}
		if len(out) == 0 {
			return nil, errors.New("order must contain at least one step id")
		}
		return out, nil
	}

	stepID = strings.TrimSpace(stepID)
	direction = strings.ToLower(strings.TrimSpace(direction))
	if stepID == "" || direction == "" {
		return nil, errors.New("order or step_id+direction is required")
	}

	idx := -1
	out := make([]string, len(steps))
	for i, step := range steps {
		out[i] = step.ID
		if step.ID == stepID {
			idx = i
		}
	}
	if idx < 0 {
		return nil, fmt.Errorf("unknown step_id %q", stepID)
	}

	switch direction {
	case "up":
		if idx > 0 {
			out[idx-1], out[idx] = out[idx], out[idx-1]
		}
	case "down":
		if idx < len(out)-1 {
			out[idx], out[idx+1] = out[idx+1], out[idx]
		}
	default:
		return nil, fmt.Errorf("invalid direction %q (must be up or down)", direction)
	}
	return out, nil
}

func findStepByID(steps []domain.LearningStep, stepID string) (domain.LearningStep, bool) {
	for _, s := range steps {
		if s.ID == stepID {
			return s, true
		}
	}
	return domain.LearningStep{}, false
}

func siloOwnerID(profile domain.SkillProfile) string {
	if uid := strings.TrimSpace(profile.UserID); uid != "" {
		return uid
	}
	return strings.TrimSpace(profile.ID)
}

func (s *Server) resolveSiloOwner(r *stdhttp.Request, profile domain.SkillProfile, fallbackID string) string {
	if uid := strings.TrimSpace(profile.UserID); uid != "" {
		return uid
	}
	if r != nil {
		if u := s.currentUser(r); u != nil && strings.TrimSpace(u.ID) != "" {
			return strings.TrimSpace(u.ID)
		}
	}
	if fb := strings.TrimSpace(fallbackID); fb != "" {
		return fb
	}
	return strings.TrimSpace(profile.ID)
}
