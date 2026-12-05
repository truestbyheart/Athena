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

// Workspace manages an isolated per-session directory tree for an agy subprocess.
type Workspace struct {
	Dir          string
	InputDir     string
	OutputDir    string
	SkillsDir    string
	SettingsPath string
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
		SkillsDir:    filepath.Join(dir, ".agents", "skills"),
		SettingsPath: filepath.Join(settingsDir, "settings.json"),
	}

	for _, d := range []string{ws.InputDir, ws.OutputDir, ws.SkillsDir, settingsDir} {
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
		if err := os.WriteFile(target, data, mode); err != nil {
			return fmt.Errorf("write %q: %w", target, err)
		}
		return nil
	})
}

// copyRuntimeGuardrails copies optional sibling runtime AGENTS.md, hooks.json,
// and hooks/ from the parent of runtimeSkillsDir into the isolated workspace so
// agy loads Athena's runtime rules and hooks automatically on every turn.
func copyRuntimeGuardrails(runtimeSkillsDir, wsDir string) error {
	runtimeRoot := filepath.Dir(filepath.Clean(runtimeSkillsDir))

	agentsSrc := filepath.Join(runtimeRoot, "AGENTS.md")
	if info, err := os.Stat(agentsSrc); err == nil && !info.IsDir() {
		data, err := os.ReadFile(agentsSrc)
		if err != nil {
			return fmt.Errorf("read runtime AGENTS.md: %w", err)
		}
		if err := os.WriteFile(filepath.Join(wsDir, "AGENTS.md"), data, 0o644); err != nil {
			return fmt.Errorf("write workspace AGENTS.md: %w", err)
		}
	}

	hooksJSONSrc := filepath.Join(runtimeRoot, "hooks.json")
	if info, err := os.Stat(hooksJSONSrc); err == nil && !info.IsDir() {
		data, err := os.ReadFile(hooksJSONSrc)
		if err != nil {
			return fmt.Errorf("read runtime hooks.json: %w", err)
		}
		dst := filepath.Join(wsDir, ".agents", "hooks.json")
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return fmt.Errorf("write workspace hooks.json: %w", err)
		}
	}

	hooksDirSrc := filepath.Join(runtimeRoot, "hooks")
	if info, err := os.Stat(hooksDirSrc); err == nil && info.IsDir() {
		dst := filepath.Join(wsDir, ".agents", "hooks")
		if err := copyDir(hooksDirSrc, dst); err != nil {
			return fmt.Errorf("copy runtime hooks dir: %w", err)
		}
	}

	return nil
}
