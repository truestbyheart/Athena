package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"athena/internal/domain"
)

const (
	ArtifactGaps         = "01_gaps.json"
	ArtifactLearningPath = "02_learning_path.json"

	defaultWatchDebounce = 100 * time.Millisecond
)

// RepairFunc is invoked when a watched artifact fails JSON decoding or domain validation.
type RepairFunc func(filename string, err error)

// OutputWatcher watches a workspace output directory for structured JSON artifacts,
// debouncing rapid writes, validating against domain structs, and publishing valid
// artifacts via Broker.
type OutputWatcher struct {
	outputDir string
	jobID     string
	broker    *Broker
	onError   RepairFunc
	debounce  time.Duration

	mu          sync.Mutex
	lastEmitted map[string]string
}

// NewOutputWatcher creates an OutputWatcher for outputDir.
func NewOutputWatcher(outputDir, jobID string, broker *Broker, onError RepairFunc) *OutputWatcher {
	return &OutputWatcher{
		outputDir:   outputDir,
		jobID:       jobID,
		broker:      broker,
		onError:     onError,
		debounce:    defaultWatchDebounce,
		lastEmitted: make(map[string]string),
	}
}

// Start begins watching outputDir synchronously (so no events after Start returns
// are missed) and processes events in a background goroutine until ctx is cancelled.
// The returned channel closes once the watcher and goroutine have completely exited.
func (w *OutputWatcher) Start(ctx context.Context) (<-chan struct{}, error) {
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("create fsnotify watcher: %w", err)
	}
	if err := fsw.Add(w.outputDir); err != nil {
		_ = fsw.Close()
		return nil, fmt.Errorf("watch output dir %q: %w", w.outputDir, err)
	}

	done := make(chan struct{})
	go w.loop(ctx, fsw, done)
	return done, nil
}

// HasEmitted reports whether filename has already been published as a valid artifact.
func (w *OutputWatcher) HasEmitted(filename string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.lastEmitted[filename]
	return ok
}

// PublishValidated emits an EventArtifact if this exact payload has not already been
// emitted for filename.
func (w *OutputWatcher) PublishValidated(filename string, payload []byte) {
	raw := string(payload)
	w.mu.Lock()
	if prev, ok := w.lastEmitted[filename]; ok && prev == raw {
		w.mu.Unlock()
		return
	}
	w.lastEmitted[filename] = raw
	w.mu.Unlock()

	if w.broker != nil {
		w.broker.Publish(domain.AgentEvent{
			JobID:        w.jobID,
			Type:         domain.EventArtifact,
			ArtifactName: filename,
			Payload:      raw,
			Timestamp:    time.Now().UTC(),
		})
	}
}

func (w *OutputWatcher) loop(ctx context.Context, fsw *fsnotify.Watcher, done chan struct{}) {
	defer close(done)
	defer func() {
		_ = fsw.Close()
	}()

	readyCh := make(chan string, 16)
	timers := make(map[string]*time.Timer)

	stopTimers := func() {
		for name, t := range timers {
			t.Stop()
			delete(timers, name)
		}
	}
	defer stopTimers()

	for {
		select {
		case <-ctx.Done():
			return

		case ev, ok := <-fsw.Events:
			if !ok {
				return
			}
			if ev.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) == 0 {
				continue
			}
			base := filepath.Base(ev.Name)
			if !isWatchedArtifact(base) {
				continue
			}
			if t, exists := timers[base]; exists {
				t.Stop()
			}
			name := base
			timers[name] = time.AfterFunc(w.debounce, func() {
				select {
				case readyCh <- name:
				case <-ctx.Done():
				}
			})

		case _, ok := <-fsw.Errors:
			if !ok {
				return
			}

		case filename := <-readyCh:
			w.handleArtifact(filename)
		}
	}
}

func (w *OutputWatcher) handleArtifact(filename string) {
	fullPath := filepath.Join(w.outputDir, filename)
	raw, err := os.ReadFile(fullPath)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		if w.onError != nil {
			w.onError(filename, fmt.Errorf("read %s: %w", filename, err))
		}
		return
	}

	if err := validateArtifactBytes(filename, raw); err != nil {
		slog.Warn("agy_artifact_invalid", "job_id", w.jobID, "artifact", filename, "bytes", len(raw), "err", err)
		if w.onError != nil {
			w.onError(filename, err)
		}
		return
	}

	slog.Info("agy_artifact_validated", "job_id", w.jobID, "artifact", filename, "bytes", len(raw))
	w.PublishValidated(filename, raw)
}

func isWatchedArtifact(name string) bool {
	return name == ArtifactGaps || name == ArtifactLearningPath
}

func validateArtifactBytes(filename string, raw []byte) error {
	switch filename {
	case ArtifactGaps:
		var ga domain.GapAnalysis
		if err := json.Unmarshal(raw, &ga); err != nil {
			return fmt.Errorf("decode %s: %w", filename, err)
		}
		if err := ga.Validate(); err != nil {
			return fmt.Errorf("validate %s: %w", filename, err)
		}
		return nil
	case ArtifactLearningPath:
		var lp domain.LearningPath
		if err := json.Unmarshal(raw, &lp); err != nil {
			return fmt.Errorf("decode %s: %w", filename, err)
		}
		if err := lp.ValidatePrerequisiteOrder(); err != nil {
			return fmt.Errorf("validate %s: %w", filename, err)
		}
		return nil
	default:
		return fmt.Errorf("unknown artifact %q", filename)
	}
}
