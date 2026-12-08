package http_test

import (
	"context"
	stdhttp "net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeStatefulMockAgy(t *testing.T, initiallyLoggedIn bool) (string, string) {
	t.Helper()
	tmp := t.TempDir()
	marker := filepath.Join(tmp, "logged_in")
	if initiallyLoggedIn {
		if err := os.WriteFile(marker, []byte("1"), 0o600); err != nil {
			t.Fatalf("write initial marker: %v", err)
		}
	}
	mockBin := filepath.Join(tmp, "mock-agy-stateful.sh")
	script := `#!/bin/sh
if [ -f "` + marker + `" ]; then
  echo "OK"
  exit 0
fi
echo "https://accounts.google.com/o/oauth2/auth?client_id=test&state=xyz" >&2
read -r code || exit 1
if [ "$code" = "valid-code-123" ]; then
  touch "` + marker + `"
  echo "OK"
  exit 0
fi
exit 1
`
	if err := os.WriteFile(mockBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock agy: %v", err)
	}
	return mockBin, marker
}

func TestNewUserLoginRedirectsToAntigravitySetupThenModelSelection(t *testing.T) {
	mockBin, _ := writeStatefulMockAgy(t, false)
	env := newTestEnv(t, mockBin)
	env.server.SetRequireAgyAuth(true)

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

	// 3. GET /settings/agy-auth?onboarding=1 checks live status and renders the single unified card with Step 2 locked.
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
		`id="agy-unified-card"`,
		`data-agy-connected="false"`,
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
	// Verify DB recorded disconnected state.
	rec, found, err := env.repo.GetAgyAuthState(context.Background())
	if err != nil || !found || rec.Connected {
		t.Fatalf("expected DB agy auth connected=false, got found=%v connected=%v err=%v", found, rec.Connected, err)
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

	// 5. Start interactive OAuth sign-in, then submit the authorization code to unlock Step 2 inside the single unified card.
	startReq := httptest.NewRequest(stdhttp.MethodPost, "/api/agy-auth/start?onboarding=1", nil)
	startReq.AddCookie(newUserCookie)
	startRec := httptest.NewRecorder()
	env.server.ServeHTTP(startRec, startReq)
	if startRec.Code != stdhttp.StatusOK {
		t.Fatalf("POST /api/agy-auth/start?onboarding=1: expected 200, got %d", startRec.Code)
	}
	if !strings.Contains(startRec.Body.String(), "Open Google Sign-In") {
		t.Fatalf("expected OAuth prompt after start, got:\n%s", startRec.Body.String())
	}

	codeForm := url.Values{"code": {"valid-code-123"}, "onboarding": {"1"}}
	codeReq := httptest.NewRequest(stdhttp.MethodPost, "/api/agy-auth/code?onboarding=1", strings.NewReader(codeForm.Encode()))
	codeReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	codeReq.AddCookie(newUserCookie)
	codeRec := httptest.NewRecorder()
	env.server.ServeHTTP(codeRec, codeReq)
	if codeRec.Code != stdhttp.StatusOK {
		t.Fatalf("POST /api/agy-auth/code: expected 200, got %d", codeRec.Code)
	}
	codeHTML := codeRec.Body.String()
	for _, want := range []string{
		`id="agy-unified-card"`,
		`data-agy-connected="true"`,
		`data-model-step-locked="false"`,
		"Connected",
		"Save Model &amp; Continue to Athena",
	} {
		if !strings.Contains(codeHTML, want) {
			t.Fatalf("authenticated unified card missing %q\nbody:\n%s", want, codeHTML)
		}
	}
	if strings.Contains(codeHTML, "Start Antigravity Sign-In") {
		t.Fatalf("connected unified card must NOT show Start Antigravity Sign-In button")
	}

	// Verify DB now marks Antigravity connected=true.
	rec, found, err = env.repo.GetAgyAuthState(context.Background())
	if err != nil || !found || !rec.Connected {
		t.Fatalf("expected DB agy auth connected=true after login, got found=%v connected=%v err=%v", found, rec.Connected, err)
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

func TestAgyAuthAlreadyConnectedPreventsUnnecessaryLogin(t *testing.T) {
	mockBin, _ := writeStatefulMockAgy(t, true)
	env := newTestEnv(t, mockBin)
	env.server.SetRequireAgyAuth(true)

	// Visiting /settings/agy-auth immediately detects active login, marks DB, and hides sign-in button.
	req := httptest.NewRequest(stdhttp.MethodGet, "/settings/agy-auth", nil)
	rec := httptest.NewRecorder()
	env.doAuth(rec, req)
	if rec.Code != stdhttp.StatusOK {
		t.Fatalf("GET /settings/agy-auth: expected 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="agy-unified-card"`,
		`data-agy-connected="true"`,
		`data-model-step-locked="false"`,
		"Connected",
		"Check Status",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("already-connected page missing %q", want)
		}
	}
	if strings.Contains(body, "Start Antigravity Sign-In") {
		t.Fatalf("already-connected page must not display Start Antigravity Sign-In")
	}

	dbRec, found, err := env.repo.GetAgyAuthState(context.Background())
	if err != nil || !found || !dbRec.Connected {
		t.Fatalf("expected DB connected=true, got found=%v connected=%v err=%v", found, dbRec.Connected, err)
	}

	// Calling POST /api/agy-auth/start while already connected should not trigger OAuth.
	startReq := httptest.NewRequest(stdhttp.MethodPost, "/api/agy-auth/start", nil)
	startReq.Header.Set("Accept", "application/json")
	startRec := httptest.NewRecorder()
	env.doAuth(startRec, startReq)
	if startRec.Code != stdhttp.StatusOK {
		t.Fatalf("POST /api/agy-auth/start when connected: expected 200, got %d", startRec.Code)
	}
	if !strings.Contains(startRec.Body.String(), `"authenticated"`) {
		t.Fatalf("expected authenticated JSON status, got: %s", startRec.Body.String())
	}
}

func TestAgyAuthGateBlocksAIActivitiesUntilLoggedIn(t *testing.T) {
	mockBin, _ := writeStatefulMockAgy(t, false)
	env := newTestEnv(t, mockBin)
	env.server.SetRequireAgyAuth(true)

	_, _, lp := seedFixture(t, env)

	// 1. While disconnected, global warning banner appears on /.
	homeReq := httptest.NewRequest(stdhttp.MethodGet, "/", nil)
	homeRec := httptest.NewRecorder()
	env.doAuth(homeRec, homeReq)
	if homeRec.Code != stdhttp.StatusOK {
		t.Fatalf("GET /: expected 200, got %d", homeRec.Code)
	}
	if !strings.Contains(homeRec.Body.String(), `data-agy-auth-banner="true"`) {
		t.Fatalf("expected global agy auth warning banner on / when disconnected")
	}

	// 2. All AI-dependent endpoints must return 403 with X-Athena-Agy-Auth-Required: 1.
	blockedEndpoints := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"generate_exam", stdhttp.MethodPost, "/api/exams/generate", "target_language=Go&experience_years=3"},
		{"generate_path", stdhttp.MethodPost, "/api/paths/generate", "target_language=Go&experience_years=3"},
		{"submit_exam", stdhttp.MethodPost, "/api/exams/exam-1/submit", ""},
		{"rerun_exam", stdhttp.MethodPost, "/api/exams/exam-1/rerun", ""},
		{"plan_from_exam", stdhttp.MethodPost, "/api/exams/exam-1/plan", ""},
		{"reorder_debate", stdhttp.MethodPost, "/api/paths/" + lp.ID + "/reorder", "order=" + lp.Steps[1].ID + "," + lp.Steps[0].ID},
		{"verify_step", stdhttp.MethodPost, "/api/paths/" + lp.ID + "/steps/" + lp.Steps[0].ID + "/verify", "answer=test"},
		{"log_friction", stdhttp.MethodPost, "/api/paths/" + lp.ID + "/steps/" + lp.Steps[0].ID + "/friction", "blocker=stuck"},
		{"kb_sync_agy", stdhttp.MethodPost, "/api/kb/sync", "language=go"},
		{"save_settings", stdhttp.MethodPost, "/api/agy-auth/settings", "model=gemini-4-neon-medium&mode=accept-edits"},
	}

	for _, tc := range blockedEndpoints {
		t.Run("blocked_"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Accept", "application/json")
			rec := httptest.NewRecorder()
			env.doAuth(rec, req)
			if rec.Code != stdhttp.StatusForbidden {
				t.Fatalf("%s %s: expected 403 when agy not logged in, got %d (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
			}
			if rec.Header().Get("X-Athena-Agy-Auth-Required") != "1" {
				t.Fatalf("%s %s: missing X-Athena-Agy-Auth-Required header", tc.method, tc.path)
			}
		})
	}

	// 2b. Non-HTMX browser form POST redirects to /settings/agy-auth?required=1 instead of returning an unstyled fragment.
	browserPost := httptest.NewRequest(stdhttp.MethodPost, "/api/exams/generate", strings.NewReader("target_language=Go&experience_years=3"))
	browserPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	browserRec := httptest.NewRecorder()
	env.doAuth(browserRec, browserPost)
	if browserRec.Code != stdhttp.StatusSeeOther || browserRec.Header().Get("Location") != "/settings/agy-auth?required=1" {
		t.Fatalf("browser form POST while disconnected: expected 303 -> /settings/agy-auth?required=1, got %d %q", browserRec.Code, browserRec.Header().Get("Location"))
	}

	// 2c. HTMX POST returns 403 with AgyAuthRequiredBanner and X-Athena-Agy-Auth-Required: 1.
	htmxPost := httptest.NewRequest(stdhttp.MethodPost, "/api/exams/generate", strings.NewReader("target_language=Go&experience_years=3"))
	htmxPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	htmxPost.Header.Set("HX-Request", "true")
	htmxRec := httptest.NewRecorder()
	env.doAuth(htmxRec, htmxPost)
	if htmxRec.Code != stdhttp.StatusForbidden || !strings.Contains(htmxRec.Body.String(), `data-agy-auth-required="true"`) {
		t.Fatalf("HTMX POST while disconnected: expected 403 with AgyAuthRequiredBanner, got %d", htmxRec.Code)
	}

	// 3. Complete Antigravity login -> DB is marked connected -> AI endpoints unlock.
	startReq := httptest.NewRequest(stdhttp.MethodPost, "/api/agy-auth/start", nil)
	startRec := httptest.NewRecorder()
	env.doAuth(startRec, startReq)
	if startRec.Code != stdhttp.StatusOK {
		t.Fatalf("POST /api/agy-auth/start: expected 200, got %d", startRec.Code)
	}

	codeReq := httptest.NewRequest(stdhttp.MethodPost, "/api/agy-auth/code", strings.NewReader("code=valid-code-123"))
	codeReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	codeRec := httptest.NewRecorder()
	env.doAuth(codeRec, codeReq)
	if codeRec.Code != stdhttp.StatusOK {
		t.Fatalf("POST /api/agy-auth/code: expected 200, got %d", codeRec.Code)
	}

	// Banner should now be gone on /.
	homeReq2 := httptest.NewRequest(stdhttp.MethodGet, "/", nil)
	homeRec2 := httptest.NewRecorder()
	env.doAuth(homeRec2, homeReq2)
	if strings.Contains(homeRec2.Body.String(), `data-agy-auth-banner="true"`) {
		t.Fatalf("did not expect agy auth warning banner after login")
	}

	// Saving settings now succeeds (200).
	saveReq := httptest.NewRequest(stdhttp.MethodPost, "/api/agy-auth/settings", strings.NewReader("model=gemini-4-neon-medium&mode=accept-edits"))
	saveReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	saveReq.Header.Set("Accept", "application/json")
	saveRec := httptest.NewRecorder()
	env.doAuth(saveRec, saveReq)
	if saveRec.Code != stdhttp.StatusOK {
		t.Fatalf("POST /api/agy-auth/settings after login: expected 200, got %d (body=%s)", saveRec.Code, saveRec.Body.String())
	}

	// Generating an exam is no longer blocked by the agy auth gate (returns 202 Accepted for JSON).
	examReq := httptest.NewRequest(stdhttp.MethodPost, "/api/exams/generate", strings.NewReader(`{"target_language":"Go","current_stack":["Python"],"experience_years":5}`))
	examReq.Header.Set("Content-Type", "application/json")
	examReq.Header.Set("Accept", "application/json")
	examRec := httptest.NewRecorder()
	env.doAuth(examRec, examReq)
	if examRec.Code != stdhttp.StatusAccepted {
		t.Fatalf("POST /api/exams/generate after login: expected 202, got %d (body=%s)", examRec.Code, examRec.Body.String())
	}
}

func TestAPIKeyModeDoesNotBlockAIActivities(t *testing.T) {
	mockBin, _ := writeStatefulMockAgy(t, false)
	env := newTestEnv(t, mockBin)
	env.runner.DisableFallback = true
	env.server.SetAuth(nil, "api_key")

	// Even without Google subscription OAuth login, api_key mode keeps settings unlocked and AI endpoints open.
	saveReq := httptest.NewRequest(stdhttp.MethodPost, "/api/agy-auth/settings", strings.NewReader("model=gemini-4-neon-medium&mode=accept-edits"))
	saveReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	saveReq.Header.Set("Accept", "application/json")
	saveRec := httptest.NewRecorder()
	env.doAuth(saveRec, saveReq)
	if saveRec.Code != stdhttp.StatusOK {
		t.Fatalf("POST /api/agy-auth/settings in api_key mode: expected 200, got %d (body=%s)", saveRec.Code, saveRec.Body.String())
	}
}

func TestDefaultFallbackSavesLabeledActionableRoadmapOnAgyFailure(t *testing.T) {
	tmp := t.TempDir()
	failingBin := filepath.Join(tmp, "failing-agy.sh")
	if err := os.WriteFile(failingBin, []byte("#!/bin/sh\necho 'simulated agy failure' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("write failing agy: %v", err)
	}

	env := newTestEnv(t, failingBin)
	// Default server configuration has DisableFallback == false (resilient UX).
	if env.runner.DisableFallback {
		t.Fatalf("expected default runner.DisableFallback == false")
	}

	form := url.Values{
		"current_stack":   {"Python", "Docker"},
		"experience":      {"Senior Engineer (5+ yrs)"},
		"target_language": {"Go"},
		"target_goal":     {"Production Go HTTP service"},
	}
	genReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/generate", strings.NewReader(form.Encode()))
	genReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	genRec := httptest.NewRecorder()
	env.doAuth(genRec, genReq)
	if genRec.Code != stdhttp.StatusOK {
		t.Fatalf("POST /api/paths/generate: expected 200, got %d (body=%s)", genRec.Code, genRec.Body.String())
	}

	// Extract job/path ID from SSE panel markup.
	body := genRec.Body.String()
	const prefix = "/api/jobs/"
	startIdx := strings.Index(body, prefix)
	if startIdx < 0 {
		t.Fatalf("expected SSE stream URL in response body, got: %s", body)
	}
	rest := body[startIdx+len(prefix):]
	endIdx := strings.Index(rest, "/stream")
	if endIdx <= 0 {
		t.Fatalf("could not parse job ID from SSE URL: %s", rest)
	}
	jobID := rest[:endIdx]

	// Consume SSE stream until completion.
	streamReq := httptest.NewRequest(stdhttp.MethodGet, "/api/jobs/"+jobID+"/stream", nil)
	streamRec := httptest.NewRecorder()
	env.doAuth(streamRec, streamReq)
	if streamRec.Code != stdhttp.StatusOK {
		t.Fatalf("GET /api/jobs/%s/stream: expected 200, got %d", jobID, streamRec.Code)
	}
	if !strings.Contains(streamRec.Body.String(), "event: done") {
		t.Fatalf("expected SSE stream to emit event: done, got: %s", streamRec.Body.String())
	}

	// Dashboard must load the persisted fallback roadmap with a clear fallback notice banner.
	dashReq := httptest.NewRequest(stdhttp.MethodGet, "/dashboard/"+jobID, nil)
	dashRec := httptest.NewRecorder()
	env.doAuth(dashRec, dashReq)
	if dashRec.Code != stdhttp.StatusOK {
		t.Fatalf("GET /dashboard/%s: expected 200, got %d", jobID, dashRec.Code)
	}
	dashHTML := dashRec.Body.String()
	if !strings.Contains(dashHTML, "Generated with deterministic fallback because the agy runtime was unavailable.") {
		t.Fatalf("expected fallback notice banner on dashboard")
	}
	if !strings.Contains(dashHTML, "Mark Complete") {
		t.Fatalf("expected actionable roadmap controls on fallback dashboard")
	}

	// Confirm the roadmap is persisted in SQLite and Step 1 can be completed to unlock Step 2.
	lp, err := env.repo.GetPath(context.Background(), jobID)
	if err != nil {
		t.Fatalf("expected fallback path persisted in SQLite: %v", err)
	}
	if len(lp.Steps) < 2 {
		t.Fatalf("expected at least 2 fallback steps, got %d", len(lp.Steps))
	}
	statusReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/steps/"+lp.Steps[0].ID+"/status", strings.NewReader("status=completed"))
	statusReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	statusRec := httptest.NewRecorder()
	env.doAuth(statusRec, statusReq)
	if statusRec.Code != stdhttp.StatusOK {
		t.Fatalf("completing step 1 on fallback path: expected 200, got %d (body=%s)", statusRec.Code, statusRec.Body.String())
	}
}

func TestGoogleSubscriptionOAuthWorksWithFallbackEnabled(t *testing.T) {
	mockBin, _ := writeStatefulMockAgy(t, false)
	env := newTestEnv(t, mockBin)
	env.server.SetAuth(nil, "google_subscription")

	// Even with fallback enabled (DisableFallback == false), interactive OAuth start/code must work.
	startReq := httptest.NewRequest(stdhttp.MethodPost, "/api/agy-auth/start", nil)
	startReq.Header.Set("Accept", "application/json")
	startRec := httptest.NewRecorder()
	env.doAuth(startRec, startReq)
	if startRec.Code != stdhttp.StatusOK {
		t.Fatalf("POST /api/agy-auth/start in google_subscription mode with fallback enabled: expected 200, got %d (body=%s)", startRec.Code, startRec.Body.String())
	}

	codeReq := httptest.NewRequest(stdhttp.MethodPost, "/api/agy-auth/code", strings.NewReader("code=valid-code-123"))
	codeReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	codeReq.Header.Set("Accept", "application/json")
	codeRec := httptest.NewRecorder()
	env.doAuth(codeRec, codeReq)
	if codeRec.Code != stdhttp.StatusOK {
		t.Fatalf("POST /api/agy-auth/code in google_subscription mode with fallback enabled: expected 200, got %d (body=%s)", codeRec.Code, codeRec.Body.String())
	}
}
