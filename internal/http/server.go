package http

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	stdhttp "net/http"
	"strings"
	"sync"
	"time"

	"athena/internal/agent"
	"athena/internal/domain"
	"athena/internal/repo"
)

type jobMeta struct {
	profileID string
	pathID    string
	done      bool
	fallback  bool
	doneCh    chan struct{}
}

// Server serves Athena's HTMX + templ web UI, REST/HTMX endpoints, and SSE streams.
type Server struct {
	repo   *repo.Repo
	graph  *domain.SkillGraph
	runner *agent.Runner
	broker *agent.Broker
	agyBin string
	mux    *stdhttp.ServeMux

	jobsMu sync.RWMutex
	jobs   map[string]*jobMeta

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
		repo:       r,
		graph:      graph,
		runner:     runner,
		broker:     broker,
		agyBin:     agyBin,
		mux:        stdhttp.NewServeMux(),
		jobs:       make(map[string]*jobMeta),
		shutdownCh: make(chan struct{}),
	}
	s.registerRoutes()
	return s
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /{$}", s.handleOnboarding)
	s.mux.HandleFunc("POST /api/paths/generate", s.handleGeneratePath)
	s.mux.HandleFunc("GET /api/jobs/{id}/stream", s.handleJobStream)
	s.mux.HandleFunc("GET /dashboard/{path_id}", s.handleDashboard)
	s.mux.HandleFunc("POST /api/profiles/{profile_id}/gaps", s.handleAddGapSkill)
	s.mux.HandleFunc("DELETE /api/profiles/{profile_id}/gaps", s.handleRemoveGapSkill)
	s.mux.HandleFunc("POST /api/paths/{id}/steps/{step_id}/status", s.handleUpdateStepStatus)
	s.mux.HandleFunc("POST /api/paths/{id}/reorder", s.handleReorderSteps)
	s.mux.HandleFunc("POST /api/paths/{id}/steps/{step_id}/verify", s.handleVerifyStep)
	s.mux.HandleFunc("POST /api/paths/{id}/recalibrate", s.handleRecalibratePath)
	s.mux.HandleFunc("POST /api/paths/{id}/steps/{step_id}/friction", s.handleLogFriction)
}

// ServeHTTP dispatches incoming HTTP requests to the stdlib ServeMux.
func (s *Server) ServeHTTP(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	s.mux.ServeHTTP(w, r)
}

// Shutdown cancels in-flight background generation jobs and waits for them to
// finish or until ctx expires.
func (s *Server) Shutdown(ctx context.Context) error {
	s.closeOnce.Do(func() {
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

func (s *Server) registerJob(jobID, profileID, pathID string) *jobMeta {
	meta := &jobMeta{
		profileID: profileID,
		pathID:    pathID,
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

func (s *Server) completeJob(jobID string, fallback bool) {
	s.jobsMu.Lock()
	meta, ok := s.jobs[jobID]
	if ok && !meta.done {
		meta.done = true
		meta.fallback = fallback
		close(meta.doneCh)
	}
	s.jobsMu.Unlock()
}

func newID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UTC().UnixNano())
	}
	return fmt.Sprintf("%s-%s", prefix, hex.EncodeToString(b[:]))
}
