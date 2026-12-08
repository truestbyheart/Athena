package http_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	stdhttp "net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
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

type testEnv struct {
	server     *athenahttp.Server
	repo       *repo.Repo
	graph      *domain.SkillGraph
	broker     *agent.Broker
	runner     *agent.Runner
	authCookie *stdhttp.Cookie
	userID     string
}

func (e *testEnv) doAuth(rec *httptest.ResponseRecorder, req *stdhttp.Request) {
	if e.authCookie != nil {
		req.AddCookie(e.authCookie)
	}
	e.server.ServeHTTP(rec, req)
}

func newTestEnv(t *testing.T, agyBin string) *testEnv {
	t.Helper()

	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	r, err := repo.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open test repo: %v", err)
	}

	parentBackend := 1
	graph := domain.NewSkillGraph([]domain.SkillNode{
		{ID: 1, Name: "Backend", ParentID: nil},
		{ID: 2, Name: "Python", ParentID: &parentBackend},
		{ID: 3, Name: "Go", ParentID: &parentBackend},
		{ID: 4, Name: "Concurrency", ParentID: &parentBackend},
	})

	broker := agent.NewBroker()
	wsRoot := filepath.Join(t.TempDir(), "workspaces")
	skillsDir := filepath.Join(t.TempDir(), "runtime-skills")
	runner := agent.NewRunner(wsRoot, skillsDir, agyBin, 5*time.Second, broker)
	srv := athenahttp.NewServer(r, graph, runner, broker, agyBin)

	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			t.Errorf("shutdown server: %v", err)
		}
		if err := r.Close(); err != nil {
			t.Errorf("close repo: %v", err)
		}
	})

	// Sign in a demo test user so guarded page and API routes receive a valid JWT cookie.
	loginReq := httptest.NewRequest(stdhttp.MethodPost, "/auth/demo", strings.NewReader("name=Test+Dev&email=testdev@athena.local"))
	loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginRec := httptest.NewRecorder()
	srv.ServeHTTP(loginRec, loginReq)
	var authCookie *stdhttp.Cookie
	for _, c := range loginRec.Result().Cookies() {
		if c.Name == "athena_session" {
			authCookie = c
			break
		}
	}
	if authCookie == nil {
		t.Fatalf("newTestEnv: POST /auth/demo did not set athena_session cookie (status=%d)", loginRec.Code)
	}
	testUser, err := r.GetUserByEmail(ctx, "testdev@athena.local")
	if err != nil {
		t.Fatalf("newTestEnv: load test user: %v", err)
	}

	return &testEnv{
		server:     srv,
		repo:       r,
		graph:      graph,
		broker:     broker,
		runner:     runner,
		authCookie: authCookie,
		userID:     testUser.ID,
	}
}

func seedFixture(t *testing.T, env *testEnv) (domain.SkillProfile, domain.GapAnalysis, domain.LearningPath) {
	t.Helper()
	ctx := context.Background()

	profile := domain.SkillProfile{
		ID:           "prof-1",
		UserID:       env.userID,
		CurrentStack: []string{"Python"},
		Experience:   "Senior Engineer (5+ yrs)",
		TargetGoal:   "Production Go concurrency",
	}
	if err := env.repo.SaveProfile(ctx, profile); err != nil {
		t.Fatalf("save profile: %v", err)
	}

	ga := domain.GapAnalysis{
		Items: []domain.ConceptDiff{
			{
				Concept:       "Goroutines",
				Status:        domain.ConceptStatusDiff,
				MappedFrom:    "asyncio",
				Reason:        "M:N runtime scheduler instead of single-threaded event loop.",
				EstimatedMins: 15,
			},
			{
				Concept:       "Channels",
				Status:        domain.ConceptStatusLearn,
				Reason:        "Typed synchronization primitives.",
				EstimatedMins: 20,
			},
		},
	}
	ga.RecalculateCounts()
	if err := env.repo.SaveGapAnalysis(ctx, profile.ID, ga); err != nil {
		t.Fatalf("save gap analysis: %v", err)
	}

	lp := domain.LearningPath{
		ID:              "path-1",
		ProfileID:       profile.ID,
		CapstoneProject: "Concurrent Go Worker Pool",
		Steps: []domain.LearningStep{
			{
				ID:              "step-1",
				Order:           1,
				Title:           "Goroutines and WaitGroup",
				DurationMins:    15,
				Type:            domain.StepTypeDiff,
				Prerequisites:   []string{},
				MentalModelNote: "Goroutines are multiplexed onto OS threads by the Go runtime.",
				KataPrompt:      "Spawn 3 goroutines synchronized with sync.WaitGroup.",
				FeynmanQuestion: "How do goroutines differ from OS threads?",
				Status:          domain.StepPending,
			},
			{
				ID:              "step-2",
				Order:           2,
				Title:           "Buffered Channels & Select",
				DurationMins:    20,
				Type:            domain.StepTypeKata,
				Prerequisites:   []string{"step-1"},
				MentalModelNote: "Channels communicate values safely across goroutines.",
				KataPrompt:      "Build a bounded worker pool using a buffered channel and select.",
				FeynmanQuestion: "When should you prefer a buffered channel over an unbuffered channel?",
				Status:          domain.StepPending,
			},
			{
				ID:              "step-3",
				Order:           3,
				Title:           "Independent Context Notes",
				DurationMins:    10,
				Type:            domain.StepTypeDiff,
				Prerequisites:   []string{},
				MentalModelNote: "context.Context propagates cancellation and deadlines.",
				KataPrompt:      "Pass context.WithTimeout into a worker loop.",
				FeynmanQuestion: "Why should context.Context be the first function parameter?",
				Status:          domain.StepPending,
			},
		},
	}
	lp.RecalculateTotalMins()
	if err := env.repo.SavePath(ctx, lp); err != nil {
		t.Fatalf("save path: %v", err)
	}
	return profile, ga, lp
}

func TestHealthz(t *testing.T) {
	env := newTestEnv(t, "nonexistent-agy-binary-xyz")

	req := httptest.NewRequest(stdhttp.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	env.doAuth(rec, req)

	if rec.Code != stdhttp.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode healthz json: %v", err)
	}
	if body["status"] != "ok" || body["db"] != "ok" || body["agy"] != "missing" {
		t.Fatalf("unexpected healthz payload: %+v", body)
	}

	// Closing DB should trigger 503.
	if err := env.repo.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	rec2 := httptest.NewRecorder()
	env.server.ServeHTTP(rec2, httptest.NewRequest(stdhttp.MethodGet, "/healthz", nil))
	if rec2.Code != stdhttp.StatusServiceUnavailable {
		t.Fatalf("expected 503 when DB closed, got %d", rec2.Code)
	}
}

func TestOnboardingPageAndNotFound(t *testing.T) {
	env := newTestEnv(t, "nonexistent-agy-binary-xyz")
	_, _, lp := seedFixture(t, env)

	// Once the user has a saved profile/path, GET / renders the Dashboard Hub listing their target language tracks.
	rec := httptest.NewRecorder()
	env.doAuth(rec, httptest.NewRequest(stdhttp.MethodGet, "/", nil))
	if rec.Code != stdhttp.StatusOK {
		t.Fatalf("GET / with existing track: expected 200 Dashboard Hub, got %d", rec.Code)
	}
	hubHTML := rec.Body.String()
	for _, want := range []string{"Your Target Languages", "Learn ", "/dashboard/" + lp.ID, lp.CapstoneProject} {
		if !strings.Contains(hubHTML, want) {
			t.Errorf("GET / Dashboard Hub missing %q", want)
		}
	}

	// Explicit /?new=1 opens the clean onboarding wizard without showing saved paths.
	newRec := httptest.NewRecorder()
	env.doAuth(newRec, httptest.NewRequest(stdhttp.MethodGet, "/?new=1", nil))
	if newRec.Code != stdhttp.StatusOK {
		t.Fatalf("GET /?new=1: expected 200, got %d", newRec.Code)
	}
	html := newRec.Body.String()
	for _, want := range []string{"Build Your Delta Learning Path", "Python"} {
		if !strings.Contains(html, want) {
			t.Errorf("GET /?new=1 body missing %q", want)
		}
	}
	if strings.Contains(html, "Saved Assessments") || strings.Contains(html, lp.CapstoneProject) {
		t.Errorf("GET /?new=1 should not display saved assessments/paths during onboarding")
	}

	rec404 := httptest.NewRecorder()
	env.server.ServeHTTP(rec404, httptest.NewRequest(stdhttp.MethodGet, "/nonexistent-route", nil))
	if rec404.Code != stdhttp.StatusNotFound {
		t.Fatalf("GET /nonexistent-route: expected 404, got %d", rec404.Code)
	}
}

func TestGeneratePathAndSSEFallbackStream(t *testing.T) {
	env := newTestEnv(t, "nonexistent-agy-binary-xyz")

	// 1. Validation error when target_goal is empty.
	badForm := url.Values{
		"current_stack": {"Python"},
		"experience":    {"Senior Engineer (5+ yrs)"},
	}
	badReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/generate", strings.NewReader(badForm.Encode()))
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badRec := httptest.NewRecorder()
	env.doAuth(badRec, badReq)
	if badRec.Code != stdhttp.StatusBadRequest {
		t.Fatalf("expected 400 on missing target_goal, got %d", badRec.Code)
	}
	if !strings.Contains(badRec.Body.String(), "target_goal is required") {
		t.Fatalf("expected validation error banner, got: %s", badRec.Body.String())
	}

	// 2. Valid submission with failing agy triggers deterministic fallback and streams SSE.
	ts := httptest.NewServer(env.server)
	defer ts.Close()
	jar, _ := cookiejar.New(nil)
	client := ts.Client()
	client.Jar = jar
	loginResp, err := client.PostForm(ts.URL+"/auth/demo", url.Values{
		"name":  {"Test Dev"},
		"email": {"testdev@athena.local"},
	})
	if err != nil {
		t.Fatalf("POST /auth/demo: %v", err)
	}
	_ = loginResp.Body.Close()

	form := url.Values{
		"current_stack": {"Python"},
		"custom_stack":  {"FastAPI, PostgreSQL"},
		"experience":    {"Senior Engineer (5+ yrs)"},
		"target_goal":   {"Go Concurrency"},
		"target_docs":   {"https://go.dev/doc/"},
	}
	resp, err := client.PostForm(ts.URL+"/api/paths/generate", form)
	if err != nil {
		t.Fatalf("POST /api/paths/generate: %v", err)
	}
	panelBytes, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read generate response: %v", err)
	}
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, string(panelBytes))
	}

	panelHTML := string(panelBytes)
	re := regexp.MustCompile(`/api/jobs/(job-[a-f0-9]+)/stream`)
	matches := re.FindStringSubmatch(panelHTML)
	if len(matches) != 2 {
		t.Fatalf("could not find sse-connect job ID in panel HTML: %s", panelHTML)
	}
	jobID := matches[1]

	// Connect to SSE stream.
	streamCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	streamReq, err := stdhttp.NewRequestWithContext(streamCtx, stdhttp.MethodGet, ts.URL+"/api/jobs/"+jobID+"/stream", nil)
	if err != nil {
		t.Fatalf("create sse request: %v", err)
	}
	streamResp, err := client.Do(streamReq)
	if err != nil {
		t.Fatalf("GET /api/jobs/%s/stream: %v", jobID, err)
	}
	defer func() { _ = streamResp.Body.Close() }()

	if ct := streamResp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", ct)
	}
	if cc := streamResp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("expected Cache-Control: no-cache, got %q", cc)
	}
	if xab := streamResp.Header.Get("X-Accel-Buffering"); xab != "no" {
		t.Fatalf("expected X-Accel-Buffering: no, got %q", xab)
	}

	var sseBody strings.Builder
	scanner := bufio.NewScanner(streamResp.Body)
	for scanner.Scan() {
		sseBody.WriteString(scanner.Text())
		sseBody.WriteByte('\n')
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read sse stream: %v", err)
	}

	streamText := sseBody.String()
	if !strings.Contains(streamText, "event: done") {
		t.Fatalf("SSE stream missing event: done; got:\n%s", streamText)
	}
	if !strings.Contains(streamText, "/dashboard/"+jobID) {
		t.Fatalf("SSE done banner missing /dashboard/%s link; got:\n%s", jobID, streamText)
	}

	// 3. Reconnecting to an already-completed job immediately emits event: done.
	reconnectResp, err := client.Get(ts.URL + "/api/jobs/" + jobID + "/stream")
	if err != nil {
		t.Fatalf("reconnect SSE: %v", err)
	}
	reconnectBytes, _ := io.ReadAll(reconnectResp.Body)
	_ = reconnectResp.Body.Close()
	if !strings.Contains(string(reconnectBytes), "event: done") {
		t.Fatalf("completed job reconnect missing event: done; got:\n%s", string(reconnectBytes))
	}

	// 4. Dashboard is immediately readable after event: done.
	dashResp, err := client.Get(ts.URL + "/dashboard/" + jobID)
	if err != nil {
		t.Fatalf("GET /dashboard/%s: %v", jobID, err)
	}
	dashBytes, _ := io.ReadAll(dashResp.Body)
	_ = dashResp.Body.Close()
	if dashResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("expected 200 from dashboard, got %d: %s", dashResp.StatusCode, string(dashBytes))
	}
	if !strings.Contains(string(dashBytes), "Go Concurrency") {
		t.Fatalf("dashboard missing target goal; got:\n%s", string(dashBytes))
	}
}

func TestDashboardAndGapSkillCRUD(t *testing.T) {
	env := newTestEnv(t, "nonexistent-agy-binary-xyz")
	profile, _, lp := seedFixture(t, env)

	// GET /dashboard/{path_id}
	dashRec := httptest.NewRecorder()
	env.doAuth(dashRec, httptest.NewRequest(stdhttp.MethodGet, "/dashboard/"+lp.ID, nil))
	if dashRec.Code != stdhttp.StatusOK {
		t.Fatalf("GET /dashboard/%s: expected 200, got %d", lp.ID, dashRec.Code)
	}
	if !strings.Contains(dashRec.Body.String(), lp.CapstoneProject) {
		t.Fatalf("dashboard missing capstone title")
	}

	// POST /api/profiles/{profile_id}/gaps (including blank reason fallback)
	addForm := url.Values{
		"concept":     {"context.Context"},
		"status":      {"learn"},
		"mapped_from": {""},
		"reason":      {""},
	}
	addReq := httptest.NewRequest(stdhttp.MethodPost, "/api/profiles/"+profile.ID+"/gaps", strings.NewReader(addForm.Encode()))
	addReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	addRec := httptest.NewRecorder()
	env.doAuth(addRec, addReq)
	if addRec.Code != stdhttp.StatusOK {
		t.Fatalf("POST add gap skill: expected 200, got %d: %s", addRec.Code, addRec.Body.String())
	}
	if !strings.Contains(addRec.Body.String(), "context.Context") {
		t.Fatalf("updated GapSummaryCard missing added concept")
	}

	// DELETE /api/profiles/{profile_id}/gaps?concept=...
	delReq := httptest.NewRequest(stdhttp.MethodDelete, "/api/profiles/"+profile.ID+"/gaps?concept="+url.QueryEscape("context.Context"), nil)
	delRec := httptest.NewRecorder()
	env.doAuth(delRec, delReq)
	if delRec.Code != stdhttp.StatusOK {
		t.Fatalf("DELETE gap skill: expected 200, got %d: %s", delRec.Code, delRec.Body.String())
	}
	if strings.Contains(delRec.Body.String(), ">context.Context<") {
		t.Fatalf("removed concept still present in GapSummaryCard")
	}

	// Mark step-1 completed, add a new gap skill with path_id, then sync unfinished roadmap.
	if err := env.repo.UpdateStepStatus(context.Background(), lp.ID, "step-1", domain.StepCompleted); err != nil {
		t.Fatalf("mark step-1 completed: %v", err)
	}
	syncAddForm := url.Values{
		"concept": {"gRPC Interceptors"},
		"status":  {"learn"},
		"reason":  {"Observability middleware"},
		"path_id": {lp.ID},
	}
	syncAddReq := httptest.NewRequest(stdhttp.MethodPost, "/api/profiles/"+profile.ID+"/gaps", strings.NewReader(syncAddForm.Encode()))
	syncAddReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	syncAddRec := httptest.NewRecorder()
	env.doAuth(syncAddRec, syncAddReq)
	if syncAddRec.Code != stdhttp.StatusOK {
		t.Fatalf("POST add gap skill with path_id: expected 200, got %d", syncAddRec.Code)
	}
	if !strings.Contains(syncAddRec.Body.String(), `data-gap-sync-banner="true"`) {
		t.Fatalf("expected roadmap out-of-sync banner after gap edit")
	}

	syncReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/sync-gaps", nil)
	syncRec := httptest.NewRecorder()
	env.doAuth(syncRec, syncReq)
	if syncRec.Code != stdhttp.StatusOK {
		t.Fatalf("POST /api/paths/%s/sync-gaps: expected 200, got %d: %s", lp.ID, syncRec.Code, syncRec.Body.String())
	}
	if !strings.Contains(syncRec.Body.String(), "gRPC Interceptors") {
		t.Fatalf("expected synced timeline to include newly added learn skill gRPC Interceptors")
	}
	if strings.Contains(syncRec.Body.String(), `data-gap-sync-banner="true"`) {
		t.Fatalf("expected OOB gap card to clear out-of-sync banner after sync")
	}
	reloaded, err := env.repo.GetPath(context.Background(), lp.ID)
	if err != nil {
		t.Fatalf("reload synced path: %v", err)
	}
	if reloaded.Steps[0].ID != "step-1" || reloaded.Steps[0].Status != domain.StepCompleted {
		t.Fatalf("expected completed step-1 preserved after gap sync, got %+v", reloaded.Steps[0])
	}
}

func TestStepStatusUpdate(t *testing.T) {
	env := newTestEnv(t, "nonexistent-agy-binary-xyz")
	_, _, lp := seedFixture(t, env)

	form := url.Values{"status": {string(domain.StepCompleted)}}
	req := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/steps/step-1/status", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	env.doAuth(rec, req)

	if rec.Code != stdhttp.StatusOK {
		t.Fatalf("POST step status: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "1/3 done") {
		t.Fatalf("expected updated completion count in timeline, got: %s", rec.Body.String())
	}

	reloaded, err := env.repo.GetPath(context.Background(), lp.ID)
	if err != nil {
		t.Fatalf("reload path: %v", err)
	}
	if reloaded.Steps[0].Status != domain.StepCompleted {
		t.Fatalf("expected step-1 completed, got %s", reloaded.Steps[0].Status)
	}
}

func TestReorderDebateBlockedForceAndApproved(t *testing.T) {
	env := newTestEnv(t, "nonexistent-agy-binary-xyz")
	_, _, lp := seedFixture(t, env)

	// 1. Blocked reorder via step_id + direction: moving step-2 up ahead of its prereq step-1.
	blockedForm := url.Values{
		"step_id":   {"step-2"},
		"direction": {"up"},
	}
	blockedReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/reorder", strings.NewReader(blockedForm.Encode()))
	blockedReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	blockedRec := httptest.NewRecorder()
	env.doAuth(blockedRec, blockedReq)

	if blockedRec.Code != stdhttp.StatusOK {
		t.Fatalf("blocked reorder: expected 200, got %d: %s", blockedRec.Code, blockedRec.Body.String())
	}
	if !strings.Contains(blockedRec.Body.String(), "Pushback") || !strings.Contains(blockedRec.Body.String(), `name="force" value="true"`) {
		t.Fatalf("expected MentorDebateDrawer pushback with force override, got:\n%s", blockedRec.Body.String())
	}
	if blockedRec.Header().Get("HX-Retarget") != "" {
		t.Fatalf("blocked reorder should not retarget #learning-timeline")
	}

	// Verify DB order did NOT change.
	unchanged, err := env.repo.GetPath(context.Background(), lp.ID)
	if err != nil {
		t.Fatalf("reload path: %v", err)
	}
	if unchanged.Steps[0].ID != "step-1" {
		t.Fatalf("expected DB order unchanged, got first step %s", unchanged.Steps[0].ID)
	}

	// 2. Force override via order CSV + force=true.
	forceForm := url.Values{
		"order": {"step-2,step-1,step-3"},
		"force": {"true"},
	}
	forceReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/reorder", strings.NewReader(forceForm.Encode()))
	forceReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	forceRec := httptest.NewRecorder()
	env.doAuth(forceRec, forceReq)

	if forceRec.Code != stdhttp.StatusOK {
		t.Fatalf("force reorder: expected 200, got %d: %s", forceRec.Code, forceRec.Body.String())
	}
	if forceRec.Header().Get("HX-Retarget") != "#learning-timeline" || forceRec.Header().Get("HX-Reswap") != "outerHTML" {
		t.Fatalf("expected HX-Retarget=#learning-timeline and HX-Reswap=outerHTML, got %q / %q",
			forceRec.Header().Get("HX-Retarget"), forceRec.Header().Get("HX-Reswap"))
	}

	reordered, err := env.repo.GetPath(context.Background(), lp.ID)
	if err != nil {
		t.Fatalf("reload reordered path: %v", err)
	}
	if reordered.Steps[0].ID != "step-2" || reordered.Steps[1].ID != "step-1" {
		t.Fatalf("expected [step-2 step-1 step-3], got [%s %s %s]",
			reordered.Steps[0].ID, reordered.Steps[1].ID, reordered.Steps[2].ID)
	}

	// 3. Approved reorder: move step-3 (no prereqs) before step-1 and step-2 (step-1 before step-2 preserved).
	okForm := url.Values{
		"order": {"step-3,step-1,step-2"},
	}
	okReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/reorder", strings.NewReader(okForm.Encode()))
	okReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	okRec := httptest.NewRecorder()
	env.doAuth(okRec, okReq)

	if okRec.Code != stdhttp.StatusOK {
		t.Fatalf("approved reorder: expected 200, got %d: %s", okRec.Code, okRec.Body.String())
	}
	if okRec.Header().Get("HX-Retarget") != "#learning-timeline" {
		t.Fatalf("approved reorder should retarget #learning-timeline")
	}
	approvedPath, err := env.repo.GetPath(context.Background(), lp.ID)
	if err != nil {
		t.Fatalf("reload approved path: %v", err)
	}
	if approvedPath.Steps[0].ID != "step-3" {
		t.Fatalf("expected step-3 first, got %s", approvedPath.Steps[0].ID)
	}
}

func TestVerifySkillRecalibrateAndFriction(t *testing.T) {
	env := newTestEnv(t, "nonexistent-agy-binary-xyz")
	_, _, lp := seedFixture(t, env)

	// 1. Verify skill: failing short answer.
	failForm := url.Values{"answer": {"short"}}
	failReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/steps/step-1/verify", strings.NewReader(failForm.Encode()))
	failReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	failRec := httptest.NewRecorder()
	env.doAuth(failRec, failReq)
	if failRec.Code != stdhttp.StatusOK {
		t.Fatalf("verify fail: expected 200, got %d", failRec.Code)
	}
	if !strings.Contains(failRec.Body.String(), "Fail") {
		t.Fatalf("expected Fail card, got: %s", failRec.Body.String())
	}

	// 2. Verify skill: passing substantive answer.
	passForm := url.Values{"answer": {"Goroutines are lightweight user-space threads multiplexed by the Go runtime and synchronized using sync.WaitGroup."}}
	passReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/steps/step-1/verify", strings.NewReader(passForm.Encode()))
	passReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	passRec := httptest.NewRecorder()
	env.doAuth(passRec, passReq)
	if passRec.Code != stdhttp.StatusOK {
		t.Fatalf("verify pass: expected 200, got %d", passRec.Code)
	}
	if !strings.Contains(passRec.Body.String(), "Passed") {
		t.Fatalf("expected Passed card, got: %s", passRec.Body.String())
	}

	// 3. Recalibrate path with missed_days=2.
	recalForm := url.Values{"missed_days": {"2"}}
	recalReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/recalibrate", strings.NewReader(recalForm.Encode()))
	recalReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recalRec := httptest.NewRecorder()
	env.doAuth(recalRec, recalReq)
	if recalRec.Code != stdhttp.StatusOK {
		t.Fatalf("recalibrate: expected 200, got %d: %s", recalRec.Code, recalRec.Body.String())
	}
	if !strings.Contains(recalRec.Body.String(), "5-Minute Mental Model Refresh") {
		t.Fatalf("expected refresh primer in recalibrated timeline")
	}

	// 4. Complete the prepended 5-minute refresh step so step-1 unlocks, then log friction.
	recalPath, err := env.repo.GetPath(context.Background(), lp.ID)
	if err != nil || len(recalPath.Steps) == 0 {
		t.Fatalf("reload recalibrated path: %v", err)
	}
	doneRefreshForm := url.Values{"status": {string(domain.StepCompleted)}}
	doneRefreshReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/steps/"+recalPath.Steps[0].ID+"/status", strings.NewReader(doneRefreshForm.Encode()))
	doneRefreshReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	doneRefreshRec := httptest.NewRecorder()
	env.doAuth(doneRefreshRec, doneRefreshReq)
	if doneRefreshRec.Code != stdhttp.StatusOK {
		t.Fatalf("complete refresh step: expected 200, got %d: %s", doneRefreshRec.Code, doneRefreshRec.Body.String())
	}

	fricForm := url.Values{"blocker": {"WaitGroup deadlocks when Done is not deferred"}}
	fricReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/steps/step-1/friction", strings.NewReader(fricForm.Encode()))
	fricReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	fricRec := httptest.NewRecorder()
	env.doAuth(fricRec, fricReq)
	if fricRec.Code != stdhttp.StatusOK {
		t.Fatalf("friction: expected 200, got %d: %s", fricRec.Code, fricRec.Body.String())
	}
	if !strings.Contains(fricRec.Body.String(), "WaitGroup deadlocks") || !strings.Contains(fricRec.Body.String(), "Athena Hint:") {
		t.Fatalf("expected FrictionList with blocker and hint, got:\n%s", fricRec.Body.String())
	}

	logs, err := env.repo.ListFrictionLogs(context.Background(), lp.ID)
	if err != nil {
		t.Fatalf("list friction logs: %v", err)
	}
	if len(logs) != 1 || logs[0].Hint == "" {
		t.Fatalf("expected 1 persisted friction log with hint, got %+v", logs)
	}
}
