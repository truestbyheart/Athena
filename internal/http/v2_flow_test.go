package http_test

import (
	"context"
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
	"athena/internal/auth"
	"athena/internal/domain"
	athenahttp "athena/internal/http"
	"athena/internal/repo"
)

func TestV2FullAuthOnboardingExamAndPlanFlow(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "v2_flow.db")
	dbRepo, err := repo.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("repo.Open: %v", err)
	}
	defer func() { _ = dbRepo.Close() }()

	graph, err := domain.LoadSkillGraph(filepath.Join("..", "..", "skills.json"))
	if err != nil {
		t.Fatalf("LoadSkillGraph: %v", err)
	}

	// Use a deterministic failing binary to exercise the full offline fallback path end-to-end.
	broker := agent.NewBroker()
	runner := agent.NewRunner(t.TempDir(), filepath.Join("..", "..", "runtime", "skills"), "/nonexistent/agy", 2*time.Second, broker)
	srv := athenahttp.NewServer(dbRepo, graph, runner, broker, "/nonexistent/agy")
	srv.SetAuth(&auth.Manager{
		SessionSecret:      "test-v2-session-secret",
		IncludeGeminiScope: true,
	}, "auto")

	ts := httptest.NewServer(srv)
	defer ts.Close()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New: %v", err)
	}
	client := &stdhttp.Client{Jar: jar, Timeout: 10 * time.Second}

	// 1. Login page renders Google Sign-In and Demo Sign-In.
	resp, err := client.Get(ts.URL + "/login")
	if err != nil {
		t.Fatalf("GET /login: %v", err)
	}
	loginBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK || !strings.Contains(string(loginBody), "Continue with Google") {
		t.Fatalf("GET /login unexpected status=%d body=%s", resp.StatusCode, string(loginBody))
	}

	// 2. Demo sign-in sets signed session cookie and redirects new users to Antigravity setup.
	resp, err = client.PostForm(ts.URL+"/auth/demo", url.Values{
		"name":  {"Grace Hopper"},
		"email": {"grace@athena.dev"},
	})
	if err != nil {
		t.Fatalf("POST /auth/demo: %v", err)
	}
	setupBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST /auth/demo -> /settings/agy-auth?onboarding=1 status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(string(setupBody), "Connect Antigravity") {
		t.Fatalf("expected new user to land on Antigravity first-time setup page")
	}

	// 2b. Signed-in user can load onboarding page at GET /.
	resp, err = client.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	onboardBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("GET / status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(string(onboardBody), "Grace Hopper") || !strings.Contains(string(onboardBody), "Take AI Diagnostic Exam") {
		t.Fatalf("expected signed-in onboarding page with Grace Hopper and exam CTA")
	}

	// 3. Submit onboarding profile to generate diagnostic exam.
	resp, err = client.PostForm(ts.URL+"/api/exams/generate", url.Values{
		"name":            {"Grace Hopper"},
		"email":           {"grace@athena.dev"},
		"experience":      {"Senior Engineer (5+ yrs)"},
		"focus_field":     {"Backend"},
		"industry":        {"FinTech"},
		"current_stack":   {"Python", "PostgreSQL"},
		"target_language": {"Go"},
		"target_goal":     {"Build concurrent Go microservices"},
	})
	if err != nil {
		t.Fatalf("POST /api/exams/generate: %v", err)
	}
	streamPanelBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST /api/exams/generate status=%d", resp.StatusCode)
	}
	streamPanel := string(streamPanelBytes)

	jobMatch := regexp.MustCompile(`/api/jobs/([^"/]+)/stream`).FindStringSubmatch(streamPanel)
	if len(jobMatch) < 2 {
		t.Fatalf("could not extract jobID from exam stream panel: %s", streamPanel)
	}
	examJobID := jobMatch[1]

	// 4. Consume SSE stream until exam is ready and extract exam link.
	sseResp, err := client.Get(ts.URL + "/api/jobs/" + examJobID + "/stream")
	if err != nil {
		t.Fatalf("GET exam SSE stream: %v", err)
	}
	sseBytes, _ := io.ReadAll(sseResp.Body)
	_ = sseResp.Body.Close()
	sseText := string(sseBytes)

	examLinkMatch := regexp.MustCompile(`/exams/(exam-[a-zA-Z0-9-]+)`).FindStringSubmatch(sseText)
	if len(examLinkMatch) < 2 {
		t.Fatalf("expected /exams/<id> link in SSE done banner, got:\n%s", sseText)
	}
	examID := examLinkMatch[1]

	// 5. Load interactive diagnostic exam page.
	resp, err = client.Get(ts.URL + "/exams/" + examID)
	if err != nil {
		t.Fatalf("GET /exams/%s: %v", examID, err)
	}
	examHTML, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK || !strings.Contains(string(examHTML), "/api/exams/"+examID+"/submit") {
		t.Fatalf("GET /exams/%s unexpected status=%d", examID, resp.StatusCode)
	}

	// 6. Submit answers to diagnostic exam -> redirects to /exams/{id}/results.
	exam, err := dbRepo.GetExam(ctx, examID)
	if err != nil {
		t.Fatalf("GetExam(%s): %v", examID, err)
	}
	submitForm := url.Values{}
	for i, q := range exam.Questions {
		if i%2 == 0 {
			submitForm.Set("answer_"+q.ID, "Detailed answer explaining "+q.Concept+" in Go with explicit error handling, goroutines, channels, and context cancellation.")
		} else {
			submitForm.Set("answer_"+q.ID, "Not sure")
		}
	}
	resp, err = client.PostForm(ts.URL+"/api/exams/"+examID+"/submit", submitForm)
	if err != nil {
		t.Fatalf("POST /api/exams/%s/submit: %v", examID, err)
	}
	resultsHTML, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK || !strings.Contains(string(resultsHTML), "/api/exams/"+examID+"/plan") {
		t.Fatalf("expected ExamResultPage with plan CTA, status=%d", resp.StatusCode)
	}

	// 7. Generate exam-grounded learning path from results -> SSE -> Dashboard.
	resp, err = client.Post(ts.URL+"/api/exams/"+examID+"/plan", "application/x-www-form-urlencoded", nil)
	if err != nil {
		t.Fatalf("POST /api/exams/%s/plan: %v", examID, err)
	}
	planPanelBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	planJobMatch := regexp.MustCompile(`/api/jobs/([^"/]+)/stream`).FindStringSubmatch(string(planPanelBytes))
	if len(planJobMatch) < 2 {
		t.Fatalf("could not extract plan jobID from %s", string(planPanelBytes))
	}

	planSSEResp, err := client.Get(ts.URL + "/api/jobs/" + planJobMatch[1] + "/stream")
	if err != nil {
		t.Fatalf("GET plan SSE stream: %v", err)
	}
	planSSEBytes, _ := io.ReadAll(planSSEResp.Body)
	_ = planSSEResp.Body.Close()

	dashMatch := regexp.MustCompile(`/dashboard/(job-[a-zA-Z0-9-]+)`).FindStringSubmatch(string(planSSEBytes))
	if len(dashMatch) < 2 {
		t.Fatalf("expected /dashboard/<id> in plan SSE stream, got:\n%s", string(planSSEBytes))
	}

	// 8. Verify dashboard loads cleanly with persisted exam-grounded path.
	resp, err = client.Get(ts.URL + "/dashboard/" + dashMatch[1])
	if err != nil {
		t.Fatalf("GET /dashboard/%s: %v", dashMatch[1], err)
	}
	dashBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK || !strings.Contains(string(dashBody), "Pre-Standup") {
		t.Fatalf("GET /dashboard/%s unexpected status=%d", dashMatch[1], resp.StatusCode)
	}
}
