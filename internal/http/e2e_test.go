package http_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	stdhttp "net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"athena/internal/agent"
	"athena/internal/domain"
	athenahttp "athena/internal/http"
	"athena/internal/repo"
)

func writeFailingMockAgy(t *testing.T, gateFile string) string {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "mock-agy")
	script := fmt.Sprintf(`#!/bin/sh
echo "Analyzing skill delta against taxonomy..."
i=0
while [ ! -f %q ] && [ "$i" -lt 100 ]; do
  echo "Evaluating concept transfer $i..."
  sleep 0.05
  i=$((i + 1))
done
echo "simulated agy upstream failure" >&2
exit 1
`, gateFile)
	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock agy binary: %v", err)
	}
	return binPath
}

func TestAthenaEndToEndLifecycleAndPersistence(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "athena-e2e.db")
	gateFile := filepath.Join(t.TempDir(), "fail.gate")
	mockAgyBin := writeFailingMockAgy(t, gateFile)

	// Load the real skills.json taxonomy from the repository root.
	skillsPath := filepath.Join("..", "..", "skills.json")
	graph, err := domain.LoadSkillGraph(skillsPath)
	if err != nil {
		t.Fatalf("load real skills.json (%s): %v", skillsPath, err)
	}
	if len(graph.All()) == 0 {
		t.Fatalf("expected non-empty skills.json taxonomy")
	}

	dbRepo, err := repo.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open sqlite repo: %v", err)
	}
	repoClosed := false
	t.Cleanup(func() {
		if !repoClosed {
			if closeErr := dbRepo.Close(); closeErr != nil {
				t.Errorf("close initial repo: %v", closeErr)
			}
		}
	})

	broker := agent.NewBroker()
	wsRoot := filepath.Join(t.TempDir(), "workspaces")
	skillsDir := filepath.Join("..", "..", "runtime", "skills")
	runner := agent.NewRunner(wsRoot, skillsDir, mockAgyBin, 10*time.Second, broker)
	appSrv := athenahttp.NewServer(dbRepo, graph, runner, broker, mockAgyBin)
	ts := httptest.NewServer(appSrv)
	serverClosed := false
	t.Cleanup(func() {
		if !serverClosed {
			ts.Close()
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := appSrv.Shutdown(shutdownCtx); err != nil {
				t.Errorf("shutdown app server: %v", err)
			}
		}
	})

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New: %v", err)
	}
	client := ts.Client()
	client.Jar = jar

	// 1. GET /healthz -> 200 OK
	healthResp, err := client.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	healthBody, err := io.ReadAll(healthResp.Body)
	_ = healthResp.Body.Close()
	if err != nil {
		t.Fatalf("read /healthz body: %v", err)
	}
	if healthResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("GET /healthz: expected 200, got %d: %s", healthResp.StatusCode, string(healthBody))
	}
	var healthPayload map[string]string
	if err := json.Unmarshal(healthBody, &healthPayload); err != nil {
		t.Fatalf("decode /healthz json: %v", err)
	}
	if healthPayload["status"] != "ok" || healthPayload["db"] != "ok" || healthPayload["agy"] != "ok" {
		t.Fatalf("unexpected /healthz payload: %+v", healthPayload)
	}

	// 1b. Unauthenticated GET / redirects to /login, then POST /auth/demo signs in via JWT cookie.
	noRedirect := &stdhttp.Client{
		CheckRedirect: func(*stdhttp.Request, []*stdhttp.Request) error { return stdhttp.ErrUseLastResponse },
	}
	anonResp, err := noRedirect.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("unauthenticated GET /: %v", err)
	}
	_ = anonResp.Body.Close()
	if anonResp.StatusCode != stdhttp.StatusSeeOther || anonResp.Header.Get("Location") != "/login" {
		t.Fatalf("unauthenticated GET /: expected 303 -> /login, got %d %q", anonResp.StatusCode, anonResp.Header.Get("Location"))
	}
	loginResp, err := client.PostForm(ts.URL+"/auth/demo", url.Values{
		"name":  {"Ada Lovelace"},
		"email": {"ada@athena.dev"},
	})
	if err != nil {
		t.Fatalf("POST /auth/demo: %v", err)
	}
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST /auth/demo -> GET /: expected 200, got %d", loginResp.StatusCode)
	}

	// 2. GET / -> Onboarding page contains skills from skills.json
	onboardResp, err := client.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	onboardBytes, err := io.ReadAll(onboardResp.Body)
	_ = onboardResp.Body.Close()
	if err != nil {
		t.Fatalf("read GET / body: %v", err)
	}
	if onboardResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("GET /: expected 200, got %d", onboardResp.StatusCode)
	}
	onboardHTML := string(onboardBytes)
	for _, skillName := range []string{"Python", "JavaScript", "PostgreSQL", "Kubernetes"} {
		if !strings.Contains(onboardHTML, skillName) {
			t.Fatalf("GET / onboarding page missing skill %q from skills.json", skillName)
		}
	}

	// 3. POST /api/paths/generate + GET /api/jobs/{id}/stream with failing mock agy binary
	genForm := url.Values{
		"current_stack": {"Python", "JavaScript"},
		"custom_stack":  {"FastAPI"},
		"experience":    {"Senior Engineer (5+ yrs)"},
		"target_goal":   {"Production TypeScript and Node.js with Kubernetes"},
		"target_docs":   {"https://kubernetes.io/docs/"},
	}
	genResp, err := client.PostForm(ts.URL+"/api/paths/generate", genForm)
	if err != nil {
		t.Fatalf("POST /api/paths/generate: %v", err)
	}
	genBytes, err := io.ReadAll(genResp.Body)
	_ = genResp.Body.Close()
	if err != nil {
		t.Fatalf("read generate response: %v", err)
	}
	if genResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST /api/paths/generate: expected 200, got %d: %s", genResp.StatusCode, string(genBytes))
	}

	reJob := regexp.MustCompile(`/api/jobs/(job-[a-f0-9]+)/stream`)
	matches := reJob.FindStringSubmatch(string(genBytes))
	if len(matches) != 2 {
		t.Fatalf("missing sse-connect job ID in generate response:\n%s", string(genBytes))
	}
	pathID := matches[1]

	streamCtx, cancelStream := context.WithTimeout(ctx, 15*time.Second)
	defer cancelStream()
	streamReq, err := stdhttp.NewRequestWithContext(streamCtx, stdhttp.MethodGet, ts.URL+"/api/jobs/"+pathID+"/stream", nil)
	if err != nil {
		t.Fatalf("create SSE request: %v", err)
	}
	streamResp, err := client.Do(streamReq)
	if err != nil {
		t.Fatalf("GET /api/jobs/%s/stream: %v", pathID, err)
	}

	// Trigger the mock agy binary to fail now that the SSE client is subscribed and streaming.
	if err := os.WriteFile(gateFile, []byte("fail"), 0o600); err != nil {
		_ = streamResp.Body.Close()
		t.Fatalf("write gate file: %v", err)
	}

	var sseBuf strings.Builder
	scanner := bufio.NewScanner(streamResp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		sseBuf.WriteString(scanner.Text())
		sseBuf.WriteByte('\n')
	}
	_ = streamResp.Body.Close()
	if err := scanner.Err(); err != nil {
		t.Fatalf("read SSE stream: %v", err)
	}

	sseOutput := sseBuf.String()
	for _, want := range []string{
		"event: thought",
		"event: error",
		"event: artifact",
		"Skill Gap Analysis",
		"Capstone Project",
		"event: done",
		"/dashboard/" + pathID,
	} {
		if !strings.Contains(sseOutput, want) {
			t.Fatalf("SSE stream missing %q;\nfull stream:\n%s", want, sseOutput)
		}
	}

	// Verify persisted LearningPath and GapAnalysis in SQLite.
	persistedPath, err := dbRepo.GetPath(ctx, pathID)
	if err != nil {
		t.Fatalf("GetPath(%s) after SSE done: %v", pathID, err)
	}
	if len(persistedPath.Steps) < 2 {
		t.Fatalf("expected at least 2 fallback learning steps, got %d", len(persistedPath.Steps))
	}
	profileID := persistedPath.ProfileID
	if profileID == "" {
		t.Fatalf("expected non-empty profile ID on persisted learning path")
	}
	persistedGaps, err := dbRepo.GetGapAnalysis(ctx, profileID)
	if err != nil {
		t.Fatalf("GetGapAnalysis(%s) after SSE done: %v", profileID, err)
	}
	if len(persistedGaps.Items) == 0 {
		t.Fatalf("expected non-empty persisted GapAnalysis items")
	}

	// 4. GET /dashboard/{path_id} -> renders capstone, gap summary, and 20-min pre-standup steps
	dashResp, err := client.Get(ts.URL + "/dashboard/" + pathID)
	if err != nil {
		t.Fatalf("GET /dashboard/%s: %v", pathID, err)
	}
	dashBytes, err := io.ReadAll(dashResp.Body)
	_ = dashResp.Body.Close()
	if err != nil {
		t.Fatalf("read dashboard body: %v", err)
	}
	if dashResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("GET /dashboard/%s: expected 200, got %d", pathID, dashResp.StatusCode)
	}
	dashHTML := string(dashBytes)
	preStandup := domain.NextPreStandupSteps(persistedPath, 20)
	if len(preStandup) == 0 {
		t.Fatalf("expected at least one 20-min pre-standup step")
	}
	for _, want := range []string{
		persistedPath.CapstoneProject,
		"Skill Gap Analysis",
		"Pre-Standup Focus",
		"Next 20-Minute Sprint Queue",
		preStandup[0].Title,
	} {
		if !strings.Contains(dashHTML, want) {
			t.Fatalf("dashboard HTML missing %q", want)
		}
	}

	// 5. POST /api/profiles/{profile_id}/gaps + DELETE /api/profiles/{profile_id}/gaps?concept=...
	addGapResp, err := client.PostForm(ts.URL+"/api/profiles/"+profileID+"/gaps", url.Values{
		"concept":     {"Helm Charts"},
		"status":      {"learn"},
		"mapped_from": {""},
		"reason":      {"Package Kubernetes manifests for staging deployments."},
	})
	if err != nil {
		t.Fatalf("POST add gap skill: %v", err)
	}
	addGapBytes, _ := io.ReadAll(addGapResp.Body)
	_ = addGapResp.Body.Close()
	if addGapResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST add gap skill: expected 200, got %d: %s", addGapResp.StatusCode, string(addGapBytes))
	}
	if !strings.Contains(string(addGapBytes), "Helm Charts") {
		t.Fatalf("add gap response missing added concept 'Helm Charts'")
	}

	delReq, err := stdhttp.NewRequestWithContext(
		ctx,
		stdhttp.MethodDelete,
		ts.URL+"/api/profiles/"+profileID+"/gaps?concept="+url.QueryEscape("Helm Charts"),
		nil,
	)
	if err != nil {
		t.Fatalf("create DELETE gap request: %v", err)
	}
	delResp, err := client.Do(delReq)
	if err != nil {
		t.Fatalf("DELETE gap skill: %v", err)
	}
	delBytes, _ := io.ReadAll(delResp.Body)
	_ = delResp.Body.Close()
	if delResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("DELETE gap skill: expected 200, got %d: %s", delResp.StatusCode, string(delBytes))
	}
	if strings.Contains(string(delBytes), ">Helm Charts<") {
		t.Fatalf("removed concept 'Helm Charts' still rendered in GapSummaryCard")
	}

	// Add a second manual gap skill that remains persisted to verify restart survival.
	keepGapResp, err := client.PostForm(ts.URL+"/api/profiles/"+profileID+"/gaps", url.Values{
		"concept": {"eBPF Tracing"},
		"status":  {"learn"},
		"reason":  {"Kernel-level observability for production pods."},
	})
	if err != nil {
		t.Fatalf("POST keep gap skill: %v", err)
	}
	_, _ = io.ReadAll(keepGapResp.Body)
	_ = keepGapResp.Body.Close()
	if keepGapResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST keep gap skill: expected 200, got %d", keepGapResp.StatusCode)
	}

	// 6. POST /api/paths/{id}/reorder -> Mentor Debate pushback, then force=true applies reorder
	step1ID := persistedPath.Steps[0].ID
	step2ID := persistedPath.Steps[1].ID

	debateResp, err := client.PostForm(ts.URL+"/api/paths/"+pathID+"/reorder", url.Values{
		"step_id":   {step2ID},
		"direction": {"up"},
	})
	if err != nil {
		t.Fatalf("POST reorder (debate): %v", err)
	}
	debateBytes, _ := io.ReadAll(debateResp.Body)
	_ = debateResp.Body.Close()
	if debateResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST reorder (debate): expected 200, got %d: %s", debateResp.StatusCode, string(debateBytes))
	}
	debateHTML := string(debateBytes)
	if !strings.Contains(debateHTML, "Pushback") || !strings.Contains(debateHTML, `name="force" value="true"`) {
		t.Fatalf("expected Mentor Debate pushback drawer with force override, got:\n%s", debateHTML)
	}

	proposedOrder := make([]string, len(persistedPath.Steps))
	for i, s := range persistedPath.Steps {
		proposedOrder[i] = s.ID
	}
	proposedOrder[0], proposedOrder[1] = proposedOrder[1], proposedOrder[0]

	forceResp, err := client.PostForm(ts.URL+"/api/paths/"+pathID+"/reorder", url.Values{
		"order": {strings.Join(proposedOrder, ",")},
		"force": {"true"},
	})
	if err != nil {
		t.Fatalf("POST reorder (force): %v", err)
	}
	forceBytes, _ := io.ReadAll(forceResp.Body)
	_ = forceResp.Body.Close()
	if forceResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST reorder (force): expected 200, got %d: %s", forceResp.StatusCode, string(forceBytes))
	}
	if forceResp.Header.Get("HX-Retarget") != "#learning-timeline" {
		t.Fatalf("expected HX-Retarget=#learning-timeline on forced reorder, got %q", forceResp.Header.Get("HX-Retarget"))
	}

	reorderedPath, err := dbRepo.GetPath(ctx, pathID)
	if err != nil {
		t.Fatalf("GetPath after forced reorder: %v", err)
	}
	if reorderedPath.Steps[0].ID != step2ID || reorderedPath.Steps[1].ID != step1ID {
		t.Fatalf("expected [%s, %s] after forced reorder, got [%s, %s]",
			step2ID, step1ID, reorderedPath.Steps[0].ID, reorderedPath.Steps[1].ID)
	}

	// Complete the newly first step (step2ID) so step1ID unlocks under strict sequential gating.
	completeStep2Resp, err := client.PostForm(ts.URL+"/api/paths/"+pathID+"/steps/"+step2ID+"/status", url.Values{
		"status": {string(domain.StepCompleted)},
	})
	if err != nil {
		t.Fatalf("POST complete step2: %v", err)
	}
	_ = completeStep2Resp.Body.Close()
	if completeStep2Resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST complete step2: expected 200, got %d", completeStep2Resp.StatusCode)
	}

	// 7. POST /api/paths/{id}/steps/{step_id}/verify -> skill tester / Feynman check
	failVerifyResp, err := client.PostForm(ts.URL+"/api/paths/"+pathID+"/steps/"+step1ID+"/verify", url.Values{
		"answer": {"too short"},
	})
	if err != nil {
		t.Fatalf("POST verify (fail): %v", err)
	}
	failVerifyBytes, _ := io.ReadAll(failVerifyResp.Body)
	_ = failVerifyResp.Body.Close()
	if failVerifyResp.StatusCode != stdhttp.StatusOK || !strings.Contains(string(failVerifyBytes), "Fail") {
		t.Fatalf("expected 200 Fail skill test card, got %d: %s", failVerifyResp.StatusCode, string(failVerifyBytes))
	}

	passVerifyResp, err := client.PostForm(ts.URL+"/api/paths/"+pathID+"/steps/"+step1ID+"/verify", url.Values{
		"answer": {"TypeScript adds static structural types on top of JavaScript so interface mismatches are caught at compile time before production deployment."},
	})
	if err != nil {
		t.Fatalf("POST verify (pass): %v", err)
	}
	passVerifyBytes, _ := io.ReadAll(passVerifyResp.Body)
	_ = passVerifyResp.Body.Close()
	if passVerifyResp.StatusCode != stdhttp.StatusOK || !strings.Contains(string(passVerifyBytes), "Passed") {
		t.Fatalf("expected 200 Passed skill test card, got %d: %s", passVerifyResp.StatusCode, string(passVerifyBytes))
	}

	// 8. POST /api/paths/{id}/recalibrate (missed_days=3) -> guilt-free recalibration inserts refresh step
	recalResp, err := client.PostForm(ts.URL+"/api/paths/"+pathID+"/recalibrate", url.Values{
		"missed_days": {"3"},
	})
	if err != nil {
		t.Fatalf("POST recalibrate: %v", err)
	}
	recalBytes, _ := io.ReadAll(recalResp.Body)
	_ = recalResp.Body.Close()
	if recalResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST recalibrate: expected 200, got %d: %s", recalResp.StatusCode, string(recalBytes))
	}
	if !strings.Contains(string(recalBytes), "5-Minute Mental Model Refresh") {
		t.Fatalf("expected recalibrated timeline to include 5-Minute Mental Model Refresh")
	}

	// 9. POST /api/paths/{id}/steps/{step_id}/friction -> friction log + unblock hint on the active step
	recalPath, err := dbRepo.GetPath(ctx, pathID)
	if err != nil || len(recalPath.Steps) == 0 {
		t.Fatalf("GetPath after recalibrate: %v", err)
	}
	const blockerText = "Ingress controller returns 503 when readinessProbe targets wrong containerPort"
	fricResp, err := client.PostForm(ts.URL+"/api/paths/"+pathID+"/steps/"+recalPath.Steps[0].ID+"/friction", url.Values{
		"blocker": {blockerText},
	})
	if err != nil {
		t.Fatalf("POST friction: %v", err)
	}
	fricBytes, _ := io.ReadAll(fricResp.Body)
	_ = fricResp.Body.Close()
	if fricResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST friction: expected 200, got %d: %s", fricResp.StatusCode, string(fricBytes))
	}
	fricHTML := string(fricBytes)
	if !strings.Contains(fricHTML, blockerText) || !strings.Contains(fricHTML, "Athena Hint:") {
		t.Fatalf("expected friction list with blocker and Athena Hint, got:\n%s", fricHTML)
	}

	// 10. Close server & repo, then re-open SQLite from the same dbPath to verify restart persistence.
	ts.Close()
	shutdownCtx, cancelShutdown := context.WithTimeout(ctx, 5*time.Second)
	defer cancelShutdown()
	if err := appSrv.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("shutdown initial server: %v", err)
	}
	serverClosed = true

	if err := dbRepo.Close(); err != nil {
		t.Fatalf("close initial sqlite repo: %v", err)
	}
	repoClosed = true

	reopenedRepo, err := repo.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("re-open sqlite repo from %s: %v", dbPath, err)
	}
	defer func() {
		if err := reopenedRepo.Close(); err != nil {
			t.Errorf("close reopened repo: %v", err)
		}
	}()

	survivedPath, err := reopenedRepo.GetPath(ctx, pathID)
	if err != nil {
		t.Fatalf("GetPath after restart: %v", err)
	}
	if survivedPath.CapstoneProject != persistedPath.CapstoneProject {
		t.Fatalf("capstone mismatch after restart: got %q, want %q", survivedPath.CapstoneProject, persistedPath.CapstoneProject)
	}
	hasRefreshStep := false
	for _, s := range survivedPath.Steps {
		if strings.Contains(s.Title, "5-Minute Mental Model Refresh") {
			hasRefreshStep = true
			break
		}
	}
	if !hasRefreshStep {
		t.Fatalf("recalibrated refresh step did not survive SQLite restart")
	}

	survivedGaps, err := reopenedRepo.GetGapAnalysis(ctx, profileID)
	if err != nil {
		t.Fatalf("GetGapAnalysis after restart: %v", err)
	}
	hasKeptGap := false
	hasRemovedGap := false
	for _, item := range survivedGaps.Items {
		if item.Concept == "eBPF Tracing" {
			hasKeptGap = true
		}
		if item.Concept == "Helm Charts" {
			hasRemovedGap = true
		}
	}
	if !hasKeptGap || hasRemovedGap {
		t.Fatalf("gap mutations did not survive restart cleanly (hasKeptGap=%v, hasRemovedGap=%v)", hasKeptGap, hasRemovedGap)
	}

	survivedLogs, err := reopenedRepo.ListFrictionLogs(ctx, pathID)
	if err != nil {
		t.Fatalf("ListFrictionLogs after restart: %v", err)
	}
	if len(survivedLogs) != 1 || survivedLogs[0].Blocker != blockerText || survivedLogs[0].Hint == "" {
		t.Fatalf("friction logs did not survive restart: %+v", survivedLogs)
	}

	// Verify a freshly started server backed by the reopened repo serves the persisted dashboard.
	restartedSrv := athenahttp.NewServer(reopenedRepo, graph, runner, agent.NewBroker(), mockAgyBin)
	restartedTS := httptest.NewServer(restartedSrv)
	defer restartedTS.Close()

	restartedJar, _ := cookiejar.New(nil)
	restartedClient := restartedTS.Client()
	restartedClient.Jar = restartedJar
	reLoginResp, err := restartedClient.PostForm(restartedTS.URL+"/auth/demo", url.Values{
		"name":  {"Ada Lovelace"},
		"email": {"ada@athena.dev"},
	})
	if err != nil {
		t.Fatalf("POST /auth/demo after restart: %v", err)
	}
	_ = reLoginResp.Body.Close()

	restartedDashResp, err := restartedClient.Get(restartedTS.URL + "/dashboard/" + pathID)
	if err != nil {
		t.Fatalf("GET /dashboard/%s after restart: %v", pathID, err)
	}
	restartedDashBytes, _ := io.ReadAll(restartedDashResp.Body)
	_ = restartedDashResp.Body.Close()
	if restartedDashResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("GET /dashboard/%s after restart: expected 200, got %d", pathID, restartedDashResp.StatusCode)
	}
	restartedHTML := string(restartedDashBytes)
	for _, want := range []string{
		survivedPath.CapstoneProject,
		"eBPF Tracing",
		"5-Minute Mental Model Refresh",
		blockerText,
	} {
		if !strings.Contains(restartedHTML, want) {
			t.Fatalf("restarted dashboard missing persisted content %q", want)
		}
	}
}
