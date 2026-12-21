package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"athena/internal/domain"
)

func testSkillGraph() *domain.SkillGraph {
	rootBackend := 1
	return domain.NewSkillGraph([]domain.SkillNode{
		{ID: 1, Name: "Backend", ParentID: nil},
		{ID: 2, Name: "Python", ParentID: &rootBackend},
		{ID: 3, Name: "Go", ParentID: &rootBackend},
		{ID: 4, Name: "Concurrency", ParentID: &rootBackend},
		{ID: 5, Name: "SQLite", ParentID: &rootBackend},
	})
}

func testProfile() domain.SkillProfile {
	return domain.SkillProfile{
		ID:           "prof-1",
		CurrentStack: []string{"Python"},
		Experience:   "5 years backend engineering",
		TargetGoal:   "Build a Go HTTP service with Concurrency and SQLite",
	}
}

func writeMockScript(t *testing.T, scriptBody string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "mock-agy")
	content := "#!/usr/bin/env bash\nset -euo pipefail\n" + scriptBody + "\n"
	if err := os.WriteFile(bin, []byte(content), 0o755); err != nil {
		t.Fatalf("write mock script: %v", err)
	}
	return bin
}

func drainEvents(ch <-chan domain.AgentEvent) []domain.AgentEvent {
	var events []domain.AgentEvent
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return events
			}
			events = append(events, ev)
		default:
			return events
		}
	}
}

func TestWorkspaceProvisionAndCleanup(t *testing.T) {
	root := t.TempDir()
	skillsSrc := filepath.Join(t.TempDir(), "runtime-skills")
	if err := os.MkdirAll(filepath.Join(skillsSrc, "anti-fluff-curator"), 0o755); err != nil {
		t.Fatalf("mkdir skillsSrc: %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillsSrc, "anti-fluff-curator", "SKILL.md"), []byte("# skill\n"), 0o644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}

	ws, err := NewWorkspace(root, "user-42", "sess-99", skillsSrc)
	if err != nil {
		t.Fatalf("NewWorkspace() error: %v", err)
	}

	// Verify locked settings.json
	settingsPath := filepath.Join(ws.Dir, ".gemini", "antigravity-cli", "settings.json")
	rawSettings, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(rawSettings, &parsed); err != nil {
		t.Fatalf("decode settings.json: %v", err)
	}
	if parsed["enableTerminalSandbox"] != true || parsed["allowNonWorkspaceAccess"] != false || parsed["toolPermission"] != "proceed-in-sandbox" {
		t.Fatalf("unexpected locked settings.json: %s", string(rawSettings))
	}

	// Verify copied runtime skill
	copiedSkill := filepath.Join(ws.SkillsDir, "anti-fluff-curator", "SKILL.md")
	if _, err := os.Stat(copiedSkill); err != nil {
		t.Fatalf("expected copied skill at %s: %v", copiedSkill, err)
	}

	// Verify WriteInputJSON and path traversal protection
	if err := ws.WriteInputJSON("profile.json", testProfile()); err != nil {
		t.Fatalf("WriteInputJSON() error: %v", err)
	}
	if err := ws.WriteInputJSON("../escape.json", map[string]string{"bad": "path"}); err == nil {
		t.Fatal("expected error for path traversal in WriteInputJSON")
	}

	if err := ws.Cleanup(); err != nil {
		t.Fatalf("Cleanup() error: %v", err)
	}
	if _, err := os.Stat(ws.Dir); !os.IsNotExist(err) {
		t.Fatalf("expected workspace dir to be removed, stat err=%v", err)
	}
}

func TestBrokerConcurrentPubSubAndSlowClient(t *testing.T) {
	b := NewBroker()
	fastCh, unsubFast := b.Subscribe("job-1")
	slowCh, unsubSlow := b.Subscribe("job-1")
	defer unsubSlow()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			b.Publish(domain.AgentEvent{
				JobID:   "job-1",
				Type:    domain.EventThought,
				Payload: "line",
			})
		}
	}()

	// Fast client drains concurrently; slow client never reads (must not block).
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range fastCh {
		}
	}()

	time.Sleep(15 * time.Millisecond)
	unsubFast()
	unsubFast() // idempotent
	b.CloseJob("job-1")
	wg.Wait()

	// slowCh must be closed by CloseJob.
	for range slowCh {
	}
}

func TestOutputWatcherDebounceAndErrorCallback(t *testing.T) {
	dir := t.TempDir()
	broker := NewBroker()
	ch, unsub := broker.Subscribe("watch-job")
	defer unsub()

	errCh := make(chan string, 4)
	watcher := NewOutputWatcher(dir, "watch-job", broker, func(filename string, err error) {
		errCh <- filename
	})

	ctx, cancel := context.WithCancel(context.Background())
	done, err := watcher.Start(ctx)
	if err != nil {
		t.Fatalf("watcher.Start() error: %v", err)
	}

	// Write malformed JSON first -> should trigger onError callback after debounce.
	gapsPath := filepath.Join(dir, ArtifactGaps)
	if err := os.WriteFile(gapsPath, []byte(`{"broken":`), 0o644); err != nil {
		t.Fatalf("write malformed gaps: %v", err)
	}

	select {
	case fname := <-errCh:
		if fname != ArtifactGaps {
			t.Fatalf("onError filename = %q, want %q", fname, ArtifactGaps)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for watcher onError callback")
	}

	// Overwrite with valid JSON -> should emit EventArtifact.
	validGaps := `{"skipped_count":0,"diff_count":1,"learn_count":0,"items":[{"concept":"Go","status":"diff","mapped_from":"Python","reason":"Compiled vs interpreted","estimated_mins":15}]}`
	if err := os.WriteFile(gapsPath, []byte(validGaps), 0o644); err != nil {
		t.Fatalf("write valid gaps: %v", err)
	}

	select {
	case ev := <-ch:
		if ev.Type != domain.EventArtifact || ev.ArtifactName != ArtifactGaps {
			t.Fatalf("unexpected watcher event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for EventArtifact from watcher")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not exit cleanly after context cancel")
	}
}

func TestRunnerGeneratePathHappyPath(t *testing.T) {
	mockBin := writeMockScript(t, `
echo "Analyzing skill profile..."
echo "Writing gap analysis to stderr..." >&2
cat <<'EOF' > output/01_gaps.json
{
  "skipped_count": 1,
  "diff_count": 1,
  "learn_count": 1,
  "items": [
    {"concept": "Python", "status": "skip", "mapped_from": "Python", "reason": "Already fluent", "estimated_mins": 0},
    {"concept": "Go", "status": "diff", "mapped_from": "Python", "reason": "Static typing and interfaces", "estimated_mins": 15},
    {"concept": "Concurrency", "status": "learn", "reason": "Goroutines and channels", "estimated_mins": 20}
  ]
}
EOF
cat <<'EOF' > output/02_learning_path.json
{
  "id": "job-happy",
  "capstone_project": "Concurrent Go HTTP fetcher",
  "total_mins": 35,
  "steps": [
    {
      "id": "step-1",
      "order": 1,
      "title": "Go interfaces vs Python duck typing",
      "duration_mins": 15,
      "type": "diff",
      "prerequisites": [],
      "mental_model_note": "In Python, duck typing is checked at runtime. In Go, structural interfaces are verified at compile time.",
      "kata_prompt": "Implement io.Reader in 10 lines of Go.",
      "feynman_question": "Why does Go omit an explicit implements keyword?",
      "status": "pending"
    },
    {
      "id": "step-2",
      "order": 2,
      "title": "Go Concurrency: Goroutines and context cancellation",
      "duration_mins": 20,
      "type": "kata",
      "prerequisites": ["step-1"],
      "mental_model_note": "In Python asyncio, tasks yield cooperatively. In Go, goroutines are multiplexed by the runtime scheduler.",
      "kata_prompt": "Fan out 3 workers with context.WithCancel and collect results via a channel.",
      "feynman_question": "How do you prevent a goroutine leak when a receiver exits early?",
      "status": "pending"
    }
  ]
}
EOF
echo "Finished generating path."
`)

	broker := NewBroker()
	ch, unsub := broker.Subscribe("job-happy")
	defer unsub()

	runner := NewRunner(t.TempDir(), "", mockBin, 10*time.Second, broker)
	gaps, lp, usedFallback, err := runner.GeneratePath(context.Background(), "user-1", "job-happy", testProfile(), testSkillGraph())
	if err != nil {
		t.Fatalf("GeneratePath() error: %v", err)
	}
	if usedFallback {
		t.Fatal("expected usedFallback == false on happy path")
	}
	if err := gaps.Validate(); err != nil {
		t.Fatalf("gaps.Validate() error: %v", err)
	}
	if err := lp.Validate(); err != nil {
		t.Fatalf("lp.Validate() error: %v", err)
	}
	if lp.TotalMins != 35 {
		t.Errorf("lp.TotalMins = %d, want 35", lp.TotalMins)
	}

	events := drainEvents(ch)
	var gotThought, gotGapsArt, gotPathArt, gotDone bool
	for _, ev := range events {
		switch ev.Type {
		case domain.EventThought:
			gotThought = true
		case domain.EventArtifact:
			if ev.ArtifactName == ArtifactGaps {
				gotGapsArt = true
			}
			if ev.ArtifactName == ArtifactLearningPath {
				gotPathArt = true
			}
		case domain.EventDone:
			gotDone = true
		}
	}
	if !gotThought || !gotGapsArt || !gotPathArt || !gotDone {
		t.Fatalf("missing expected events: thought=%v gaps=%v path=%v done=%v (events=%+v)",
			gotThought, gotGapsArt, gotPathArt, gotDone, events)
	}
}

func TestRunnerGeneratePathRepairRetrySucceeds(t *testing.T) {
	mockBin := writeMockScript(t, `
PROMPT="$2"
if [[ "$PROMPT" == Fix\ the\ JSON\ schema\ validation\ error* ]]; then
  echo "Repairing 01_gaps.json..."
  cat <<'EOF' > output/01_gaps.json
{
  "skipped_count": 0,
  "diff_count": 1,
  "learn_count": 0,
  "items": [
    {"concept": "Go", "status": "diff", "mapped_from": "Python", "reason": "Compiled concurrency", "estimated_mins": 15}
  ]
}
EOF
  exit 0
fi

echo "First pass writing malformed 01_gaps.json..."
echo '{ malformed json' > output/01_gaps.json
cat <<'EOF' > output/02_learning_path.json
{
  "id": "job-repair",
  "capstone_project": "Go CLI tool",
  "total_mins": 15,
  "steps": [
    {
      "id": "step-1",
      "order": 1,
      "title": "Go error wrapping",
      "duration_mins": 15,
      "type": "diff",
      "prerequisites": [],
      "mental_model_note": "In Python you raise exceptions. In Go you return error values wrapped with %w.",
      "kata_prompt": "Return and unwrap a custom error with errors.Is.",
      "feynman_question": "Why does Go prefer explicit error returns over exceptions?",
      "status": "pending"
    }
  ]
}
EOF
`)

	broker := NewBroker()
	ch, unsub := broker.Subscribe("job-repair")
	defer unsub()

	runner := NewRunner(t.TempDir(), "", mockBin, 10*time.Second, broker)
	gaps, lp, usedFallback, err := runner.GeneratePath(context.Background(), "user-1", "job-repair", testProfile(), testSkillGraph())
	if err != nil {
		t.Fatalf("GeneratePath() error: %v", err)
	}
	if usedFallback {
		t.Fatal("expected usedFallback == false after successful 1x repair retry")
	}
	if err := gaps.Validate(); err != nil {
		t.Fatalf("gaps.Validate() error: %v", err)
	}
	if err := lp.Validate(); err != nil {
		t.Fatalf("lp.Validate() error: %v", err)
	}

	events := drainEvents(ch)
	var sawRepairThought, sawDone bool
	for _, ev := range events {
		if ev.Type == domain.EventThought && strings.Contains(ev.Payload, "Repairing 01_gaps.json") {
			sawRepairThought = true
		}
		if ev.Type == domain.EventDone {
			sawDone = true
		}
	}
	if !sawRepairThought || !sawDone {
		t.Fatalf("expected repair thought and done event, got: %+v", events)
	}
}

func TestRunnerGeneratePathUnknownGapConceptTriggersRepair(t *testing.T) {
	mockBin := writeMockScript(t, `
PROMPT="$2"
if [[ "$PROMPT" == Fix\ the\ JSON\ schema\ validation\ error* && "$PROMPT" == *QuantumFlux* ]]; then
  echo "Repairing unknown gap concept..."
  cat <<'EOF' > output/01_gaps.json
{
  "skipped_count": 0,
  "diff_count": 1,
  "learn_count": 0,
  "items": [
    {"concept": "Go", "status": "diff", "mapped_from": "Python", "reason": "Compiled concurrency", "estimated_mins": 15}
  ]
}
EOF
  exit 0
fi

cat <<'EOF' > output/01_gaps.json
{
  "skipped_count": 0,
  "diff_count": 0,
  "learn_count": 1,
  "items": [
    {"concept": "QuantumFlux", "status": "learn", "reason": "Hallucinated skill", "estimated_mins": 20}
  ]
}
EOF
cat <<'EOF' > output/02_learning_path.json
{
  "id": "job-unknown-gap",
  "capstone_project": "Go CLI tool",
  "total_mins": 15,
  "steps": [
    {
      "id": "step-1",
      "order": 1,
      "title": "Go error wrapping",
      "duration_mins": 15,
      "type": "diff",
      "prerequisites": [],
      "mental_model_note": "In Python you raise exceptions. In Go you return error values.",
      "kata_prompt": "Return and unwrap a custom error with errors.Is.",
      "feynman_question": "Why does Go prefer explicit error returns over exceptions?",
      "status": "pending"
    }
  ]
}
EOF
`)

	runner := NewRunner(t.TempDir(), "", mockBin, 10*time.Second, nil)
	gaps, _, usedFallback, err := runner.GeneratePath(context.Background(), "user-1", "job-unknown-gap", testProfile(), testSkillGraph())
	if err != nil {
		t.Fatalf("GeneratePath() error: %v", err)
	}
	if usedFallback {
		t.Fatal("expected usedFallback == false after repairing unknown gap concept")
	}
	if len(gaps.Items) != 1 || gaps.Items[0].Concept != "Go" {
		t.Fatalf("expected repaired concept Go, got %+v", gaps.Items)
	}
}

func TestRunnerGeneratePathNonZeroExitFallback(t *testing.T) {
	mockBin := writeMockScript(t, `
echo "Fatal: simulated LLM outage" >&2
exit 42
`)

	broker := NewBroker()
	ch, unsub := broker.Subscribe("job-fail")
	defer unsub()

	runner := NewRunner(t.TempDir(), "", mockBin, 5*time.Second, broker)
	gaps, lp, usedFallback, err := runner.GeneratePath(context.Background(), "user-1", "job-fail", testProfile(), testSkillGraph())
	if err != nil {
		t.Fatalf("GeneratePath() unexpected error: %v", err)
	}
	if !usedFallback {
		t.Fatal("expected usedFallback == true on non-zero exit")
	}
	if err := gaps.Validate(); err != nil {
		t.Fatalf("fallback gaps.Validate() error: %v", err)
	}
	if err := lp.Validate(); err != nil {
		t.Fatalf("fallback lp.Validate() error: %v", err)
	}

	events := drainEvents(ch)
	var sawErr, sawDone, sawGapsArt, sawPathArt bool
	for _, ev := range events {
		switch ev.Type {
		case domain.EventError:
			sawErr = true
		case domain.EventDone:
			sawDone = true
		case domain.EventArtifact:
			if ev.ArtifactName == ArtifactGaps {
				sawGapsArt = true
			}
			if ev.ArtifactName == ArtifactLearningPath {
				sawPathArt = true
			}
		}
	}
	if !sawErr || !sawDone || !sawGapsArt || !sawPathArt {
		t.Fatalf("expected error + fallback artifacts + done events, got: err=%v done=%v gaps=%v path=%v",
			sawErr, sawDone, sawGapsArt, sawPathArt)
	}
}

func TestRunnerGeneratePathTimeoutFallback(t *testing.T) {
	mockBin := writeMockScript(t, `
echo "Starting slow operation..."
sleep 5
`)

	broker := NewBroker()
	ch, unsub := broker.Subscribe("job-timeout")
	defer unsub()

	runner := NewRunner(t.TempDir(), "", mockBin, 150*time.Millisecond, broker)
	gaps, lp, usedFallback, err := runner.GeneratePath(context.Background(), "user-1", "job-timeout", testProfile(), testSkillGraph())
	if err != nil {
		t.Fatalf("GeneratePath() unexpected error: %v", err)
	}
	if !usedFallback {
		t.Fatal("expected usedFallback == true on timeout")
	}
	if err := gaps.Validate(); err != nil {
		t.Fatalf("fallback gaps.Validate() error: %v", err)
	}
	if err := lp.Validate(); err != nil {
		t.Fatalf("fallback lp.Validate() error: %v", err)
	}

	events := drainEvents(ch)
	var sawErr, sawDone bool
	for _, ev := range events {
		if ev.Type == domain.EventError {
			sawErr = true
		}
		if ev.Type == domain.EventDone {
			sawDone = true
		}
	}
	if !sawErr || !sawDone {
		t.Fatalf("expected EventError and EventDone on timeout fallback, got %+v", events)
	}
}

func TestFormatStreamLineAndBuildAgyArgs(t *testing.T) {
	// Verify NDJSON stream-json parsing for init, tool step, text delta, and result.
	display, conv := formatStreamLine(`{"event":"init","conversation_id":"conv-123","init":{"permission_mode":"accept-edits","tools":["read_file","write_to_file"]}}`)
	if conv != "conv-123" || !strings.Contains(display, "tools=2") {
		t.Fatalf("unexpected init parse: display=%q conv=%q", display, conv)
	}

	display, conv = formatStreamLine(`{"event":"step_update","step_update":{"conversation_id":"conv-123","state":"DONE","step_type":"tool","tool_name":"write_to_file"}}`)
	if conv != "conv-123" || !strings.Contains(display, "[tool] write_to_file (DONE)") {
		t.Fatalf("unexpected tool parse: display=%q conv=%q", display, conv)
	}

	display, _ = formatStreamLine(`{"event":"result","result":{"conversation_id":"conv-123","status":"SUCCESS","duration_seconds":1.5,"usage":{"total_tokens":4200}}}`)
	if !strings.Contains(display, "SUCCESS") || !strings.Contains(display, "4200 tokens") {
		t.Fatalf("unexpected result parse: display=%q", display)
	}

	// Plain text lines pass through unchanged.
	display, conv = formatStreamLine("plain thought line")
	if display != "plain thought line" || conv != "" {
		t.Fatalf("unexpected plain parse: display=%q conv=%q", display, conv)
	}

	// Verify native agy flags including --settings, --sandbox, --mode, --model, --effort, --conversation.
	ws, err := NewWorkspace(t.TempDir(), "u1", "s1", "")
	if err != nil {
		t.Fatalf("NewWorkspace() error: %v", err)
	}
	if !strings.HasSuffix(ws.SkillsDir, filepath.Join(".agents", "skills")) {
		t.Errorf("SkillsDir = %q, expected .agents/skills suffix", ws.SkillsDir)
	}
	r := NewRunner(t.TempDir(), "", "agy", time.Minute, nil)
	r.Model = "gemini-2.5-pro"
	r.Effort = "high"
	args := strings.Join(r.buildAgyArgs(ws, "hello", "conv-123", true), " ")
	for _, want := range []string{"--output-format stream-json", "--sandbox", "--mode accept-edits", "--settings " + ws.SettingsPath, "--model gemini-2.5-pro", "--effort high", "--conversation conv-123"} {
		if !strings.Contains(args, want) {
			t.Errorf("buildAgyArgs missing %q in %q", want, args)
		}
	}
}

func TestWorkspaceGeminiProviderAndRuntimeGuardrails(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "test-placeholder-not-real")
	t.Setenv("AGY_MODEL_PROVIDER", "")

	runtimeSkills := filepath.Join("..", "..", "runtime", "skills")
	ws, err := NewWorkspace(t.TempDir(), "u1", "s-guardrails", runtimeSkills)
	if err != nil {
		t.Fatalf("NewWorkspace() error: %v", err)
	}

	rawSettings, err := os.ReadFile(ws.SettingsPath)
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}
	if !strings.Contains(string(rawSettings), `"modelProvider":"gemini"`) {
		t.Fatalf("expected modelProvider=gemini in settings.json when GEMINI_API_KEY is set, got: %s", rawSettings)
	}

	// Verify runtime AGENTS.md, hooks.json, and executable hook scripts are provisioned.
	for _, rel := range []string{
		"AGENTS.md",
		filepath.Join(".agents", "hooks.json"),
		filepath.Join(".agents", "hooks", "pre-tool-scope-guard.sh"),
		filepath.Join(".agents", "hooks", "post-write-json-guard.sh"),
	} {
		full := filepath.Join(ws.Dir, rel)
		info, err := os.Stat(full)
		if err != nil {
			t.Fatalf("expected %s to be provisioned in workspace: %v", rel, err)
		}
		if strings.HasSuffix(rel, ".sh") && info.Mode().Perm()&0o111 == 0 {
			t.Errorf("expected hook script %s to be executable, mode=%o", rel, info.Mode().Perm())
		}
	}
}
