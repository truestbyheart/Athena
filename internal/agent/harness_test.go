package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"athena/internal/domain"
	"athena/internal/repo"
)

func runHookScript(t *testing.T, scriptPath string, payload any) (string, error) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal hook payload: %v", err)
	}
	cmd := exec.Command("bash", scriptPath)
	cmd.Dir = filepath.Dir(filepath.Dir(scriptPath)) // mimics Antigravity running hooks from .agents/
	cmd.Stdin = bytes.NewReader(raw)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	if err != nil {
		return stdout.String(), err
	}
	return strings.TrimSpace(stdout.String()), nil
}

func TestRuntimeHooksAntigravityContract(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not installed in test environment")
	}

	root := t.TempDir()
	runtimeSkills := filepath.Join("..", "..", "runtime", "skills")
	ws, err := EnsureLanguageWorkspace(root, "user-hooks", "php", runtimeSkills)
	if err != nil {
		t.Fatalf("EnsureLanguageWorkspace: %v", err)
	}
	if err := ws.WriteInputJSON("active_turn.json", activeTurnManifest{
		JobID:          "job-1",
		Operation:      "generate_exam",
		TargetLanguage: "php",
		OutputDir:      "output",
		ExpectedFiles:  []string{"00_exam.json"},
	}); err != nil {
		t.Fatalf("write active_turn: %v", err)
	}

	hooksDir := filepath.Join(ws.Dir, ".agents", "hooks")

	// 1. SessionStart injects systemMessage with active target_language.
	out, err := runHookScript(t, filepath.Join(hooksDir, "session-start-inject.sh"), map[string]any{
		"hookEventName": "SessionStart",
		"cwd":           ws.Dir,
	})
	if err != nil {
		t.Fatalf("session-start-inject failed: %v", err)
	}
	if !strings.Contains(out, `"injectSteps"`) || !strings.Contains(out, "target_language=php") {
		t.Fatalf("unexpected SessionStart output: %s", out)
	}

	// 2. PreToolUse scope guard: allows output/ and reports/, denies AGENTS.md, .agents/, input/, exams/, and traversal.
	scopeScript := filepath.Join(hooksDir, "pre-tool-scope-guard.sh")
	for _, allowed := range []string{"output/00_exam.json", filepath.Join(ws.Dir, "reports", "progress_report.json")} {
		resp, err := runHookScript(t, scopeScript, map[string]any{
			"cwd":      ws.Dir,
			"toolCall": map[string]any{"name": "write_file", "args": map[string]any{"Path": allowed}},
		})
		if err != nil || !strings.Contains(resp, `"decision":"allow"`) {
			t.Fatalf("expected allow for %q, got resp=%q err=%v", allowed, resp, err)
		}
	}
	for _, blocked := range []string{
		"AGENTS.md",
		"GEMINI.md",
		".agents/hooks.json",
		"input/profile.json",
		"exams/exam_1.json",
		"../other-lang/output/x.json",
		"/etc/passwd",
	} {
		resp, err := runHookScript(t, scopeScript, map[string]any{
			"cwd":      ws.Dir,
			"toolCall": map[string]any{"name": "write_file", "args": map[string]any{"Path": blocked}},
		})
		if err != nil || !strings.Contains(resp, `"decision":"deny"`) {
			t.Fatalf("expected deny for %q, got resp=%q err=%v", blocked, resp, err)
		}
	}

	// 3. PreToolUse command guard blocks secret inspection and parent traversal.
	cmdScript := filepath.Join(hooksDir, "pre-command-guard.sh")
	resp, err := runHookScript(t, cmdScript, map[string]any{
		"cwd":      ws.Dir,
		"toolCall": map[string]any{"name": "run_command", "args": map[string]any{"CommandLine": "printenv GEMINI_API_KEY"}},
	})
	if err != nil || !strings.Contains(resp, `"decision":"deny"`) {
		t.Fatalf("expected deny for printenv, got resp=%q err=%v", resp, err)
	}
	resp, err = runHookScript(t, cmdScript, map[string]any{
		"cwd":      ws.Dir,
		"toolCall": map[string]any{"name": "run_command", "args": map[string]any{"CommandLine": "ls output/"}},
	})
	if err != nil || !strings.Contains(resp, `"decision":"allow"`) {
		t.Fatalf("expected allow for ls output/, got resp=%q err=%v", resp, err)
	}

	// 4. PostToolUse JSON guard resolves relative path against .cwd and flags fenced/invalid JSON.
	jsonScript := filepath.Join(hooksDir, "post-write-json-guard.sh")
	badFile := filepath.Join(ws.OutputDir, "00_exam.json")
	if err := os.WriteFile(badFile, []byte("```json\n{\"ok\":true}\n```"), 0o600); err != nil {
		t.Fatalf("write bad json: %v", err)
	}
	resp, err = runHookScript(t, jsonScript, map[string]any{
		"cwd":      ws.Dir,
		"toolCall": map[string]any{"name": "write_file", "args": map[string]any{"Path": "output/00_exam.json"}},
	})
	if err != nil || !strings.Contains(resp, `"overwriteResult"`) {
		t.Fatalf("expected overwriteResult for fenced json, got resp=%q err=%v", resp, err)
	}

	// 5. Stop gate blocks when expected artifact is invalid, then allows once valid JSON is written.
	stopScript := filepath.Join(hooksDir, "stop-artifact-gate.sh")
	resp, err = runHookScript(t, stopScript, map[string]any{
		"cwd":                ws.Dir,
		"continuationActive": false,
		"terminationReason":  "NO_TOOL_CALL",
	})
	if err != nil || !strings.Contains(resp, `"decision":"continue"`) {
		t.Fatalf("expected Stop continue on invalid artifact, got resp=%q err=%v", resp, err)
	}

	if err := os.WriteFile(badFile, []byte(`{"id":"exam-1"}`), 0o600); err != nil {
		t.Fatalf("write valid json: %v", err)
	}
	resp, err = runHookScript(t, stopScript, map[string]any{
		"cwd":                ws.Dir,
		"continuationActive": false,
		"terminationReason":  "NO_TOOL_CALL",
	})
	if err != nil || !strings.Contains(resp, `"decision":"allow"`) {
		t.Fatalf("expected Stop allow on valid artifact, got resp=%q err=%v", resp, err)
	}
}

func TestHarnessPersistentPerLanguageSiloAndConversationContinuity(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbRepo, err := repo.Open(ctx, filepath.Join(tmp, "athena.db"))
	if err != nil {
		t.Fatalf("repo.Open: %v", err)
	}
	t.Cleanup(func() { _ = dbRepo.Close() })

	logFile := filepath.Join(tmp, "calls.log")
	mockBin := filepath.Join(tmp, "mock-agy.sh")
	mockScript := `#!/usr/bin/env bash
set -euo pipefail
CONV_ARG=""
prev=""
for a in "$@"; do
  if [ "$prev" = "--conversation" ]; then
    CONV_ARG="$a"
  fi
  prev="$a"
done
printf '%s|%s\n' "$(pwd)" "$CONV_ARG" >> "` + logFile + `"
LANG_NAME="$(basename "$(pwd)")"
NEW_CONV="conv-${LANG_NAME}-1"
if [ -n "$CONV_ARG" ]; then
  NEW_CONV="$CONV_ARG"
fi
echo "{\"event\":\"init\",\"conversation_id\":\"${NEW_CONV}\"}"
if [ -f "input/active_turn.json" ] && grep -q '"generate_exam"' input/active_turn.json; then
  cat <<'EOF' > output/00_exam.json
{"id":"exam-1","schema_version":"2.0","target_language":"php","duration_mins":30,"total_points":10,"summary":"PHP diag","questions":[{"id":"q1","category":"general","question_type":"multiple_choice","concept":"PDO","difficulty":"intermediate","points":10,"time_budget_mins":30,"prompt":"Which PDO method prepares a statement?","choices":[{"id":"opt-1","label":"A","text":"prepare()"},{"id":"opt-2","label":"B","text":"query()"},{"id":"opt-3","label":"C","text":"exec()"},{"id":"opt-4","label":"D","text":"bind()"}],"rubric":"opt-1"}]}
EOF
else
  cat <<'EOF' > output/01_gaps.json
{"skipped_count":0,"diff_count":0,"learn_count":1,"items":[{"concept":"PDO","status":"learn","reason":"Need parameterized SQL","estimated_mins":15}]}
EOF
  cat <<'EOF' > output/02_learning_path.json
{"id":"path-1","capstone_project":"PHP PDO CRUD","total_mins":15,"steps":[{"id":"step-1","order":1,"title":"PDO Prepared Statements","duration_mins":15,"type":"kata","prerequisites":[],"mental_model_note":"Use prepare + execute","kata_prompt":"Write a PDO select","feynman_question":"Why bind params?","status":"pending"}]}
EOF
fi
echo "{\"event\":\"result\",\"conversation_id\":\"${NEW_CONV}\",\"status\":\"ok\",\"duration_seconds\":0.1}"
`
	if err := os.WriteFile(mockBin, []byte(mockScript), 0o755); err != nil {
		t.Fatalf("write mock agy: %v", err)
	}

	wsRoot := filepath.Join(tmp, "workspaces")
	runtimeSkills := filepath.Join("..", "..", "runtime", "skills")
	runner := NewRunner(wsRoot, runtimeSkills, mockBin, 30*time.Second, nil)
	runner.Silo = dbRepo

	phpProfile := domain.SkillProfile{
		ID:               "prof-php",
		UserID:           "user-42",
		TargetLanguage:   "PHP",
		CurrentStack:     []string{"Python"},
		Experience:       "mid",
		ExamDurationMins: 30,
		TargetGoal:       "Build a PHP 8 PDO service",
	}

	// Turn 1 (PHP): generates exam in workspaces/user-42/php with no prior conversation.
	exam, usedFallback, err := runner.GenerateExam(ctx, "user-42", "job-exam-1", phpProfile, nil)
	if err != nil || usedFallback {
		t.Fatalf("GenerateExam failed: usedFallback=%v err=%v", usedFallback, err)
	}
	if exam.ID == "" {
		t.Fatalf("expected non-empty exam ID")
	}

	// Turn 2 (PHP): generates path in the SAME workspaces/user-42/php resuming conv-php-1.
	_, _, usedFallback, err = runner.GeneratePathWithExam(ctx, "user-42", "job-path-1", phpProfile, nil, nil)
	if err != nil || usedFallback {
		t.Fatalf("GeneratePathWithExam PHP failed: usedFallback=%v err=%v", usedFallback, err)
	}

	// Turn 3 (Go): separate workspaces/user-42/go silo with fresh conversation (empty --conversation).
	goProfile := phpProfile
	goProfile.ID = "prof-go"
	goProfile.TargetLanguage = "Go"
	goProfile.TargetGoal = "Build a Go HTTP API"
	_, _, usedFallback, err = runner.GeneratePathWithExam(ctx, "user-42", "job-path-go", goProfile, nil, nil)
	if err != nil || usedFallback {
		t.Fatalf("GeneratePathWithExam Go failed: usedFallback=%v err=%v", usedFallback, err)
	}

	rawLog, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read calls log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(rawLog)), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 agy invocations, got %d:\n%s", len(lines), rawLog)
	}
	// Call 1: php dir, empty conv
	if !strings.HasSuffix(strings.Split(lines[0], "|")[0], filepath.Join("user-42", "php")) || strings.Split(lines[0], "|")[1] != "" {
		t.Errorf("call 1 unexpected: %s", lines[0])
	}
	// Call 2: SAME php dir, resumed conv-php-1
	if !strings.HasSuffix(strings.Split(lines[1], "|")[0], filepath.Join("user-42", "php")) || strings.Split(lines[1], "|")[1] != "conv-php-1" {
		t.Errorf("call 2 expected php silo + conv-php-1, got: %s", lines[1])
	}
	// Call 3: isolated go dir, empty conv
	if !strings.HasSuffix(strings.Split(lines[2], "|")[0], filepath.Join("user-42", "go")) || strings.Split(lines[2], "|")[1] != "" {
		t.Errorf("call 3 expected go silo + empty conv, got: %s", lines[2])
	}

	// Verify persistent PHP silo artifacts (progress report, archived exam, track skill, global root).
	for _, mustExist := range []string{
		filepath.Join(wsRoot, "GEMINI.md"),
		filepath.Join(wsRoot, "AGENTS.md"),
		filepath.Join(wsRoot, "user-42", "php", ".agents", "skills", "php-track", "SKILL.md"),
		filepath.Join(wsRoot, "user-42", "php", "exams", "exam_"+exam.ID+".json"),
		filepath.Join(wsRoot, "user-42", "php", "reports", "progress_report.json"),
		filepath.Join(wsRoot, "user-42", "php", "input", "silo_context.md"),
	} {
		if _, statErr := os.Stat(mustExist); statErr != nil {
			t.Errorf("expected persistent silo file %s: %v", mustExist, statErr)
		}
	}
}
