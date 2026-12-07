package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
