package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// AgyAuthState represents the lifecycle state of an interactive agy CLI login session.
type AgyAuthState string

const (
	AgyAuthIdle          AgyAuthState = "idle"
	AgyAuthStarting      AgyAuthState = "starting"
	AgyAuthAwaitingCode  AgyAuthState = "awaiting_code"
	AgyAuthVerifying     AgyAuthState = "verifying"
	AgyAuthAuthenticated AgyAuthState = "authenticated"
	AgyAuthError         AgyAuthState = "error"
)

// AgyAuthStatus is a safe, JSON-serializable snapshot of the in-app agy login flow.
type AgyAuthStatus struct {
	State     AgyAuthState `json:"state"`
	AuthURL   string       `json:"auth_url,omitempty"`
	Message   string       `json:"message,omitempty"`
	UpdatedAt time.Time    `json:"updated_at"`
}

var oauthURLPattern = regexp.MustCompile(`https://accounts\.google\.com/o/oauth2/auth\S+`)

// AgyAuthManager drives an interactive `agy` Google subscription login session
// over stdin/stdout/stderr pipes so users can authenticate the container's agy
// CLI directly from Athena's web UI without using a terminal.
type AgyAuthManager struct {
	AgyBin string

	startMu sync.Mutex
	mu      sync.Mutex
	status  AgyAuthStatus
	cancel  context.CancelFunc
	stdin   io.WriteCloser
	doneCh  chan struct{}
	urlCh   chan struct{}
}

// NewAgyAuthManager creates a manager targeting agyBin (defaults to "agy").
func NewAgyAuthManager(agyBin string) *AgyAuthManager {
	if strings.TrimSpace(agyBin) == "" {
		agyBin = defaultAgyBin
	}
	return &AgyAuthManager{
		AgyBin: agyBin,
		status: AgyAuthStatus{
			State:     AgyAuthIdle,
			UpdatedAt: time.Now().UTC(),
		},
	}
}

// Status returns the latest AgyAuthStatus snapshot.
func (m *AgyAuthManager) Status() AgyAuthStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

// Start launches a fresh `agy` login check, captures any Google OAuth URL printed
// to stderr/stdout, and waits briefly so the caller receives either the OAuth URL
// (`awaiting_code`) or immediate completion (`authenticated` / `error`).
func (m *AgyAuthManager) Start(ctx context.Context) (AgyAuthStatus, error) {
	m.startMu.Lock()
	defer m.startMu.Unlock()

	m.stopActiveLocked()

	runCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	cmd := exec.CommandContext(runCtx, m.AgyBin, "-p", "Reply with the single word OK")
	cmd.Env = scrubbedAgyAuthEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 500 * time.Millisecond

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return m.setError(fmt.Errorf("open agy stdin pipe: %w", err)), err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		cancel()
		return m.setError(fmt.Errorf("open agy stdout pipe: %w", err)), err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		cancel()
		return m.setError(fmt.Errorf("open agy stderr pipe: %w", err)), err
	}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		cancel()
		return m.setError(fmt.Errorf("start agy auth check: %w", err)), err
	}

	doneCh := make(chan struct{})
	urlCh := make(chan struct{})

	m.mu.Lock()
	m.cancel = cancel
	m.stdin = stdin
	m.doneCh = doneCh
	m.urlCh = urlCh
	m.status = AgyAuthStatus{
		State:     AgyAuthStarting,
		Message:   "Starting Antigravity CLI authentication...",
		UpdatedAt: time.Now().UTC(),
	}
	m.mu.Unlock()

	var urlOnce sync.Once
	signalURL := func() {
		urlOnce.Do(func() { close(urlCh) })
	}

	var ioWG sync.WaitGroup
	ioWG.Add(2)
	scanPipe := func(r io.Reader) {
		defer ioWG.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			if u := oauthURLPattern.FindString(line); u != "" {
				m.mu.Lock()
				if m.doneCh == doneCh {
					m.status.State = AgyAuthAwaitingCode
					m.status.AuthURL = u
					m.status.Message = "Open the Google Sign-In link below, approve access, and paste the authorization code."
					m.status.UpdatedAt = time.Now().UTC()
				}
				m.mu.Unlock()
				signalURL()
			}
		}
	}
	go scanPipe(stdout)
	go scanPipe(stderr)

	go func() {
		defer close(doneCh)
		defer cancel()
		ioWG.Wait()
		waitErr := cmd.Wait()

		m.mu.Lock()
		defer m.mu.Unlock()
		if m.doneCh != doneCh {
			return
		}
		if m.stdin != nil {
			_ = m.stdin.Close()
			m.stdin = nil
		}
		if waitErr == nil {
			m.status = AgyAuthStatus{
				State:     AgyAuthAuthenticated,
				Message:   "Antigravity CLI is authenticated and ready.",
				UpdatedAt: time.Now().UTC(),
			}
			slog.Info("agy_in_app_auth_succeeded")
			return
		}
		if m.status.State != AgyAuthError {
			m.status = AgyAuthStatus{
				State:     AgyAuthError,
				Message:   "Authentication did not complete (timed out or rejected). Start a new sign-in attempt.",
				UpdatedAt: time.Now().UTC(),
			}
		}
		slog.Warn("agy_in_app_auth_failed", "err", waitErr)
	}()

	// Wait briefly for either the OAuth URL or immediate completion.
	waitTimer := time.NewTimer(6 * time.Second)
	defer waitTimer.Stop()
	select {
	case <-urlCh:
	case <-doneCh:
	case <-waitTimer.C:
	case <-ctx.Done():
	}

	return m.Status(), nil
}

// SubmitCode pipes the Google OAuth authorization code into the running agy
// process's stdin and waits briefly for verification to finish.
func (m *AgyAuthManager) SubmitCode(ctx context.Context, rawCode string) (AgyAuthStatus, error) {
	code := strings.TrimSpace(rawCode)
	if code == "" {
		return m.Status(), errors.New("authorization code is required")
	}
	if strings.ContainsAny(code, "\r\n") {
		return m.Status(), errors.New("authorization code must be a single line")
	}

	m.mu.Lock()
	stdin := m.stdin
	doneCh := m.doneCh
	if stdin == nil || doneCh == nil || m.status.State != AgyAuthAwaitingCode {
		st := m.status
		m.mu.Unlock()
		return st, errors.New("no active Antigravity sign-in session; click Start Sign-In first")
	}
	m.status.State = AgyAuthVerifying
	m.status.Message = "Verifying authorization code with Antigravity..."
	m.status.UpdatedAt = time.Now().UTC()
	m.stdin = nil
	m.mu.Unlock()

	if _, err := io.WriteString(stdin, code+"\n"); err != nil {
		_ = stdin.Close()
		m.mu.Lock()
		isCurrent := m.doneCh == doneCh
		m.mu.Unlock()
		if isCurrent {
			return m.setError(fmt.Errorf("send code to agy: %w", err)), err
		}
		return m.Status(), err
	}
	_ = stdin.Close()

	waitTimer := time.NewTimer(15 * time.Second)
	defer waitTimer.Stop()
	select {
	case <-doneCh:
	case <-waitTimer.C:
	case <-ctx.Done():
	}
	return m.Status(), nil
}

// Close terminates any active interactive auth subprocess on server shutdown.
func (m *AgyAuthManager) Close() {
	m.stopActiveLocked()
}

func (m *AgyAuthManager) stopActiveLocked() {
	m.mu.Lock()
	cancel := m.cancel
	stdin := m.stdin
	m.cancel = nil
	m.stdin = nil
	m.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if cancel != nil {
		cancel()
	}
}

func (m *AgyAuthManager) setError(err error) AgyAuthStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status = AgyAuthStatus{
		State:     AgyAuthError,
		Message:   err.Error(),
		UpdatedAt: time.Now().UTC(),
	}
	return m.status
}

// scrubbedAgyAuthEnv removes web secrets and GEMINI_API_KEY so the interactive
// sign-in flow always authenticates Google subscription credentials.
func scrubbedAgyAuthEnv() []string {
	base := scrubbedAgyEnv()
	out := make([]string, 0, len(base))
	for _, entry := range base {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		uk := strings.ToUpper(strings.TrimSpace(k))
		if uk == "GEMINI_API_KEY" || uk == "AGY_MODEL_PROVIDER" {
			continue
		}
		out = append(out, entry)
	}
	return out
}
