package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"athena/internal/domain"
)

const (
	defaultAgyBin     = "agy"
	defaultAgyTimeout = 2 * time.Minute
	scannerMaxBytes   = 1024 * 1024
)

// Runner executes agy subprocesses inside isolated workspaces, streams output
// lines into the SSE Broker, repairs invalid JSON artifacts once, and falls back
// deterministically on any failure or timeout.
type Runner struct {
	WorkspaceRoot    string
	RuntimeSkillsDir string
	AgyBin           string
	Timeout          time.Duration
	Broker           *Broker
	KeepWorkspace    bool
}

// NewRunner creates a concrete Runner with safe defaults.
func NewRunner(workspaceRoot, runtimeSkillsDir, agyBin string, timeout time.Duration, broker *Broker) *Runner {
	if strings.TrimSpace(agyBin) == "" {
		agyBin = defaultAgyBin
	}
	if timeout <= 0 {
		timeout = defaultAgyTimeout
	}
	return &Runner{
		WorkspaceRoot:    workspaceRoot,
		RuntimeSkillsDir: runtimeSkillsDir,
		AgyBin:           agyBin,
		Timeout:          timeout,
		Broker:           broker,
	}
}

// GeneratePath runs the agy learning-path workflow inside an isolated workspace.
// If agy fails, times out, or still produces invalid JSON after 1 repair retry,
// it returns a deterministic fallback GapAnalysis and LearningPath with
// usedFallback=true and publishes EventError + EventArtifact + EventDone so the
// UI never hangs or crashes.
func (r *Runner) GeneratePath(
	ctx context.Context,
	userID, jobID string,
	profile domain.SkillProfile,
	graph *domain.SkillGraph,
) (domain.GapAnalysis, domain.LearningPath, bool, error) {
	runCtx := ctx
	var cancel context.CancelFunc
	if r.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, r.Timeout)
		defer cancel()
	}

	ws, err := NewWorkspace(r.WorkspaceRoot, userID, jobID, r.RuntimeSkillsDir)
	if err != nil {
		return r.fallback(jobID, profile, graph, fmt.Errorf("create workspace: %w", err))
	}
	if !r.KeepWorkspace {
		defer func() {
			_ = ws.Cleanup()
		}()
	}

	if err := ws.WriteInputJSON("profile.json", profile); err != nil {
		return r.fallback(jobID, profile, graph, fmt.Errorf("write profile input: %w", err))
	}
	if graph != nil {
		if err := ws.WriteInputJSON("skills.json", graph.All()); err != nil {
			return r.fallback(jobID, profile, graph, fmt.Errorf("write skills graph input: %w", err))
		}
	}

	watchCtx, stopWatch := context.WithCancel(runCtx)
	var watchErrMu sync.Mutex
	watchErrors := make(map[string]error)
	watcher := NewOutputWatcher(ws.OutputDir, jobID, r.Broker, func(filename string, err error) {
		watchErrMu.Lock()
		watchErrors[filename] = err
		watchErrMu.Unlock()
	})

	watchDone, err := watcher.Start(watchCtx)
	if err != nil {
		stopWatch()
		return r.fallback(jobID, profile, graph, fmt.Errorf("start output watcher: %w", err))
	}
	defer func() {
		stopWatch()
		<-watchDone
	}()

	initialPrompt := buildGeneratePrompt(profile)
	if err := r.execAgy(runCtx, ws.Dir, jobID, initialPrompt); err != nil {
		return r.fallback(jobID, profile, graph, fmt.Errorf("agy execution failed: %w", err))
	}

	gaps, gapsRaw, gapsErr := loadAndValidateGaps(ws.OutputPath(ArtifactGaps))
	if gapsErr != nil {
		repairPrompt := fmt.Sprintf("Fix the JSON schema validation error in @output/%s: %v", ArtifactGaps, gapsErr)
		if err := r.execAgy(runCtx, ws.Dir, jobID, repairPrompt); err != nil {
			return r.fallback(jobID, profile, graph, fmt.Errorf("repair %s failed: %w", ArtifactGaps, err))
		}
		gaps, gapsRaw, gapsErr = loadAndValidateGaps(ws.OutputPath(ArtifactGaps))
		if gapsErr != nil {
			return r.fallback(jobID, profile, graph, fmt.Errorf("%s invalid after repair: %w", ArtifactGaps, gapsErr))
		}
	}

	lp, lpRaw, lpErr := loadAndValidateLearningPath(ws.OutputPath(ArtifactLearningPath))
	if lpErr != nil {
		repairPrompt := fmt.Sprintf("Fix the JSON schema validation error in @output/%s: %v", ArtifactLearningPath, lpErr)
		if err := r.execAgy(runCtx, ws.Dir, jobID, repairPrompt); err != nil {
			return r.fallback(jobID, profile, graph, fmt.Errorf("repair %s failed: %w", ArtifactLearningPath, err))
		}
		lp, lpRaw, lpErr = loadAndValidateLearningPath(ws.OutputPath(ArtifactLearningPath))
		if lpErr != nil {
			return r.fallback(jobID, profile, graph, fmt.Errorf("%s invalid after repair: %w", ArtifactLearningPath, lpErr))
		}
	}

	gaps.RecalculateCounts()
	if strings.TrimSpace(lp.ID) == "" {
		lp.ID = jobID
	}
	if strings.TrimSpace(lp.ProfileID) == "" {
		lp.ProfileID = profile.ID
	}
	lp.RecalculateTotalMins()

	// Ensure both valid artifacts are published even if the subprocess exited
	// faster than the fsnotify debounce window.
	watcher.PublishValidated(ArtifactGaps, gapsRaw)
	watcher.PublishValidated(ArtifactLearningPath, lpRaw)

	r.publish(domain.AgentEvent{
		JobID:   jobID,
		Type:    domain.EventDone,
		Payload: "completed",
	})

	return gaps, lp, false, nil
}

// fallback publishes EventError, deterministic fallback EventArtifacts, and
// EventDone, then returns the fallback results.
func (r *Runner) fallback(
	jobID string,
	profile domain.SkillProfile,
	graph *domain.SkillGraph,
	cause error,
) (domain.GapAnalysis, domain.LearningPath, bool, error) {
	r.publish(domain.AgentEvent{
		JobID:   jobID,
		Type:    domain.EventError,
		Payload: cause.Error(),
	})

	if graph == nil {
		graph = domain.NewSkillGraph(nil)
	}
	gaps := graph.DeterministicGapFallback(profile.CurrentStack, profile.TargetGoal)
	lp := buildDeterministicFallbackPath(jobID, profile, gaps)

	if rawGaps, err := json.Marshal(gaps); err == nil {
		r.publish(domain.AgentEvent{
			JobID:        jobID,
			Type:         domain.EventArtifact,
			ArtifactName: ArtifactGaps,
			Payload:      string(rawGaps),
		})
	}
	if rawLP, err := json.Marshal(lp); err == nil {
		r.publish(domain.AgentEvent{
			JobID:        jobID,
			Type:         domain.EventArtifact,
			ArtifactName: ArtifactLearningPath,
			Payload:      string(rawLP),
		})
	}

	r.publish(domain.AgentEvent{
		JobID:   jobID,
		Type:    domain.EventDone,
		Payload: "fallback",
	})

	return gaps, lp, true, nil
}

func (r *Runner) execAgy(ctx context.Context, dir, jobID, prompt string) error {
	cmd := exec.CommandContext(ctx, r.AgyBin, "-p", prompt)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 500 * time.Millisecond

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %q: %w", r.AgyBin, err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go r.streamLines(&wg, stdout, jobID)
	go r.streamLines(&wg, stderr, jobID)

	wg.Wait()
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("command context done: %w", ctx.Err())
		}
		return fmt.Errorf("agy exited with error: %w", err)
	}
	return nil
}

func (r *Runner) streamLines(wg *sync.WaitGroup, rc io.Reader, jobID string) {
	defer wg.Done()
	scanner := bufio.NewScanner(rc)
	scanner.Buffer(make([]byte, 0, 64*1024), scannerMaxBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		r.publish(domain.AgentEvent{
			JobID:   jobID,
			Type:    domain.EventThought,
			Payload: line,
		})
	}
}

func (r *Runner) publish(ev domain.AgentEvent) {
	if r.Broker == nil {
		return
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	r.Broker.Publish(ev)
}

func buildGeneratePrompt(profile domain.SkillProfile) string {
	return fmt.Sprintf(
		"Read @input/profile.json and @input/skills.json, follow all skills in @skills/, "+
			"and write raw valid JSON to output/%s (GapAnalysis) and output/%s (LearningPath) "+
			"for target goal: %s",
		ArtifactGaps,
		ArtifactLearningPath,
		strings.TrimSpace(profile.TargetGoal),
	)
}

func loadAndValidateGaps(path string) (domain.GapAnalysis, []byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return domain.GapAnalysis{}, nil, fmt.Errorf("read %s: %w", ArtifactGaps, err)
	}
	var ga domain.GapAnalysis
	if err := json.Unmarshal(raw, &ga); err != nil {
		return domain.GapAnalysis{}, nil, fmt.Errorf("decode %s: %w", ArtifactGaps, err)
	}
	if err := ga.Validate(); err != nil {
		return domain.GapAnalysis{}, nil, fmt.Errorf("validate %s: %w", ArtifactGaps, err)
	}
	return ga, raw, nil
}

func loadAndValidateLearningPath(path string) (domain.LearningPath, []byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return domain.LearningPath{}, nil, fmt.Errorf("read %s: %w", ArtifactLearningPath, err)
	}
	var lp domain.LearningPath
	if err := json.Unmarshal(raw, &lp); err != nil {
		return domain.LearningPath{}, nil, fmt.Errorf("decode %s: %w", ArtifactLearningPath, err)
	}
	if err := lp.Validate(); err != nil {
		return domain.LearningPath{}, nil, fmt.Errorf("validate %s: %w", ArtifactLearningPath, err)
	}
	return lp, raw, nil
}

func buildDeterministicFallbackPath(jobID string, profile domain.SkillProfile, gaps domain.GapAnalysis) domain.LearningPath {
	knownStack := strings.Join(profile.CurrentStack, ", ")
	if knownStack == "" {
		knownStack = "your current stack"
	}
	targetGoal := strings.TrimSpace(profile.TargetGoal)
	if targetGoal == "" {
		targetGoal = "Target Stack Proof-of-Concept"
	}

	steps := make([]domain.LearningStep, 0, len(gaps.Items)+1)
	order := 1
	var prevID string

	for _, item := range gaps.Items {
		if item.Status == domain.ConceptStatusSkip {
			continue
		}
		stepID := fmt.Sprintf("step-%d", order)
		stepType := domain.StepTypeKata
		mappedFrom := item.MappedFrom
		if mappedFrom == "" {
			mappedFrom = knownStack
		}
		if item.Status == domain.ConceptStatusDiff {
			stepType = domain.StepTypeDiff
		}
		dur := item.EstimatedMins
		if dur < 10 {
			dur = 15
		}
		if dur > 25 {
			dur = 25
		}

		prereqs := []string{}
		if prevID != "" {
			prereqs = []string{prevID}
		}

		steps = append(steps, domain.LearningStep{
			ID:            stepID,
			Order:         order,
			Title:         fmt.Sprintf("Bridge %s", item.Concept),
			DurationMins:  dur,
			Type:          stepType,
			Prerequisites: prereqs,
			MentalModelNote: fmt.Sprintf(
				"In %s, you rely on familiar patterns. In %s, focus on %s because %s",
				mappedFrom,
				targetGoal,
				item.Concept,
				item.Reason,
			),
			KataPrompt: fmt.Sprintf(
				"Write a minimal <=15-line working example exercising %s for %s and verify its output.",
				item.Concept,
				targetGoal,
			),
			FeynmanQuestion: fmt.Sprintf(
				"In two sentences, explain how %s differs from %s and when you would reach for it.",
				item.Concept,
				mappedFrom,
			),
			Status: domain.StepPending,
		})
		prevID = stepID
		order++
	}

	capstonePrereqs := []string{}
	if prevID != "" {
		capstonePrereqs = []string{prevID}
	}
	steps = append(steps, domain.LearningStep{
		ID:            fmt.Sprintf("step-%d", order),
		Order:         order,
		Title:         fmt.Sprintf("Capstone: %s", targetGoal),
		DurationMins:  20,
		Type:          domain.StepTypeCapstone,
		Prerequisites: capstonePrereqs,
		MentalModelNote: fmt.Sprintf(
			"In %s, you assemble components idiomatically. In %s, combine the bridged concepts into one end-to-end vertical slice.",
			knownStack,
			targetGoal,
		),
		KataPrompt: fmt.Sprintf(
			"Combine the previous steps into a minimal runnable vertical slice for %s and confirm it passes a smoke test.",
			targetGoal,
		),
		FeynmanQuestion: fmt.Sprintf(
			"In two sentences, explain the biggest architectural trade-off you encountered building %s.",
			targetGoal,
		),
		Status: domain.StepPending,
	})

	lp := domain.LearningPath{
		ID:              jobID,
		ProfileID:       profile.ID,
		CapstoneProject: fmt.Sprintf("Minimal vertical slice: %s", targetGoal),
		Steps:           steps,
	}
	lp.RecalculateTotalMins()
	return lp
}
