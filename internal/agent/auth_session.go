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
	"runtime"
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

var (
	oauthURLPattern = regexp.MustCompile(`https://accounts\.google\.com/o/oauth2/auth\S+`)
	ansiCSIPattern  = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
	ansiOSCPattern  = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
)

func stripANSI(s string) string {
	s = ansiOSCPattern.ReplaceAllString(s, "")
	s = ansiCSIPattern.ReplaceAllString(s, "")
	return strings.ReplaceAll(s, "\r", "")
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func buildInteractiveAuthCmd(ctx context.Context, agyBin string) (*exec.Cmd, bool) {
	if runtime.GOOS == "linux" {
		if scriptPath, err := exec.LookPath("script"); err == nil {
			inner := fmt.Sprintf("stty cols 2048 2>/dev/null; exec %s", shellSingleQuote(agyBin))
			return exec.CommandContext(ctx, scriptPath, "-qec", inner, "/dev/null"), true
		}
	}
	return exec.CommandContext(ctx, agyBin, "-p", "Reply with the single word OK"), false
}

const (
	defaultAgyAuthCheckTTL     = 15 * time.Second
	defaultAgyAuthCheckTimeout = 12 * time.Second
)

// AgyAuthManager drives an interactive `agy` Google subscription login session
// over stdin/stdout/stderr pipes so users can authenticate the container's agy
// CLI directly from Athena's web UI without using a terminal.
type AgyAuthManager struct {
	AgyBin        string
	CheckCacheTTL time.Duration
	CheckTimeout  time.Duration

	// OnStatusChange is invoked (outside internal locks) whenever authentication
	// state settles to a persistent status (authenticated, idle/disconnected, error).
	OnStatusChange func(AgyAuthStatus)

	startMu       sync.Mutex
	persistMu     sync.Mutex
	mu            sync.Mutex
	closed        bool
	closeOnce     sync.Once
	closeCh       chan struct{}
	status        AgyAuthStatus
	lastCheckedAt time.Time
	cancel        context.CancelFunc
	stdin         io.WriteCloser
	usingPTY      bool
	doneCh        chan struct{}
	urlCh         chan struct{}
}

// NewAgyAuthManager creates a manager targeting agyBin (defaults to "agy").
func NewAgyAuthManager(agyBin string) *AgyAuthManager {
	if strings.TrimSpace(agyBin) == "" {
		agyBin = defaultAgyBin
	}
	return &AgyAuthManager{
		AgyBin:        agyBin,
		CheckCacheTTL: defaultAgyAuthCheckTTL,
		CheckTimeout:  defaultAgyAuthCheckTimeout,
		closeCh:       make(chan struct{}),
		status: AgyAuthStatus{
			State:     AgyAuthIdle,
			UpdatedAt: time.Now().UTC(),
		},
	}
}

func (m *AgyAuthManager) notifyStatusChange(st AgyAuthStatus) {
	m.persistMu.Lock()
	defer m.persistMu.Unlock()
	m.mu.Lock()
	cb := m.OnStatusChange
	latest := m.status
	m.mu.Unlock()
	if cb == nil {
		return
	}
	// Always persist the latest settled state to prevent out-of-order overwrites.
	if latest.State == AgyAuthAuthenticated || latest.State == AgyAuthIdle || latest.State == AgyAuthError {
		cb(latest)
		return
	}
	cb(st)
}

// RestorePersisted seeds the manager's initial status from persisted database
// state without marking the live CLI as recently probed (so the next Check can
// still verify the container's live credentials).
func (m *AgyAuthManager) RestorePersisted(connected bool, message string, checkedAt time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.status.State == AgyAuthStarting || m.status.State == AgyAuthAwaitingCode || m.status.State == AgyAuthVerifying {
		return
	}
	ts := checkedAt.UTC()
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	if connected {
		if strings.TrimSpace(message) == "" {
			message = "Antigravity CLI is authenticated and ready."
		}
		m.status = AgyAuthStatus{
			State:     AgyAuthAuthenticated,
			Message:   message,
			UpdatedAt: ts,
		}
		return
	}
	m.status = AgyAuthStatus{
		State:     AgyAuthIdle,
		Message:   strings.TrimSpace(message),
		UpdatedAt: ts,
	}
}

// MarkDisconnected records that Antigravity CLI credentials are no longer active
// and notifies the persistence callback.
func (m *AgyAuthManager) MarkDisconnected(reason string) AgyAuthStatus {
	msg := strings.TrimSpace(reason)
	if msg == "" {
		msg = "Antigravity CLI is not connected. Sign in to enable AI activities."
	}
	now := time.Now().UTC()
	m.mu.Lock()
	m.status = AgyAuthStatus{
		State:     AgyAuthIdle,
		Message:   msg,
		UpdatedAt: now,
	}
	m.lastCheckedAt = now
	st := m.status
	m.mu.Unlock()
	m.notifyStatusChange(st)
	return st
}

// Status returns the latest AgyAuthStatus snapshot.
func (m *AgyAuthManager) Status() AgyAuthStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

func (m *AgyAuthManager) checkCacheTTL() time.Duration {
	if m.CheckCacheTTL > 0 {
		return m.CheckCacheTTL
	}
	return defaultAgyAuthCheckTTL
}

func (m *AgyAuthManager) checkTimeout() time.Duration {
	if m.CheckTimeout > 0 {
		return m.CheckTimeout
	}
	return defaultAgyAuthCheckTimeout
}

// Check verifies whether the container's `agy` CLI is currently authenticated
// without triggering an interactive OAuth prompt. If an interactive login flow
// is already in progress, it returns the active flow status untouched. When
// force is false, a recent probe within CheckCacheTTL is reused.
// The probe subprocess is decoupled from the caller's HTTP request context so
// a client disconnect or page refresh can never cancel the probe and falsely
// mark Antigravity as disconnected.
func (m *AgyAuthManager) Check(ctx context.Context, force bool) (AgyAuthStatus, error) {
	m.startMu.Lock()
	defer m.startMu.Unlock()

	m.mu.Lock()
	closed := m.closed
	st := m.status
	lastChecked := m.lastCheckedAt
	m.mu.Unlock()

	if closed {
		return st, nil
	}
	if st.State == AgyAuthStarting || st.State == AgyAuthAwaitingCode || st.State == AgyAuthVerifying {
		return st, nil
	}
	if !force && !lastChecked.IsZero() && time.Since(lastChecked) < m.checkCacheTTL() {
		return st, nil
	}

	return m.checkLocked(), nil
}

func (m *AgyAuthManager) checkLocked() AgyAuthStatus {
	probeCtx, cancel := context.WithTimeout(context.Background(), m.checkTimeout())
	defer cancel()

	// Stop the probe if the manager is shutting down.
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-m.closeCh:
			cancel()
		case <-stopWatch:
		}
	}()

	cmd := exec.CommandContext(probeCtx, m.AgyBin, "-p", "Reply with the single word OK")
	cmd.Env = scrubbedAgyAuthEnv()
	cmd.Stdin = strings.NewReader("")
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
		return m.Status()
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return m.Status()
	}
	if err := cmd.Start(); err != nil {
		return m.recordCheckResult(false, "Antigravity CLI is not connected. Sign in to enable AI activities.")
	}

	var sawOAuthMu sync.Mutex
	sawOAuth := false
	markOAuth := func() {
		sawOAuthMu.Lock()
		sawOAuth = true
		sawOAuthMu.Unlock()
		cancel()
	}

	var ioWG sync.WaitGroup
	ioWG.Add(2)
	scanProbe := func(r io.Reader) {
		defer ioWG.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			if oauthURLPattern.FindString(line) != "" {
				markOAuth()
				return
			}
		}
	}
	go scanProbe(stdout)
	go scanProbe(stderr)

	waitErr := cmd.Wait()
	ioDone := make(chan struct{})
	go func() {
		ioWG.Wait()
		close(ioDone)
	}()
	select {
	case <-ioDone:
	case <-time.After(500 * time.Millisecond):
	}

	sawOAuthMu.Lock()
	prompted := sawOAuth
	sawOAuthMu.Unlock()

	if !prompted && waitErr == nil {
		return m.recordCheckResult(true, "Antigravity CLI is authenticated and ready.")
	}
	// If the probe was canceled (server shutdown) or timed out without observing
	// an OAuth login prompt, treat it as inconclusive so we never overwrite a
	// valid authenticated state in the database.
	if !prompted && probeCtx.Err() != nil {
		slog.Warn("agy_auth_probe_inconclusive", "err", probeCtx.Err())
		return m.Status()
	}
	return m.recordCheckResult(false, "Antigravity CLI is not connected. Sign in to enable AI activities.")
}

func (m *AgyAuthManager) recordCheckResult(connected bool, message string) AgyAuthStatus {
	now := time.Now().UTC()
	state := AgyAuthIdle
	if connected {
		state = AgyAuthAuthenticated
	}
	m.mu.Lock()
	m.status = AgyAuthStatus{
		State:     state,
		Message:   message,
		UpdatedAt: now,
	}
	m.lastCheckedAt = now
	st := m.status
	m.mu.Unlock()
	m.notifyStatusChange(st)
	return st
}

// Start launches a fresh `agy` login check, captures any Google OAuth URL printed
// to stderr/stdout, and waits briefly so the caller receives either the OAuth URL
// (`awaiting_code`) or immediate completion (`authenticated` / `error`).
// If Antigravity is already authenticated, Start verifies the live session first
// and returns immediately to prevent unnecessary re-login.
func (m *AgyAuthManager) Start(ctx context.Context) (AgyAuthStatus, error) {
	m.startMu.Lock()
	defer m.startMu.Unlock()

	m.mu.Lock()
	closed := m.closed
	cur := m.status
	m.mu.Unlock()
	if closed {
		return cur, errors.New("auth manager is closed")
	}
	if cur.State == AgyAuthVerifying {
		return cur, nil
	}

	if cur.State == AgyAuthAuthenticated {
		checked := m.checkLocked()
		if checked.State == AgyAuthAuthenticated {
			m.mu.Lock()
			m.status.Message = "Already connected to Antigravity CLI — no additional sign-in needed."
			st := m.status
			m.mu.Unlock()
			return st, nil
		}
	}

	m.stopActiveLocked()

	runCtx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	cmd, usingPTY := buildInteractiveAuthCmd(runCtx, m.AgyBin)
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
	m.usingPTY = usingPTY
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

	var menuSelectOnce sync.Once
	selectGoogleOAuth := func() {
		if !usingPTY {
			return
		}
		menuSelectOnce.Do(func() {
			go func() {
				time.Sleep(150 * time.Millisecond)
				m.mu.Lock()
				w := m.stdin
				active := m.doneCh == doneCh && m.status.State == AgyAuthStarting
				m.mu.Unlock()
				if active && w != nil {
					_, _ = io.WriteString(w, "\r")
				}
			}()
		})
	}

	var ioWG sync.WaitGroup
	ioWG.Add(2)
	scanPipe := func(r io.Reader) {
		defer ioWG.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for sc.Scan() {
			line := strings.TrimSpace(stripANSI(sc.Text()))
			if line == "" {
				continue
			}
			lower := strings.ToLower(line)
			if strings.Contains(lower, "select login method") || strings.Contains(lower, "1. google oauth") {
				selectGoogleOAuth()
			}
			if u := oauthURLPattern.FindString(line); u != "" {
				u = strings.TrimRight(u, ".,;)>]\"'")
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

		now := time.Now().UTC()
		m.mu.Lock()
		if m.doneCh != doneCh {
			m.mu.Unlock()
			return
		}
		if m.stdin != nil {
			_ = m.stdin.Close()
			m.stdin = nil
		}
		var finalStatus AgyAuthStatus
		if waitErr == nil {
			m.status = AgyAuthStatus{
				State:     AgyAuthAuthenticated,
				Message:   "Antigravity CLI is authenticated and ready.",
				UpdatedAt: now,
			}
			m.lastCheckedAt = now
			finalStatus = m.status
			m.mu.Unlock()
			m.notifyStatusChange(finalStatus)
			slog.Info("agy_in_app_auth_succeeded")
			return
		}
		if m.status.State != AgyAuthError {
			m.status = AgyAuthStatus{
				State:     AgyAuthError,
				Message:   "Authentication did not complete (timed out or rejected). Start a new sign-in attempt.",
				UpdatedAt: now,
			}
		}
		m.lastCheckedAt = now
		finalStatus = m.status
		m.mu.Unlock()
		m.notifyStatusChange(finalStatus)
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
	usingPTY := m.usingPTY
	if stdin == nil || doneCh == nil || m.status.State != AgyAuthAwaitingCode {
		st := m.status
		m.mu.Unlock()
		return st, errors.New("no active Antigravity sign-in session; click Start Sign-In first")
	}
	m.status.State = AgyAuthVerifying
	m.status.Message = "Verifying authorization code with Antigravity..."
	m.status.UpdatedAt = time.Now().UTC()
	if !usingPTY {
		m.stdin = nil
	}
	m.mu.Unlock()

	eol := "\n"
	if usingPTY {
		eol = "\r"
	}
	if _, err := io.WriteString(stdin, code+eol); err != nil {
		_ = stdin.Close()
		m.mu.Lock()
		isCurrent := m.doneCh == doneCh
		m.mu.Unlock()
		if isCurrent {
			return m.setError(fmt.Errorf("send code to agy: %w", err)), err
		}
		return m.Status(), err
	}
	if !usingPTY {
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

	// In PTY interactive mode (agy v1.5+), agy stays open in its REPL after
	// saving credentials rather than exiting 0. Poll the live CLI probe until
	// credentials are verified or the process exits.
	deadline := time.NewTimer(18 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-doneCh:
			return m.Status(), nil
		case <-ctx.Done():
			return m.Status(), nil
		case <-deadline.C:
			m.stopActiveLocked()
			return m.setError(errors.New("Authentication did not complete in time. Start a new sign-in attempt.")), nil
		case <-ticker.C:
			if m.probeAuthenticated(ctx) {
				m.stopActiveLocked()
				return m.recordCheckResult(true, "Antigravity CLI is authenticated and ready."), nil
			}
		}
	}
}

func (m *AgyAuthManager) probeAuthenticated(ctx context.Context) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, m.AgyBin, "-p", "Reply with the single word OK")
	cmd.Env = scrubbedAgyAuthEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return false
	}
	return oauthURLPattern.FindString(stripANSI(string(out))) == ""
}

// Close terminates any active interactive auth subprocess on server shutdown
// and waits briefly for the background wait goroutine to finish before returning.
func (m *AgyAuthManager) Close() {
	// Signal closure and cancel any active subprocess BEFORE acquiring startMu
	// so an in-flight Start() call blocked on closeCh or subprocess I/O unblocks immediately.
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.closeOnce.Do(func() {
		if m.closeCh != nil {
			close(m.closeCh)
		}
	})
	m.stopActiveLocked()

	m.startMu.Lock()
	m.mu.Lock()
	doneCh := m.doneCh
	m.mu.Unlock()
	m.stopActiveLocked()
	m.startMu.Unlock()

	if doneCh != nil {
		select {
		case <-doneCh:
		case <-time.After(2 * time.Second):
		}
	}
}

func (m *AgyAuthManager) stopActiveLocked() {
	m.mu.Lock()
	cancel := m.cancel
	stdin := m.stdin
	m.cancel = nil
	m.stdin = nil
	m.usingPTY = false
	m.doneCh = nil
	m.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if cancel != nil {
		cancel()
	}
}

func (m *AgyAuthManager) setError(err error) AgyAuthStatus {
	now := time.Now().UTC()
	m.mu.Lock()
	m.status = AgyAuthStatus{
		State:     AgyAuthError,
		Message:   err.Error(),
		UpdatedAt: now,
	}
	m.lastCheckedAt = now
	st := m.status
	m.mu.Unlock()
	m.notifyStatusChange(st)
	return st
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
