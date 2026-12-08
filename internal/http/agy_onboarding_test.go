package http_test

import (
	stdhttp "net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewUserLoginRedirectsToAntigravitySetupThenModelSelection(t *testing.T) {
	// Mock agy binary that succeeds immediately (simulating successful Antigravity login).
	mockBin := filepath.Join(t.TempDir(), "mock-agy-ok")
	script := "#!/bin/sh\necho OK\nexit 0\n"
	if err := os.WriteFile(mockBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock agy: %v", err)
	}

	env := newTestEnv(t, mockBin)

	// 1. Brand-new user logging in is redirected to /settings/agy-auth?onboarding=1.
	newLoginForm := url.Values{
		"name":  {"New Learner"},
		"email": {"new.learner@athena.local"},
	}
	newLoginReq := httptest.NewRequest(stdhttp.MethodPost, "/auth/demo", strings.NewReader(newLoginForm.Encode()))
	newLoginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	newLoginRec := httptest.NewRecorder()
	env.server.ServeHTTP(newLoginRec, newLoginReq)
	if newLoginRec.Code != stdhttp.StatusSeeOther {
		t.Fatalf("new user POST /auth/demo: expected 303, got %d", newLoginRec.Code)
	}
	if got := newLoginRec.Header().Get("Location"); got != "/settings/agy-auth?onboarding=1" {
		t.Fatalf("new user redirect = %q, want /settings/agy-auth?onboarding=1", got)
	}

	var newUserCookie *stdhttp.Cookie
	for _, c := range newLoginRec.Result().Cookies() {
		if c.Name == "athena_session" {
			newUserCookie = c
			break
		}
	}
	if newUserCookie == nil {
		t.Fatalf("expected session cookie for new user")
	}

	// 2. Returning user logging in again goes straight to /.
	retLoginReq := httptest.NewRequest(stdhttp.MethodPost, "/auth/demo", strings.NewReader(newLoginForm.Encode()))
	retLoginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	retLoginRec := httptest.NewRecorder()
	env.server.ServeHTTP(retLoginRec, retLoginReq)
	if retLoginRec.Code != stdhttp.StatusSeeOther || retLoginRec.Header().Get("Location") != "/" {
		t.Fatalf("returning user POST /auth/demo: expected 303 -> /, got %d %q", retLoginRec.Code, retLoginRec.Header().Get("Location"))
	}

	// 3. GET /settings/agy-auth?onboarding=1 shows Step 1 (Antigravity Sign-In) and Step 2 locked.
	pageReq := httptest.NewRequest(stdhttp.MethodGet, "/settings/agy-auth?onboarding=1", nil)
	pageReq.AddCookie(newUserCookie)
	pageRec := httptest.NewRecorder()
	env.server.ServeHTTP(pageRec, pageReq)
	if pageRec.Code != stdhttp.StatusOK {
		t.Fatalf("GET /settings/agy-auth?onboarding=1: expected 200, got %d", pageRec.Code)
	}
	pageHTML := pageRec.Body.String()
	for _, want := range []string{
		"First-Time Setup",
		"Step 1",
		"Start Antigravity Sign-In",
		"Step 2",
		`data-model-step-locked="true"`,
		"Locked Until Signed In",
	} {
		if !strings.Contains(pageHTML, want) {
			t.Fatalf("onboarding agy-auth page missing %q", want)
		}
	}

	// 4. Attempting to save model during onboarding BEFORE Antigravity auth succeeds is blocked (403).
	earlySaveForm := url.Values{
		"onboarding": {"1"},
		"model":      {"claude-sonnet-5-5-medium"},
		"mode":       {"accept-edits"},
	}
	earlySaveReq := httptest.NewRequest(stdhttp.MethodPost, "/api/agy-auth/settings", strings.NewReader(earlySaveForm.Encode()))
	earlySaveReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	earlySaveReq.AddCookie(newUserCookie)
	earlySaveRec := httptest.NewRecorder()
	env.server.ServeHTTP(earlySaveRec, earlySaveReq)
	if earlySaveRec.Code != stdhttp.StatusForbidden {
		t.Fatalf("POST /api/agy-auth/settings before agy auth: expected 403, got %d", earlySaveRec.Code)
	}

	// 5. Completing Antigravity sign-in unlocks Step 2 via HTMX OOB swap.
	startReq := httptest.NewRequest(stdhttp.MethodPost, "/api/agy-auth/start?onboarding=1", nil)
	startReq.AddCookie(newUserCookie)
	startRec := httptest.NewRecorder()
	env.server.ServeHTTP(startRec, startReq)
	if startRec.Code != stdhttp.StatusOK {
		t.Fatalf("POST /api/agy-auth/start?onboarding=1: expected 200, got %d", startRec.Code)
	}
	startHTML := startRec.Body.String()
	for _, want := range []string{
		`hx-swap-oob="innerHTML"`,
		`data-model-step-locked="false"`,
		"Save Model &amp; Continue to Athena",
	} {
		if !strings.Contains(startHTML, want) {
			t.Fatalf("authenticated agy-auth response missing %q\nbody:\n%s", want, startHTML)
		}
	}

	// 6. Now saving the chosen model persists it and redirects via HX-Redirect to /.
	saveReq := httptest.NewRequest(stdhttp.MethodPost, "/api/agy-auth/settings", strings.NewReader(earlySaveForm.Encode()))
	saveReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	saveReq.Header.Set("HX-Request", "true")
	saveReq.AddCookie(newUserCookie)
	saveRec := httptest.NewRecorder()
	env.server.ServeHTTP(saveRec, saveReq)
	if saveRec.Code != stdhttp.StatusOK || saveRec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("POST /api/agy-auth/settings after auth: expected 200 HX-Redirect=/, got %d %q", saveRec.Code, saveRec.Header().Get("HX-Redirect"))
	}
	gotModel, _, _ := env.runner.GetRuntimeSettings()
	if gotModel != "claude-sonnet-5-5-medium" {
		t.Fatalf("runner model = %q, want claude-sonnet-5-5-medium", gotModel)
	}
}
