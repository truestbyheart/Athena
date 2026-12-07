package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"athena/internal/domain"
)

var (
	globalRootMu      sync.Mutex
	syncedGlobalRoots = make(map[string]struct{})
)

type workspaceSettings struct {
	ModelProvider           string `json:"modelProvider,omitempty"`
	EnableTerminalSandbox   bool   `json:"enableTerminalSandbox"`
	AllowNonWorkspaceAccess bool   `json:"allowNonWorkspaceAccess"`
	ToolPermission          string `json:"toolPermission"`
}

func resolveAuthMode() string {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("AGY_AUTH_MODE")))
	if mode == "" {
		return "auto"
	}
	return mode
}

func resolveModelProvider() string {
	if override := strings.TrimSpace(os.Getenv("AGY_MODEL_PROVIDER")); override != "" {
		return override
	}
	switch resolveAuthMode() {
	case "google_subscription":
		return ""
	case "api_key":
		return "gemini"
	default: // "auto"
		if strings.TrimSpace(os.Getenv("GEMINI_API_KEY")) != "" {
			return "gemini"
		}
		return ""
	}
}

func buildLockedSettingsJSON() ([]byte, error) {
	cfg := workspaceSettings{
		ModelProvider:           resolveModelProvider(),
		EnableTerminalSandbox:   true,
		AllowNonWorkspaceAccess: false,
		ToolPermission:          "proceed-in-sandbox",
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("marshal workspace settings: %w", err)
	}
	return append(data, '\n'), nil
}

// Workspace manages an isolated directory tree for an agy subprocess,
// either ephemeral (per-session) or persistent (per user + target_language silo).
type Workspace struct {
	Dir            string
	InputDir       string
	OutputDir      string
	ExamsDir       string
	ReportsDir     string
	SkillsDir      string
	SettingsPath   string
	TargetLanguage string
	Persistent     bool
}

// NewWorkspace provisions <root>/<userID>/<sessionID>/ with input/, output/,
// .agents/skills/ (canonical agy progressive-disclosure skill discovery path,
// copied from runtimeSkillsDir if provided), and a locked
// .gemini/antigravity-cli/settings.json file passed via --settings.
func NewWorkspace(root, userID, sessionID, runtimeSkillsDir string) (*Workspace, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("workspace root is required")
	}
	if err := validatePathSegment("userID", userID); err != nil {
		return nil, err
	}
	if err := validatePathSegment("sessionID", sessionID); err != nil {
		return nil, err
	}

	dir := filepath.Join(root, userID, sessionID)
	settingsDir := filepath.Join(dir, ".gemini", "antigravity-cli")
	ws := &Workspace{
		Dir:          dir,
		InputDir:     filepath.Join(dir, "input"),
		OutputDir:    filepath.Join(dir, "output"),
		ExamsDir:     filepath.Join(dir, "exams"),
		ReportsDir:   filepath.Join(dir, "reports"),
		SkillsDir:    filepath.Join(dir, ".agents", "skills"),
		SettingsPath: filepath.Join(settingsDir, "settings.json"),
	}

	for _, d := range []string{ws.InputDir, ws.OutputDir, ws.ExamsDir, ws.ReportsDir, ws.SkillsDir, settingsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, fmt.Errorf("create workspace dir %q: %w", d, err)
		}
	}

	if strings.TrimSpace(runtimeSkillsDir) != "" {
		if err := copyDir(runtimeSkillsDir, ws.SkillsDir); err != nil {
			return nil, fmt.Errorf("copy runtime skills from %q: %w", runtimeSkillsDir, err)
		}
		if err := copyRuntimeGuardrails(runtimeSkillsDir, ws.Dir); err != nil {
			return nil, fmt.Errorf("copy runtime guardrails: %w", err)
		}
	}

	settingsBytes, err := buildLockedSettingsJSON()
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(ws.SettingsPath, settingsBytes, 0o600); err != nil {
		return nil, fmt.Errorf("write locked agy settings %q: %w", ws.SettingsPath, err)
	}

	_, agentsMDErr := os.Stat(filepath.Join(ws.Dir, "AGENTS.md"))
	_, hooksErr := os.Stat(filepath.Join(ws.Dir, ".agents", "hooks.json"))
	slog.Info("agy_workspace_provisioned",
		"session_id", sessionID,
		"user_id", userID,
		"ws_dir", ws.Dir,
		"auth_mode", resolveAuthMode(),
		"model_provider", resolveModelProvider(),
		"has_agents_md", agentsMDErr == nil,
		"has_hooks", hooksErr == nil,
	)

	return ws, nil
}

// WriteInputJSON marshals v as indented JSON and writes it to <ws>/input/<relPath>.
func (w *Workspace) WriteInputJSON(relPath string, v any) error {
	cleanRel := filepath.Clean(relPath)
	if cleanRel == "." || cleanRel == ".." || filepath.IsAbs(cleanRel) || strings.HasPrefix(cleanRel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("invalid input relative path %q", relPath)
	}

	target := filepath.Join(w.InputDir, cleanRel)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("create input parent dir for %q: %w", relPath, err)
	}

	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal input JSON %q: %w", relPath, err)
	}
	data = append(data, '\n')

	if err := os.WriteFile(target, data, 0o600); err != nil {
		return fmt.Errorf("write input JSON %q: %w", target, err)
	}
	return nil
}

// WriteInputText writes plain text or Markdown to <ws>/input/<relPath>.
func (w *Workspace) WriteInputText(relPath, content string) error {
	cleanRel := filepath.Clean(relPath)
	if cleanRel == "." || cleanRel == ".." || filepath.IsAbs(cleanRel) || strings.HasPrefix(cleanRel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("invalid input relative path %q", relPath)
	}

	target := filepath.Join(w.InputDir, cleanRel)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("create input parent dir for %q: %w", relPath, err)
	}

	if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
		return fmt.Errorf("write input text %q: %w", target, err)
	}
	return nil
}

// EnsureGlobalRuntimeRoot provisions the global runtime root directory (<root>/)
// with Athena's global GEMINI.md, AGENTS.md, .agents/{rules,hooks,hooks.json,skills,kit}
// at most once per (root, runtimeSkillsDir) per process, using atomic renames to
// prevent ETXTBSY or partial reads under concurrent user turns.
func EnsureGlobalRuntimeRoot(root, runtimeSkillsDir string) error {
	if strings.TrimSpace(root) == "" {
		return errors.New("workspace root is required")
	}
	key := filepath.Clean(root) + "::" + filepath.Clean(runtimeSkillsDir)

	globalRootMu.Lock()
	defer globalRootMu.Unlock()

	if _, ok := syncedGlobalRoots[key]; ok {
		if _, err := os.Stat(filepath.Join(root, "AGENTS.md")); err == nil || strings.TrimSpace(runtimeSkillsDir) == "" {
			return nil
		}
	}

	if err := os.MkdirAll(filepath.Join(root, ".agents", "skills"), 0o755); err != nil {
		return fmt.Errorf("create global runtime root %q: %w", root, err)
	}
	if strings.TrimSpace(runtimeSkillsDir) != "" {
		if err := copyDir(runtimeSkillsDir, filepath.Join(root, ".agents", "skills")); err != nil {
			return fmt.Errorf("copy global runtime skills: %w", err)
		}
		if err := copyRuntimeGuardrails(runtimeSkillsDir, root); err != nil {
			return fmt.Errorf("copy global runtime guardrails: %w", err)
		}
	}
	syncedGlobalRoots[key] = struct{}{}
	return nil
}

// EnsureLanguageWorkspace provisions or refreshes a persistent per-language silo
// at <root>/<userID>/<langSlug>/ with synced global guardrails, hooks, skills,
// a language-specific track skill, and exams/ + reports/ directories.
func EnsureLanguageWorkspace(root, userID, targetLanguage, runtimeSkillsDir string) (*Workspace, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("workspace root is required")
	}
	if err := validatePathSegment("userID", userID); err != nil {
		return nil, err
	}
	langSlug := domain.SanitizeLanguageSlug(targetLanguage)
	if err := validatePathSegment("targetLanguage", langSlug); err != nil {
		return nil, err
	}

	if err := EnsureGlobalRuntimeRoot(root, runtimeSkillsDir); err != nil {
		slog.Warn("global_runtime_root_sync_failed", "root", root, "err", err)
	}

	dir := filepath.Join(root, userID, langSlug)
	settingsDir := filepath.Join(dir, ".gemini", "antigravity-cli")
	ws := &Workspace{
		Dir:            dir,
		InputDir:       filepath.Join(dir, "input"),
		OutputDir:      filepath.Join(dir, "output"),
		ExamsDir:       filepath.Join(dir, "exams"),
		ReportsDir:     filepath.Join(dir, "reports"),
		SkillsDir:      filepath.Join(dir, ".agents", "skills"),
		SettingsPath:   filepath.Join(settingsDir, "settings.json"),
		TargetLanguage: langSlug,
		Persistent:     true,
	}

	for _, d := range []string{ws.InputDir, ws.OutputDir, ws.ExamsDir, ws.ReportsDir, ws.SkillsDir, settingsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, fmt.Errorf("create language workspace dir %q: %w", d, err)
		}
	}

	if strings.TrimSpace(runtimeSkillsDir) != "" {
		if err := copyDir(runtimeSkillsDir, ws.SkillsDir); err != nil {
			return nil, fmt.Errorf("copy runtime skills to language silo: %w", err)
		}
		if err := copyRuntimeGuardrails(runtimeSkillsDir, ws.Dir); err != nil {
			return nil, fmt.Errorf("copy runtime guardrails to language silo: %w", err)
		}
	}

	if err := writeLanguageSiloSpecialization(ws, langSlug, targetLanguage); err != nil {
		return nil, fmt.Errorf("write language silo specialization: %w", err)
	}

	settingsBytes, err := buildLockedSettingsJSON()
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(ws.SettingsPath, settingsBytes, 0o600); err != nil {
		return nil, fmt.Errorf("write locked agy settings %q: %w", ws.SettingsPath, err)
	}

	slog.Info("agy_language_silo_ready",
		"user_id", userID,
		"target_language", langSlug,
		"ws_dir", ws.Dir,
		"auth_mode", resolveAuthMode(),
		"model_provider", resolveModelProvider(),
	)
	return ws, nil
}

// CleanInputFiles removes stale turn-scoped files from ws.InputDir before
// staging a new turn inside a persistent workspace.
func (w *Workspace) CleanInputFiles(filenames ...string) {
	if w == nil || strings.TrimSpace(w.InputDir) == "" {
		return
	}
	for _, f := range filenames {
		name := filepath.Base(strings.TrimSpace(f))
		if name == "" || name == "." || name == ".." {
			continue
		}
		_ = os.Remove(filepath.Join(w.InputDir, name))
	}
}

func writeLanguageSiloSpecialization(ws *Workspace, langSlug, displayLang string) error {
	if strings.TrimSpace(displayLang) == "" {
		displayLang = langSlug
	}
	trackSkillDir := filepath.Join(ws.SkillsDir, langSlug+"-track")
	if err := os.MkdirAll(trackSkillDir, 0o755); err != nil {
		return fmt.Errorf("create track skill dir: %w", err)
	}
	skillMD := fmt.Sprintf(`---
name: %s-track
description: >-
  Persistent language-silo specialization for %s. Grounds exams, learning paths,
  skill tests, and unblock hints in this developer's accumulated %s mastery and
  longitudinal progress report.
---

# %s Language Track Silo

- **Target Language**: %s (%s)
- **Canonical State**: Read `+"`@input/silo_context.md`"+` and `+"`@reports/progress_report.json`"+` before generating exams, recalibrating paths, or grading submissions.
- **Exam History**: Past graded exams are archived read-only under `+"`./exams/`"+`; never overwrite them.
- **Continuous Improvement**: Skip concepts with rating >= 80 unless recently regressed; focus drills and diagnostic probes on weak spots and high-friction concepts.
`, langSlug, displayLang, displayLang, strings.ToUpper(langSlug), displayLang, langSlug)
	if err := os.WriteFile(filepath.Join(trackSkillDir, "SKILL.md"), []byte(skillMD), 0o644); err != nil {
		return fmt.Errorf("write track SKILL.md: %w", err)
	}

	// Append a concise language-silo charter section to the workspace AGENTS.md.
	agentsPath := filepath.Join(ws.Dir, "AGENTS.md")
	existing, _ := os.ReadFile(agentsPath)
	marker := "## Active Language Silo"
	if !strings.Contains(string(existing), marker) {
		addendum := fmt.Sprintf("\n%s\n- **Target Language**: `%s` (`%s`)\n- **Track Skill**: `.agents/skills/%s-track/SKILL.md`\n- **Canonical Progress**: `./reports/progress_report.json` and `./input/silo_context.md`\n- **Archived Exams (Read-Only)**: `./exams/`\n",
			marker, displayLang, langSlug, langSlug)
		if err := os.WriteFile(agentsPath, append(existing, []byte(addendum)...), 0o644); err != nil {
			return fmt.Errorf("append language charter to AGENTS.md: %w", err)
		}
	}
	return nil
}

// CleanOutputFiles removes specific stale artifact files from ws.OutputDir
// before a new turn begins inside a persistent workspace.
func (w *Workspace) CleanOutputFiles(filenames ...string) {
	if w == nil || strings.TrimSpace(w.OutputDir) == "" {
		return
	}
	for _, f := range filenames {
		name := filepath.Base(strings.TrimSpace(f))
		if name == "" || name == "." || name == ".." {
			continue
		}
		_ = os.Remove(filepath.Join(w.OutputDir, name))
	}
}

// ArchiveExamJSON writes a validated exam or exam result snapshot into <ws>/exams/.
func (w *Workspace) ArchiveExamJSON(filename string, v any) error {
	if w == nil || strings.TrimSpace(w.ExamsDir) == "" {
		return nil
	}
	return writeJSONToDir(w.ExamsDir, filename, v)
}

// WriteReportJSON writes a validated JSON report into <ws>/reports/.
func (w *Workspace) WriteReportJSON(filename string, v any) error {
	if w == nil || strings.TrimSpace(w.ReportsDir) == "" {
		return nil
	}
	return writeJSONToDir(w.ReportsDir, filename, v)
}

// WriteReportText writes Markdown/text into <ws>/reports/.
func (w *Workspace) WriteReportText(filename, content string) error {
	if w == nil || strings.TrimSpace(w.ReportsDir) == "" {
		return nil
	}
	target := filepath.Join(w.ReportsDir, filepath.Base(filename))
	if err := os.MkdirAll(w.ReportsDir, 0o755); err != nil {
		return fmt.Errorf("create reports dir: %w", err)
	}
	if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
		return fmt.Errorf("write report text %q: %w", target, err)
	}
	return nil
}

func writeJSONToDir(dir, filename string, v any) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create dir %q: %w", dir, err)
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal JSON %q: %w", filename, err)
	}
	data = append(data, '\n')
	target := filepath.Join(dir, filepath.Base(filename))
	if err := os.WriteFile(target, data, 0o600); err != nil {
		return fmt.Errorf("write JSON %q: %w", target, err)
	}
	return nil
}

// OutputPath returns the absolute path for an artifact inside <ws>/output/.
func (w *Workspace) OutputPath(filename string) string {
	return filepath.Join(w.OutputDir, filepath.Base(filename))
}

// Cleanup deletes the entire isolated workspace directory tree.
func (w *Workspace) Cleanup() error {
	if w == nil || strings.TrimSpace(w.Dir) == "" {
		return nil
	}
	if err := os.RemoveAll(w.Dir); err != nil {
		return fmt.Errorf("cleanup workspace %q: %w", w.Dir, err)
	}
	return nil
}

func validatePathSegment(field, value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fmt.Errorf("%s is required", field)
	}
	if trimmed == "." || trimmed == ".." || strings.ContainsAny(trimmed, `/\`) {
		return fmt.Errorf("%s contains invalid path characters: %q", field, value)
	}
	return nil
}

func copyDir(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("stat %q: %w", src, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("source %q is not a directory", src)
	}

	return filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return fmt.Errorf("relative path for %q: %w", path, err)
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %q: %w", path, err)
		}
		mode := fs.FileMode(0o644)
		if info, statErr := d.Info(); statErr == nil && info.Mode().Perm()&0o111 != 0 {
			mode = 0o755
		}
		if err := writeFileAtomic(target, data, mode); err != nil {
			return fmt.Errorf("write %q: %w", target, err)
		}
		return nil
	})
}

// writeFileAtomic writes data to a temporary file in target's directory, sets
// mode, and atomically renames it over target so concurrent readers/executors
// never observe truncated files or ETXTBSY on Linux.
func writeFileAtomic(target string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".athena-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		cleanup()
		return err
	}
	return nil
}

// copyRuntimeGuardrails copies optional sibling runtime AGENTS.md, GEMINI.md,
// rules/, hooks.json, hooks/, and kit/ from the parent of runtimeSkillsDir into
// the workspace so agy loads Athena's runtime rules, hooks, and verifiers automatically.
func copyRuntimeGuardrails(runtimeSkillsDir, wsDir string) error {
	runtimeRoot := filepath.Dir(filepath.Clean(runtimeSkillsDir))

	for _, rootDoc := range []string{"AGENTS.md", "GEMINI.md"} {
		src := filepath.Join(runtimeRoot, rootDoc)
		if info, err := os.Stat(src); err == nil && !info.IsDir() {
			data, err := os.ReadFile(src)
			if err != nil {
				return fmt.Errorf("read runtime %s: %w", rootDoc, err)
			}
			if err := writeFileAtomic(filepath.Join(wsDir, rootDoc), data, 0o644); err != nil {
				return fmt.Errorf("write workspace %s: %w", rootDoc, err)
			}
		}
	}

	hooksJSONSrc := filepath.Join(runtimeRoot, "hooks.json")
	if info, err := os.Stat(hooksJSONSrc); err == nil && !info.IsDir() {
		data, err := os.ReadFile(hooksJSONSrc)
		if err != nil {
			return fmt.Errorf("read runtime hooks.json: %w", err)
		}
		dst := filepath.Join(wsDir, ".agents", "hooks.json")
		if err := writeFileAtomic(dst, data, 0o644); err != nil {
			return fmt.Errorf("write workspace hooks.json: %w", err)
		}
	}

	for _, sub := range []string{"hooks", "rules", "kit"} {
		dirSrc := filepath.Join(runtimeRoot, sub)
		if info, err := os.Stat(dirSrc); err == nil && info.IsDir() {
			dst := filepath.Join(wsDir, ".agents", sub)
			if err := copyDir(dirSrc, dst); err != nil {
				return fmt.Errorf("copy runtime %s dir: %w", sub, err)
			}
		}
	}

	return nil
}
