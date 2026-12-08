package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAgyAuthManagerInteractiveFlow(t *testing.T) {
	tmp := t.TempDir()
	mockBin := filepath.Join(tmp, "mock-agy-auth.sh")
	script := `#!/usr/bin/env bash
set -euo pipefail
echo "Authentication required. Please visit the URL to log in:" >&2
echo "https://accounts.google.com/o/oauth2/auth?client_id=test&state=xyz" >&2
echo "Or, paste the authorization code here and press Enter:" >&2
IFS= read -r code
if [ "$code" = "valid-oauth-code-123" ]; then
  echo "OK"
  exit 0
fi
echo "invalid code" >&2
exit 1
`
	if err := os.WriteFile(mockBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock script: %v", err)
	}

	mgr := NewAgyAuthManager(mockBin)
	defer mgr.Close()

	ctx := context.Background()
	st, err := mgr.Start(ctx)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if st.State != AgyAuthAwaitingCode {
		t.Fatalf("expected awaiting_code, got %q (msg=%q)", st.State, st.Message)
	}
	if !strings.HasPrefix(st.AuthURL, "https://accounts.google.com/o/oauth2/auth?") {
		t.Fatalf("unexpected AuthURL: %q", st.AuthURL)
	}

	st, err = mgr.SubmitCode(ctx, "valid-oauth-code-123")
	if err != nil {
		t.Fatalf("SubmitCode: %v", err)
	}
	if st.State != AgyAuthAuthenticated {
		t.Fatalf("expected authenticated, got %q (msg=%q)", st.State, st.Message)
	}
}

func TestAgyAuthManagerCheckAndPreventUnnecessaryLogin(t *testing.T) {
	tmp := t.TempDir()
	marker := filepath.Join(tmp, "logged_in")
	mockBin := filepath.Join(tmp, "mock-agy-stateful.sh")
	script := `#!/usr/bin/env bash
set -euo pipefail
if [ -f "` + marker + `" ]; then
  echo "OK"
  exit 0
fi
echo "https://accounts.google.com/o/oauth2/auth?client_id=test&state=abc" >&2
IFS= read -r code || exit 1
if [ "$code" = "good-code" ]; then
  touch "` + marker + `"
  echo "OK"
  exit 0
fi
exit 1
`
	if err := os.WriteFile(mockBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock script: %v", err)
	}

	mgr := NewAgyAuthManager(mockBin)
	mgr.CheckCacheTTL = 50 * time.Millisecond
	defer mgr.Close()

	var mu sync.Mutex
	var transitions []AgyAuthState
	mgr.OnStatusChange = func(st AgyAuthStatus) {
		mu.Lock()
		transitions = append(transitions, st.State)
		mu.Unlock()
	}

	ctx := context.Background()

	// 1. Live Check while unauthenticated detects OAuth prompt and settles to idle.
	st, err := mgr.Check(ctx, true)
	if err != nil {
		t.Fatalf("Check unauthenticated: %v", err)
	}
	if st.State != AgyAuthIdle {
		t.Fatalf("expected idle when unauthenticated, got %q", st.State)
	}

	// 2. Simulate credentials now existing on disk -> Check detects authenticated.
	if err := os.WriteFile(marker, []byte("1"), 0o600); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	st, err = mgr.Check(ctx, true)
	if err != nil {
		t.Fatalf("Check authenticated: %v", err)
	}
	if st.State != AgyAuthAuthenticated {
		t.Fatalf("expected authenticated after marker, got %q", st.State)
	}

	// 3. Calling Start while already authenticated skips interactive OAuth flow.
	st, err = mgr.Start(ctx)
	if err != nil {
		t.Fatalf("Start when already authenticated: %v", err)
	}
	if st.State != AgyAuthAuthenticated {
		t.Fatalf("expected authenticated from Start, got %q", st.State)
	}
	if !strings.Contains(strings.ToLower(st.Message), "already connected") {
		t.Fatalf("expected already-connected message, got %q", st.Message)
	}

	mu.Lock()
	gotTransitions := append([]AgyAuthState(nil), transitions...)
	mu.Unlock()
	if len(gotTransitions) < 2 || gotTransitions[0] != AgyAuthIdle || gotTransitions[1] != AgyAuthAuthenticated {
		t.Fatalf("unexpected OnStatusChange transitions: %v", gotTransitions)
	}

	// 4. Canceling a caller's context during Check must NOT overwrite authenticated state.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	st, err = mgr.Check(canceledCtx, true)
	if err != nil {
		t.Fatalf("Check with canceled caller ctx: %v", err)
	}
	if st.State != AgyAuthAuthenticated {
		t.Fatalf("canceled caller ctx must not disconnect authenticated session, got %q", st.State)
	}
}

func TestAgyAuthManagerInteractiveMenuAndREPLStayOpen(t *testing.T) {
	tmp := t.TempDir()
	marker := filepath.Join(tmp, "logged_in")
	mockBin := filepath.Join(tmp, "mock-agy-v15.sh")
	script := `#!/usr/bin/env bash
set -euo pipefail
if [ "${1:-}" = "-p" ]; then
  if [ -f "` + marker + `" ]; then
    echo "OK"
    exit 0
  fi
  echo "Error: authentication required. Run 'agy' to log in, then retry." >&2
  exit 1
fi
printf '\033[?25l Welcome to the Antigravity CLI. You are currently not signed in.\r\n'
printf ' Select login method:\r\n > 1. Google OAuth\r\n   2. Use a Google Cloud project\r\n'
IFS= read -r _menu_choice
printf ' Your browser should open automatically. If not:\r\n\r\n https://accounts.google.com/o/oauth2/auth?client_id=v15&state=pty123\r\n\r\n'
printf ' authorization code...\r\n'
IFS= read -r code
code="${code//$'\r'/}"
if [ "$code" = "valid-v15-code" ]; then
  touch "` + marker + `"
  printf 'Signed in!\r\n'
  # Simulate agy interactive REPL staying open after sign-in.
  sleep 30
  exit 0
fi
exit 1
`
	if err := os.WriteFile(mockBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock v15 script: %v", err)
	}

	mgr := NewAgyAuthManager(mockBin)
	defer mgr.Close()

	ctx := context.Background()
	st, err := mgr.Start(ctx)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if st.State != AgyAuthAwaitingCode {
		t.Fatalf("expected awaiting_code, got %q (msg=%q)", st.State, st.Message)
	}
	if st.AuthURL != "https://accounts.google.com/o/oauth2/auth?client_id=v15&state=pty123" {
		t.Fatalf("unexpected AuthURL: %q", st.AuthURL)
	}

	st, err = mgr.SubmitCode(ctx, "valid-v15-code")
	if err != nil {
		t.Fatalf("SubmitCode: %v", err)
	}
	if st.State != AgyAuthAuthenticated {
		t.Fatalf("expected authenticated, got %q (msg=%q)", st.State, st.Message)
	}
}
