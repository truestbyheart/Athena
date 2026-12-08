package http

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	stdhttp "net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"athena/internal/agent"
	"athena/internal/auth"
	"athena/internal/domain"
	"athena/internal/kb"
	"athena/internal/repo"
	"athena/internal/ui"
)

const (
	maxFormBodyBytes  = 1 << 20 // 1 MiB
	maxConcurrentJobs = 8
	jobMetaTTL        = 15 * time.Minute
)

type jobMeta struct {
	kind      string // "path" | "exam"
	userID    string
	profileID string
	pathID    string
	examID    string
	done      bool
	fallback  bool
	failed    bool
	failMsg   string
	doneCh    chan struct{}
}

// Server serves Athena's HTMX + templ web UI, REST/HTMX endpoints, and SSE streams.
type Server struct {
	repo           *repo.Repo
	graph          *domain.SkillGraph
	runner         *agent.Runner
	broker         *agent.Broker
	authMgr        *auth.Manager
	authMu         sync.RWMutex
	authMode       string
	allowDemoLogin bool
	requireAgyAuth atomic.Bool
	agyBin         string
	agyAuth        *agent.AgyAuthManager
	kbFetcher      *kb.Fetcher
	kbSourceLookup func(string) (domain.KBSource, bool)
	mux            *stdhttp.ServeMux

	jobsMu       sync.RWMutex
	jobs         map[string]*jobMeta
	jobSem       chan struct{}
	kbSyncMu     sync.Mutex
	kbSyncActive map[string]bool

	shutdownCh chan struct{}
	closeOnce  sync.Once
	wg         sync.WaitGroup
}

// NewServer constructs a concrete *Server wired with Go 1.22+ net/http routes.
func NewServer(
	r *repo.Repo,
	graph *domain.SkillGraph,
	runner *agent.Runner,
	broker *agent.Broker,
	agyBin string,
) *Server {
	if graph == nil {
		graph = domain.NewSkillGraph(nil)
	}
	if strings.TrimSpace(agyBin) == "" {
		agyBin = "agy"
	}

	s := &Server{
		repo:           r,
		graph:          graph,
		runner:         runner,
		broker:         broker,
		authMgr:        &auth.Manager{SessionSecret: randomSecretHex(), IncludeGeminiScope: true},
		authMode:       "auto",
		allowDemoLogin: true,
		agyBin:         agyBin,
		agyAuth:        agent.NewAgyAuthManager(agyBin),
		kbFetcher:      kb.NewFetcher(),
		mux:            stdhttp.NewServeMux(),
		jobs:           make(map[string]*jobMeta),
		jobSem:         make(chan struct{}, maxConcurrentJobs),
		kbSyncActive:   make(map[string]bool),
		shutdownCh:     make(chan struct{}),
	}
	s.requireAgyAuth.Store(runner != nil && runner.DisableFallback && effectiveRequiresAgyOAuth(s.authMode))
	s.agyAuth.OnStatusChange = s.persistAgyAuthStatus
	if runner != nil && runner.OnAuthFailure == nil {
		runner.OnAuthFailure = func(reason string) {
			s.agyAuth.MarkDisconnected(reason)
		}
	}
	s.restoreAgyAuthFromDB()
	s.registerRoutes()
	return s
}

func effectiveRequiresAgyOAuth(authMode string) bool {
	switch strings.ToLower(strings.TrimSpace(authMode)) {
	case "api_key":
		return false
	case "google_subscription":
		return true
	default: // "auto"
		return strings.TrimSpace(os.Getenv("GEMINI_API_KEY")) == ""
	}
}

func (s *Server) getAuthMode() string {
	s.authMu.RLock()
	defer s.authMu.RUnlock()
	return s.authMode
}

// interactiveAgyOAuthEnabled reports whether interactive Antigravity CLI OAuth
// sign-in is available (true in google_subscription mode, in auto mode without
// GEMINI_API_KEY, or when strict agy auth gating is explicitly enabled).
func (s *Server) interactiveAgyOAuthEnabled() bool {
	return s.requireAgyAuth.Load() || effectiveRequiresAgyOAuth(s.getAuthMode())
}

// SetRequireAgyAuth explicitly enables or disables enforcing active Antigravity
// CLI login before AI-powered activities can execute.
func (s *Server) SetRequireAgyAuth(require bool) {
	s.requireAgyAuth.Store(require)
}

// InitAgyAuth runs a live background probe against the container's `agy` CLI so
// the database and UI reflect the real login status immediately after startup.
// When API-key auth mode is active (interactive OAuth not required), it skips
// the OAuth probe so API-key deployments are not falsely marked disconnected.
func (s *Server) InitAgyAuth(ctx context.Context) {
	if s.agyAuth == nil || !s.interactiveAgyOAuthEnabled() {
		return
	}
	select {
	case <-s.shutdownCh:
		return
	default:
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		bgCtx, cancel := s.newBackgroundContext()
		defer cancel()
		if ctx != nil {
			go func() {
				select {
				case <-ctx.Done():
					cancel()
				case <-bgCtx.Done():
				}
			}()
		}
		st, _ := s.agyAuth.Check(bgCtx, true)
		slog.Info("agy_auth_startup_check", "state", st.State)
	}()
}

// SetAuth configures Google OAuth 2.0 / session handling and the active AGY auth mode.
func (s *Server) SetAuth(mgr *auth.Manager, authMode string) {
	if mgr != nil {
		s.authMgr = mgr
		s.allowDemoLogin = !mgr.Enabled()
	}
	if strings.TrimSpace(authMode) != "" {
		s.authMu.Lock()
		s.authMode = strings.TrimSpace(authMode)
		mode := s.authMode
		s.authMu.Unlock()
		s.requireAgyAuth.Store(s.runner != nil && s.runner.DisableFallback && effectiveRequiresAgyOAuth(mode))
	}
}

// SetAllowDemoLogin explicitly enables or disables POST /auth/demo.
func (s *Server) SetAllowDemoLogin(allow bool) {
	s.allowDemoLogin = allow
}

// SetKBOverrides configures a custom KB fetcher and optional source lookup
// (useful for offline tests and custom doc mirrors).
func (s *Server) SetKBOverrides(fetcher *kb.Fetcher, lookup func(string) (domain.KBSource, bool)) {
	if fetcher != nil {
		s.kbFetcher = fetcher
	}
	s.kbSourceLookup = lookup
}

func (s *Server) registerRoutes() {
	// Public health, authentication, and read-only certificate verification endpoints.
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /certificates/{code}", s.handlePublicCertificatePage)
	s.mux.HandleFunc("GET /login", s.guestOnly(s.handleLoginPage))
	s.mux.HandleFunc("GET /auth/google/login", s.handleGoogleLogin)
	s.mux.HandleFunc("GET /auth/google/callback", s.handleGoogleCallback)
	s.mux.HandleFunc("POST /auth/demo", s.handleDemoLogin)
	s.mux.HandleFunc("POST /auth/logout", s.handleLogout)

	// Guarded frontend page routes (HS256 JWT cookie or Bearer token required).
	s.mux.HandleFunc("GET /{$}", s.requireAuth(s.handleOnboarding))
	s.mux.HandleFunc("GET /kb", s.requireAuth(s.handleKnowledgeGroundPage))
	s.mux.HandleFunc("GET /settings/agy-auth", s.requireAuth(s.handleAgyAuthPage))
	s.mux.HandleFunc("GET /exams/{id}", s.requireAuth(s.handleExamPage))
	s.mux.HandleFunc("GET /exams/{id}/results", s.requireAuth(s.handleExamResultsPage))
	s.mux.HandleFunc("GET /dashboard/{path_id}", s.requireAuth(s.handleDashboard))
	s.mux.HandleFunc("GET /paths/{id}/chapters/{step_id}", s.requireAuth(s.handleChapterStudyPage))
	s.mux.HandleFunc("GET /paths/{id}/chapters/{step_id}/test", s.requireAuth(s.handleChapterTestPage))
	s.mux.HandleFunc("GET /paths/{id}/certificate", s.requireAuth(s.handlePathCertificate))

	// Guarded backend API routes (HS256 JWT cookie or Bearer token required).
	s.mux.HandleFunc("GET /api/auth/me", s.requireAuth(s.handleAuthMe))
	s.mux.HandleFunc("GET /api/tracks/status", s.requireAuth(s.handleTracksStatus))
	s.mux.HandleFunc("GET /api/agy-auth/status", s.requireAuth(s.handleAgyAuthStatus))
	s.mux.HandleFunc("POST /api/agy-auth/check", s.requireAuth(s.handleAgyAuthCheck))
	s.mux.HandleFunc("POST /api/agy-auth/start", s.requireAuth(s.handleAgyAuthStart))
	s.mux.HandleFunc("POST /api/agy-auth/code", s.requireAuth(s.handleAgyAuthCode))
	s.mux.HandleFunc("POST /api/agy-auth/settings", s.requireAuth(s.handleAgyAuthSettings))
	s.mux.HandleFunc("POST /api/exams/generate", s.requireAuth(s.handleGenerateExam))
	s.mux.HandleFunc("GET /api/exams/{id}", s.requireAuth(s.handleGetExamJSON))
	s.mux.HandleFunc("POST /api/exams/{id}/submit", s.requireAuth(s.handleSubmitExam))
	s.mux.HandleFunc("POST /api/exams/{id}/retake", s.requireAuth(s.handleRetakeExam))
	s.mux.HandleFunc("POST /api/exams/{id}/rerun", s.requireAuth(s.handleRerunExam))
	s.mux.HandleFunc("GET /api/exams/{id}/results", s.requireAuth(s.handleGetExamResultsJSON))
	s.mux.HandleFunc("POST /api/exams/{id}/plan", s.requireAuth(s.handleGeneratePlanFromExam))
	s.mux.HandleFunc("POST /api/paths/generate", s.requireAuth(s.handleGeneratePath))
	s.mux.HandleFunc("GET /api/jobs/{id}/stream", s.requireAuth(s.handleJobStream))
	s.mux.HandleFunc("POST /api/profiles/{profile_id}/gaps", s.requireAuth(s.handleAddGapSkill))
	s.mux.HandleFunc("DELETE /api/profiles/{profile_id}/gaps", s.requireAuth(s.handleRemoveGapSkill))
	s.mux.HandleFunc("POST /api/paths/{id}/steps/{step_id}/status", s.requireAuth(s.handleUpdateStepStatus))
	s.mux.HandleFunc("POST /api/paths/{id}/chapters/{step_id}/submit", s.requireAuth(s.handleSubmitChapterTest))
	s.mux.HandleFunc("POST /api/paths/{id}/final-exam", s.requireAuth(s.handleGenerateFinalExam))
	s.mux.HandleFunc("POST /api/paths/{id}/reorder", s.requireAuth(s.handleReorderSteps))
	s.mux.HandleFunc("POST /api/paths/{id}/steps/{step_id}/verify", s.requireAuth(s.handleVerifyStep))
	s.mux.HandleFunc("POST /api/paths/{id}/recalibrate", s.requireAuth(s.handleRecalibratePath))
	s.mux.HandleFunc("POST /api/paths/{id}/sync-gaps", s.requireAuth(s.handleSyncPathFromGaps))
	s.mux.HandleFunc("POST /api/paths/{id}/steps/{step_id}/friction", s.requireAuth(s.handleLogFriction))
	s.mux.HandleFunc("GET /api/kb/sources", s.requireAuth(s.handleKBSources))
	s.mux.HandleFunc("GET /api/kb/search", s.requireAuth(s.handleKBSearch))
	s.mux.HandleFunc("POST /api/kb/sync", s.requireAuth(s.handleKBSync))
}

type reqIDContextKey struct{}

// RequestIDFromContext returns the correlated request ID attached by ServeHTTP.
func RequestIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(reqIDContextKey{}).(string); ok {
		return v
	}
	return ""
}

type statusRecorder struct {
	stdhttp.ResponseWriter
	status int
	bytes  int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Write(p []byte) (int, error) {
	if sr.status == 0 {
		sr.status = stdhttp.StatusOK
	}
	n, err := sr.ResponseWriter.Write(p)
	sr.bytes += n
	return n, err
}

func (sr *statusRecorder) Flush() {
	if f, ok := sr.ResponseWriter.(stdhttp.Flusher); ok {
		f.Flush()
	}
}

func (sr *statusRecorder) Unwrap() stdhttp.ResponseWriter {
	return sr.ResponseWriter
}

// ServeHTTP dispatches incoming HTTP requests to the stdlib ServeMux with
// X-Request-ID correlation and structured access logging.
func (s *Server) ServeHTTP(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	start := time.Now()
	reqID := strings.TrimSpace(r.Header.Get("X-Request-ID"))
	if reqID == "" {
		reqID = newID("req")
	}
	w.Header().Set("X-Request-ID", reqID)
	ctx := context.WithValue(r.Context(), reqIDContextKey{}, reqID)
	if r.URL.Path != "/healthz" && r.URL.Path != "/api/tracks/status" {
		ctx = ui.WithAgyAuthState(ctx, s.requireAgyAuth.Load(), s.isAgyAuthConnected(ctx))
	}
	r = r.WithContext(ctx)

	rec := &statusRecorder{ResponseWriter: w, status: stdhttp.StatusOK}
	s.mux.ServeHTTP(rec, r)

	if r.URL.Path == "/api/tracks/status" && rec.status < 400 {
		return
	}

	level := slog.LevelInfo
	if r.URL.Path == "/healthz" && rec.status < 400 {
		level = slog.LevelDebug
	} else if rec.status >= 500 {
		level = slog.LevelError
	} else if rec.status >= 400 {
		level = slog.LevelWarn
	}

	slog.Log(ctx, level, "http_request",
		"req_id", reqID,
		"method", r.Method,
		"path", r.URL.Path,
		"status", rec.status,
		"bytes", rec.bytes,
		"duration_ms", time.Since(start).Milliseconds(),
		"remote_addr", r.RemoteAddr,
	)
}

// Shutdown cancels in-flight background generation jobs and waits for them to
// finish or until ctx expires.
func (s *Server) Shutdown(ctx context.Context) error {
	s.closeOnce.Do(func() {
		if s.agyAuth != nil {
			s.agyAuth.Close()
		}
		close(s.shutdownCh)
	})

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("shutdown background jobs: %w", ctx.Err())
	}
}

func (s *Server) newBackgroundContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-s.shutdownCh:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

func (s *Server) registerJob(jobID, userID, profileID, pathID string) *jobMeta {
	meta := &jobMeta{
		kind:      "path",
		userID:    userID,
		profileID: profileID,
		pathID:    pathID,
		doneCh:    make(chan struct{}),
	}
	s.jobsMu.Lock()
	s.jobs[jobID] = meta
	s.jobsMu.Unlock()
	return meta
}

func (s *Server) registerExamJob(jobID, userID, profileID, examID string) *jobMeta {
	meta := &jobMeta{
		kind:      "exam",
		userID:    userID,
		profileID: profileID,
		examID:    examID,
		doneCh:    make(chan struct{}),
	}
	s.jobsMu.Lock()
	s.jobs[jobID] = meta
	s.jobsMu.Unlock()
	return meta
}

func (s *Server) getJob(jobID string) (jobMeta, bool) {
	s.jobsMu.RLock()
	defer s.jobsMu.RUnlock()
	meta, ok := s.jobs[jobID]
	if !ok {
		return jobMeta{}, false
	}
	return *meta, true
}

func (s *Server) completeJob(jobID string, fallback, failed bool, failMsg string) {
	s.jobsMu.Lock()
	meta, ok := s.jobs[jobID]
	if ok && !meta.done {
		meta.done = true
		meta.fallback = fallback
		meta.failed = failed
		meta.failMsg = failMsg
		close(meta.doneCh)
	}
	s.jobsMu.Unlock()

	if s.broker != nil {
		s.broker.CloseJob(jobID)
	}

	time.AfterFunc(jobMetaTTL, func() {
		s.jobsMu.Lock()
		delete(s.jobs, jobID)
		s.jobsMu.Unlock()
	})
}

func (s *Server) acquireJobSlot() bool {
	select {
	case s.jobSem <- struct{}{}:
		return true
	default:
		return false
	}
}

func (s *Server) releaseJobSlot() {
	select {
	case <-s.jobSem:
	default:
	}
}

func (s *Server) acquireKBSync(sourceID string) bool {
	s.kbSyncMu.Lock()
	defer s.kbSyncMu.Unlock()
	if s.kbSyncActive[sourceID] {
		return false
	}
	s.kbSyncActive[sourceID] = true
	return true
}

func (s *Server) releaseKBSync(sourceID string) {
	s.kbSyncMu.Lock()
	delete(s.kbSyncActive, sourceID)
	s.kbSyncMu.Unlock()
}

func randomSecretHex() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("ephemeral-%d", time.Now().UTC().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func newID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UTC().UnixNano())
	}
	return fmt.Sprintf("%s-%s", prefix, hex.EncodeToString(b[:]))
}
