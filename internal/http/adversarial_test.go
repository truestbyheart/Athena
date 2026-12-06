package http_test

import (
	"context"
	"io"
	stdhttp "net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"athena/internal/agent"
	"athena/internal/auth"
	"athena/internal/domain"
	athenahttp "athena/internal/http"
	"athena/internal/repo"
)

func TestAdversarialSecurityAndConcurrencyControls(t *testing.T) {
	ctx := context.Background()
	dbRepo, err := repo.Open(ctx, filepath.Join(t.TempDir(), "adv.db"))
	if err != nil {
		t.Fatalf("repo.Open: %v", err)
	}
	defer func() { _ = dbRepo.Close() }()

	graph := domain.NewSkillGraph(nil)
	broker := agent.NewBroker()
	runner := agent.NewRunner(t.TempDir(), "", "/nonexistent/agy", 2*time.Second, broker)
	srv := athenahttp.NewServer(dbRepo, graph, runner, broker, "/nonexistent/agy")

	authMgr := &auth.Manager{
		SessionSecret:      "strong-random-test-secret-0123456789",
		IncludeGeminiScope: true,
	}
	srv.SetAuth(authMgr, "auto")
	srv.SetAllowDemoLogin(true)

	// Seed a Google-authenticated victim user A + profile + path + exam.
	victim, err := dbRepo.UpsertUser(ctx, domain.User{
		ID:           "google-victim-1",
		GoogleSub:    "victim-sub-1",
		Name:         "Victim User",
		Email:        "victim@example.com",
		GeminiAccess: true,
	})
	if err != nil {
		t.Fatalf("UpsertUser victim: %v", err)
	}
	other, err := dbRepo.UpsertUser(ctx, domain.User{
		ID:    "usr-other-2",
		Name:  "Other User",
		Email: "other@example.com",
	})
	if err != nil {
		t.Fatalf("UpsertUser other: %v", err)
	}

	victimProfile := domain.SkillProfile{
		ID:             "prof-victim-1",
		UserID:         victim.ID,
		Name:           victim.Name,
		Email:          victim.Email,
		CurrentStack:   []string{"Python"},
		Experience:     "Senior",
		TargetLanguage: "Go",
		TargetGoal:     "Private Go Migration",
	}
	if err := dbRepo.SaveProfile(ctx, victimProfile); err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}
	victimPath := domain.LearningPath{
		ID:              "path-victim-secret",
		ProfileID:       victimProfile.ID,
		CapstoneProject: "Secret FinTech Ledger",
		Steps: []domain.LearningStep{{
			ID:              "step-1",
			Order:           1,
			Title:           "Step One",
			DurationMins:    15,
			Type:            domain.StepTypeKata,
			KataPrompt:      "Write a kata.",
			FeynmanQuestion: "Explain it.",
			Status:          domain.StepPending,
		}},
	}
	if err := dbRepo.SavePath(ctx, victimPath); err != nil {
		t.Fatalf("SavePath: %v", err)
	}
	victimExam := domain.DiagnosticExam{
		ID:             "exam-victim-1",
		ProfileID:      victimProfile.ID,
		UserID:         victim.ID,
		TargetLanguage: "Go",
		Summary:        "Victim exam",
		Status:         domain.ExamStatusPending,
		Questions: []domain.ExamQuestion{{
			ID:         "q1",
			Category:   domain.ExamCategoryGeneral,
			Concept:    "Goroutines",
			Difficulty: "foundational",
			Prompt:     "Explain goroutines.",
		}},
	}
	if err := dbRepo.SaveExam(ctx, victimExam); err != nil {
		t.Fatalf("SaveExam: %v", err)
	}

	ts := httptest.NewServer(srv)
	defer ts.Close()

	// 1. Demo login MUST NOT hijack an existing Google OAuth user by email.
	req, _ := stdhttp.NewRequest(stdhttp.MethodPost, ts.URL+"/auth/demo", strings.NewReader(url.Values{
		"name":  {"Attacker"},
		"email": {"victim@example.com"},
	}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := stdhttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /auth/demo takeover: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusForbidden {
		t.Fatalf("expected 403 blocking demo takeover of Google account, got %d", resp.StatusCode)
	}

	// 2. Unauthenticated GET / MUST NOT leak victim's path.
	resp, err = stdhttp.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	homeBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if strings.Contains(string(homeBody), "Secret FinTech Ledger") || strings.Contains(string(homeBody), "path-victim-secret") {
		t.Fatalf("unauthenticated GET / leaked victim's private learning path")
	}

	// 3. Other signed-in user MUST get 403 on victim's dashboard, exam, and gap endpoints.
	otherCookie := authMgr.SignSessionCookie(other.ID)
	for _, tc := range []struct {
		method string
		path   string
	}{
		{stdhttp.MethodGet, "/dashboard/" + victimPath.ID},
		{stdhttp.MethodGet, "/exams/" + victimExam.ID},
		{stdhttp.MethodPost, "/api/profiles/" + victimProfile.ID + "/gaps"},
	} {
		r, _ := stdhttp.NewRequest(tc.method, ts.URL+tc.path, strings.NewReader("concept=Evil"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(otherCookie)
		res, err := stdhttp.DefaultClient.Do(r)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		_ = res.Body.Close()
		if res.StatusCode != stdhttp.StatusForbidden {
			t.Errorf("%s %s as other user: got status %d, want 403", tc.method, tc.path, res.StatusCode)
		}
	}

	// 4. Forged JWT cookie signed with old hardcoded secret MUST be rejected (303 -> /login on pages, 401 on API).
	noRedirectClient := &stdhttp.Client{
		CheckRedirect: func(*stdhttp.Request, []*stdhttp.Request) error { return stdhttp.ErrUseLastResponse },
	}
	forgedMgr := &auth.Manager{SessionSecret: "athena-local-dev-session-secret"}
	forgedCookie := forgedMgr.SignSessionCookie(victim.ID)
	r, _ := stdhttp.NewRequest(stdhttp.MethodGet, ts.URL+"/dashboard/"+victimPath.ID, nil)
	r.AddCookie(forgedCookie)
	res, err := noRedirectClient.Do(r)
	if err != nil {
		t.Fatalf("GET dashboard with forged cookie: %v", err)
	}
	_ = res.Body.Close()
	if res.StatusCode != stdhttp.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login") {
		t.Fatalf("expected 303 redirect to /login for forged cookie, got status=%d location=%q", res.StatusCode, res.Header.Get("Location"))
	}

	// 5. Concurrent double POST /api/exams/{id}/submit: exactly one succeeds (303), duplicate gets 409.
	victimCookie := authMgr.SignSessionCookie(victim.ID)
	var wg sync.WaitGroup
	statuses := make([]int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req, _ := stdhttp.NewRequest(stdhttp.MethodPost, ts.URL+"/api/exams/"+victimExam.ID+"/submit",
				strings.NewReader("answer_q1=Goroutines+are+lightweight+threads+multiplexed+by+the+Go+runtime"))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.AddCookie(victimCookie)
			resp, err := noRedirectClient.Do(req)
			if err != nil {
				return
			}
			_ = resp.Body.Close()
			statuses[idx] = resp.StatusCode
		}(i)
	}
	wg.Wait()
	saw303 := statuses[0] == stdhttp.StatusSeeOther || statuses[1] == stdhttp.StatusSeeOther
	saw409 := statuses[0] == stdhttp.StatusConflict || statuses[1] == stdhttp.StatusConflict
	if !saw303 || !saw409 {
		t.Fatalf("expected one 303 and one 409 on concurrent exam submit, got %v", statuses)
	}

	// 6. Disabling demo login MUST return 403 on POST /auth/demo.
	srv.SetAllowDemoLogin(false)
	req, _ = stdhttp.NewRequest(stdhttp.MethodPost, ts.URL+"/auth/demo", strings.NewReader("name=Dev&email=dev@local"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err = stdhttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /auth/demo disabled: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusForbidden {
		t.Fatalf("expected 403 when demo login disabled, got %d", resp.StatusCode)
	}
}
