package agent

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"athena/internal/domain"
)

// SiloStore persists per-(user, target_language) conversation continuity,
// longitudinal concept mastery ratings, and FTS5-indexed turn memories.
type SiloStore interface {
	GetLanguageTrack(ctx context.Context, userID, targetLanguage string) (domain.LanguageTrack, error)
	UpsertLanguageTrack(ctx context.Context, track domain.LanguageTrack) error
	ListConceptMastery(ctx context.Context, userID, targetLanguage string) ([]domain.ConceptMasteryRecord, error)
	UpsertConceptMastery(ctx context.Context, rec domain.ConceptMasteryRecord) error
	AddMemoryEntry(ctx context.Context, entry domain.MemoryEntry) error
	SearchMemoryEntries(ctx context.Context, userID, targetLanguage, query string, limit int) ([]domain.MemoryEntry, error)
}

type activeTurnManifest struct {
	JobID          string   `json:"job_id"`
	Operation      string   `json:"operation"`
	TargetLanguage string   `json:"target_language"`
	OutputDir      string   `json:"output_dir"`
	ExpectedFiles  []string `json:"expected_files"`
}

type turnConfig struct {
	UserID         string
	TargetLanguage string
	JobID          string
	Operation      string
	MemoryQuery    string
	ExpectedFiles  []string
	Stateless      bool
}

type turnSession struct {
	ws             *Workspace
	userID         string
	langSlug       string
	jobID          string
	operation      string
	track          domain.LanguageTrack
	resumeConvID   string
	rotated        bool
	stateless      bool
	hasSiloContext bool
	unlock         func()
	cleanup        bool
}

func (s *turnSession) Close() {
	if s == nil {
		return
	}
	if s.cleanup && s.ws != nil && !s.ws.Persistent {
		_ = s.ws.Cleanup()
	}
	if s.unlock != nil {
		s.unlock()
		s.unlock = nil
	}
}

func (r *Runner) lockSilo(userID, langSlug string) func() {
	key := normalizeUserID(userID) + "::" + langSlug
	v, _ := r.siloLocks.LoadOrStore(key, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (r *Runner) rotationLimit() int {
	if r != nil && r.RotationTurns > 0 {
		return r.RotationTurns
	}
	return domain.DefaultConversationRotationTurns
}

// openTurn provisions (or reuses) the persistent per-language workspace,
// acquires the per-(user, lang) turn mutex, stages active_turn.json +
// input/silo_context.md + reports/progress_report.json, and resolves the
// conversation ID to resume.
func (r *Runner) openTurn(ctx context.Context, cfg turnConfig) (*turnSession, error) {
	userID := normalizeUserID(cfg.UserID)
	langSlug := domain.SanitizeLanguageSlug(cfg.TargetLanguage)
	unlock := r.lockSilo(userID, langSlug)

	var (
		ws      *Workspace
		err     error
		cleanup bool
	)
	if strings.TrimSpace(cfg.TargetLanguage) != "" || r.Silo != nil {
		ws, err = EnsureLanguageWorkspace(r.WorkspaceRoot, userID, langSlug, r.RuntimeSkillsDir)
	} else {
		ws, err = NewWorkspace(r.WorkspaceRoot, userID, cfg.JobID, r.RuntimeSkillsDir)
		cleanup = !r.KeepWorkspace
	}
	if err != nil {
		unlock()
		return nil, err
	}

	ws.CleanOutputFiles(cfg.ExpectedFiles...)
	ws.CleanInputFiles(
		"exam_result.json",
		"target_docs.md",
		"kb_context.md",
		"exam.json",
		"exam_submission.json",
		"friction.json",
		"submission.json",
		"reorder_request.json",
	)

	sess := &turnSession{
		ws:        ws,
		userID:    userID,
		langSlug:  langSlug,
		jobID:     cfg.JobID,
		operation: cfg.Operation,
		stateless: cfg.Stateless,
		track: domain.LanguageTrack{
			UserID:         userID,
			TargetLanguage: langSlug,
			WorkspaceDir:   ws.Dir,
		},
		unlock:  unlock,
		cleanup: cleanup,
	}

	if err := ws.WriteInputJSON("active_turn.json", activeTurnManifest{
		JobID:          cfg.JobID,
		Operation:      cfg.Operation,
		TargetLanguage: langSlug,
		OutputDir:      "output",
		ExpectedFiles:  cfg.ExpectedFiles,
	}); err != nil {
		sess.Close()
		return nil, fmt.Errorf("write active_turn manifest: %w", err)
	}

	if r.Silo != nil {
		if existing, getErr := r.Silo.GetLanguageTrack(ctx, userID, langSlug); getErr == nil {
			sess.track = existing
			sess.track.WorkspaceDir = ws.Dir
			if !cfg.Stateless && existing.ConversationID != "" {
				if existing.TurnCount >= r.rotationLimit() {
					sess.rotated = true
					sess.resumeConvID = ""
					slog.Info("agy_silo_conversation_rotated",
						"user_id", userID,
						"target_language", langSlug,
						"prev_turns", existing.TurnCount,
					)
				} else {
					sess.resumeConvID = existing.ConversationID
				}
			}
		}

		concepts, _ := r.Silo.ListConceptMastery(ctx, userID, langSlug)
		memories, _ := r.Silo.SearchMemoryEntries(ctx, userID, langSlug, cfg.MemoryQuery, 8)
		report := domain.BuildProgressReport(sess.track, concepts)
		if err := ws.WriteReportJSON("progress_report.json", report); err != nil {
			slog.Warn("silo_progress_report_write_failed", "user_id", userID, "lang", langSlug, "err", err)
		}
		siloMD := domain.FormatSiloContextMarkdown(sess.track, concepts, memories, domain.DefaultSiloContextMaxBytes)
		if strings.TrimSpace(siloMD) != "" {
			if err := ws.WriteInputText("silo_context.md", siloMD); err == nil {
				sess.hasSiloContext = true
			}
		}
	}

	return sess, nil
}

// execInSilo runs agy inside sess.ws resuming sess.resumeConvID when available.
// If resuming a prior conversation fails (e.g. expired/missing agy conversation),
// it automatically retries once with a fresh conversation seeded by silo_context.md.
func (r *Runner) execInSilo(ctx context.Context, sess *turnSession, prompt string) (string, error) {
	return r.execInSiloWithModel(ctx, sess, prompt, "")
}

// execInSiloWithModel runs agy inside sess.ws using modelOverride when non-empty.
func (r *Runner) execInSiloWithModel(ctx context.Context, sess *turnSession, prompt, modelOverride string) (string, error) {
	convID, err := r.execAgyWithModel(ctx, sess.ws, sess.jobID, prompt, sess.resumeConvID, modelOverride)
	if err != nil && sess.resumeConvID != "" && ctx.Err() == nil {
		slog.Warn("agy_silo_resume_failed_retrying_fresh",
			"job_id", sess.jobID,
			"user_id", sess.userID,
			"target_language", sess.langSlug,
			"stale_conversation_id", sess.resumeConvID,
			"err", err,
		)
		sess.resumeConvID = ""
		sess.rotated = true
		convID, err = r.execAgyWithModel(ctx, sess.ws, sess.jobID, prompt, "", modelOverride)
	}
	if err != nil {
		return convID, err
	}
	if convID == "" {
		convID = sess.resumeConvID
	}
	return convID, nil
}

// commitTurn persists updated conversation continuity, turn counts, optional
// overall rating, concept mastery updates, and a distilled memory entry.
func (r *Runner) commitTurn(
	ctx context.Context,
	sess *turnSession,
	convID string,
	overallRating *int,
	concepts []domain.ConceptMasteryRecord,
	memory *domain.MemoryEntry,
) {
	if r == nil || r.Silo == nil || sess == nil {
		return
	}
	now := time.Now().UTC()
	track := sess.track
	track.UserID = sess.userID
	track.TargetLanguage = sess.langSlug
	track.WorkspaceDir = sess.ws.Dir
	if !sess.stateless {
		if sess.rotated {
			track.ConversationID = ""
			track.TurnCount = 1
		} else {
			track.TurnCount++
		}
		if strings.TrimSpace(convID) != "" {
			track.ConversationID = strings.TrimSpace(convID)
		}
	}
	if overallRating != nil {
		rVal := *overallRating
		if rVal < 0 {
			rVal = 0
		}
		if rVal > 100 {
			rVal = 100
		}
		track.OverallRating = rVal
	}
	track.UpdatedAt = now
	if err := r.Silo.UpsertLanguageTrack(ctx, track); err != nil {
		slog.Warn("silo_track_upsert_failed", "user_id", sess.userID, "lang", sess.langSlug, "err", err)
	}

	for _, c := range concepts {
		c.UserID = sess.userID
		c.TargetLanguage = sess.langSlug
		if c.LastSeenAt.IsZero() {
			c.LastSeenAt = now
		}
		if err := r.Silo.UpsertConceptMastery(ctx, c); err != nil {
			slog.Warn("silo_concept_upsert_failed", "user_id", sess.userID, "lang", sess.langSlug, "concept", c.ConceptSlug, "err", err)
		}
	}

	if memory != nil && strings.TrimSpace(memory.Summary) != "" {
		m := *memory
		if strings.TrimSpace(m.ID) == "" {
			m.ID = fmt.Sprintf("mem-%s-%d", sess.jobID, now.UnixNano())
		}
		m.UserID = sess.userID
		m.TargetLanguage = sess.langSlug
		if m.CreatedAt.IsZero() {
			m.CreatedAt = now
		}
		if err := r.Silo.AddMemoryEntry(ctx, m); err != nil {
			slog.Warn("silo_memory_add_failed", "user_id", sess.userID, "lang", sess.langSlug, "err", err)
		}
	}

	// Refresh reports/progress_report.json inside the persistent language folder.
	allConcepts, err := r.Silo.ListConceptMastery(ctx, sess.userID, sess.langSlug)
	if err == nil {
		report := domain.BuildProgressReport(track, allConcepts)
		_ = sess.ws.WriteReportJSON("progress_report.json", report)
	}
}

func conceptsFromExamResult(res domain.ExamResult) []domain.ConceptMasteryRecord {
	bySlug := make(map[string]domain.ConceptMasteryRecord)
	for _, cm := range res.ConceptMastery {
		slug := strings.TrimSpace(cm.Concept)
		if slug == "" {
			continue
		}
		rating := cm.Score
		if rating <= 0 {
			switch strings.ToLower(strings.TrimSpace(string(cm.Level))) {
			case "mastered":
				rating = 90
			case "partial":
				rating = 55
			default:
				rating = 25
			}
		}
		bySlug[slug] = domain.ConceptMasteryRecord{
			ConceptSlug: slug,
			Rating:      rating,
			Status:      strings.TrimSpace(string(cm.Level)),
			Attempts:    1,
		}
	}
	for _, c := range res.KnownConcepts {
		slug := strings.TrimSpace(c)
		if slug == "" {
			continue
		}
		if _, ok := bySlug[slug]; !ok {
			bySlug[slug] = domain.ConceptMasteryRecord{
				ConceptSlug: slug,
				Rating:      88,
				Status:      "mastered",
				Attempts:    1,
			}
		}
	}
	for _, c := range res.MissingConcepts {
		slug := strings.TrimSpace(c)
		if slug == "" {
			continue
		}
		if _, ok := bySlug[slug]; !ok {
			bySlug[slug] = domain.ConceptMasteryRecord{
				ConceptSlug: slug,
				Rating:      25,
				Status:      "missing",
				Attempts:    1,
			}
		}
	}
	out := make([]domain.ConceptMasteryRecord, 0, len(bySlug))
	for _, rec := range bySlug {
		out = append(out, rec)
	}
	return out
}
