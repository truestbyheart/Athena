package http_test

import (
	"context"
	stdhttp "net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"athena/internal/domain"
)

func seedSequentialPath(t *testing.T, env *testEnv) domain.LearningPath {
	t.Helper()
	ctx := context.Background()

	profile := domain.SkillProfile{
		ID:             "prof-seq",
		UserID:         env.userID,
		Name:           "Test Dev",
		Email:          "testdev@athena.local",
		TargetLanguage: "Go",
		CurrentStack:   []string{"Python"},
		Experience:     "Senior",
		TargetGoal:     "Build concurrent Go services",
	}
	if err := env.repo.SaveProfile(ctx, profile); err != nil {
		t.Fatalf("save profile: %v", err)
	}

	lp := domain.LearningPath{
		ID:              "path-seq",
		ProfileID:       profile.ID,
		CapstoneProject: "Concurrent Worker Pool",
		TotalMins:       40,
		Steps: []domain.LearningStep{
			{
				ID:              "step-1",
				Order:           1,
				Title:           "Goroutines & Channels",
				DurationMins:    20,
				Type:            domain.StepTypeKata,
				MentalModelNote: "Use channels to synchronize goroutines.",
				KataPrompt:      "Write a fan-out worker pool.",
				FeynmanQuestion: "Why can an unbuffered channel deadlock?",
				Status:          domain.StepPending,
				MasteryQuestions: []domain.ChapterQuestion{
					{
						ID:            "q1",
						Type:          domain.ChapterQuestionMCQ,
						Concept:       "Channels",
						Prompt:        "What happens on unbuffered send without receiver?",
						Choices:       []domain.ExamChoice{{ID: "a", Label: "A", Text: "Blocks"}, {ID: "b", Label: "B", Text: "Drops"}},
						CorrectChoice: "A",
						TimeLimitSecs: 30,
					},
				},
			},
			{
				ID:              "step-2",
				Order:           2,
				Title:           "Context Cancellation",
				DurationMins:    20,
				Type:            domain.StepTypeKata,
				Prerequisites:   []string{"step-1"},
				MentalModelNote: "Propagate ctx.Done() across workers.",
				KataPrompt:      "Cancel a worker pool cleanly on timeout.",
				FeynmanQuestion: "Why should context never be stored in a struct?",
				Status:          domain.StepPending,
			},
		},
	}
	if err := env.repo.SavePath(ctx, lp); err != nil {
		t.Fatalf("save path: %v", err)
	}
	return lp
}

func TestStrictSequentialLessonBlocking(t *testing.T) {
	env := newTestEnv(t, "nonexistent-agy-bin")
	lp := seedSequentialPath(t, env)

	// 1. Direct browser GET to locked Chapter 2 study page redirects to dashboard with notice.
	studyReq := httptest.NewRequest(stdhttp.MethodGet, "/paths/"+lp.ID+"/chapters/step-2", nil)
	studyRec := httptest.NewRecorder()
	env.doAuth(studyRec, studyReq)
	if studyRec.Code != stdhttp.StatusSeeOther {
		t.Fatalf("expected 303 redirect for locked chapter study, got %d", studyRec.Code)
	}
	loc := studyRec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/dashboard/"+lp.ID+"?notice=") || !strings.Contains(loc, "Goroutines") {
		t.Fatalf("expected redirect to dashboard with blocking chapter notice, got %q", loc)
	}

	// 2. Direct browser GET to locked Chapter 2 timed test redirects to dashboard.
	testReq := httptest.NewRequest(stdhttp.MethodGet, "/paths/"+lp.ID+"/chapters/step-2/test", nil)
	testRec := httptest.NewRecorder()
	env.doAuth(testRec, testReq)
	if testRec.Code != stdhttp.StatusSeeOther {
		t.Fatalf("expected 303 redirect for locked chapter test, got %d", testRec.Code)
	}

	// 3. JSON client requesting locked Chapter 2 gets 403 Forbidden.
	jsonReq := httptest.NewRequest(stdhttp.MethodGet, "/paths/"+lp.ID+"/chapters/step-2", nil)
	jsonReq.Header.Set("Accept", "application/json")
	jsonRec := httptest.NewRecorder()
	env.doAuth(jsonRec, jsonReq)
	if jsonRec.Code != stdhttp.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for JSON locked chapter request, got %d", jsonRec.Code)
	}

	// 4. POST submitting locked Chapter 2 test is rejected with 403 Forbidden.
	submitForm := url.Values{"choice_step-2-q1": {"A"}}
	submitReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/chapters/step-2/submit", strings.NewReader(submitForm.Encode()))
	submitReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	submitRec := httptest.NewRecorder()
	env.doAuth(submitRec, submitReq)
	if submitRec.Code != stdhttp.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for locked chapter test submit, got %d", submitRec.Code)
	}

	// 5. POST marking locked Chapter 2 complete via /status is rejected with 403 Forbidden.
	statusForm := url.Values{"status": {string(domain.StepCompleted)}}
	statusReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/steps/step-2/status", strings.NewReader(statusForm.Encode()))
	statusReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	statusRec := httptest.NewRecorder()
	env.doAuth(statusRec, statusReq)
	if statusRec.Code != stdhttp.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for marking locked step complete, got %d", statusRec.Code)
	}

	// 6. POST skipping Chapter 1 via /status is rejected with 403 Forbidden.
	skipForm := url.Values{"status": {string(domain.StepSkipped)}}
	skipReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/steps/step-1/status", strings.NewReader(skipForm.Encode()))
	skipReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	skipRec := httptest.NewRecorder()
	env.doAuth(skipRec, skipReq)
	if skipRec.Code != stdhttp.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for skipping step-1, got %d", skipRec.Code)
	}

	// 7. POST verify and friction on locked Chapter 2 are rejected with 403 Forbidden.
	verifyForm := url.Values{"answer": {"context cancellation propagates via ctx.Done()"}}
	verifyReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/steps/step-2/verify", strings.NewReader(verifyForm.Encode()))
	verifyReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	verifyRec := httptest.NewRecorder()
	env.doAuth(verifyRec, verifyReq)
	if verifyRec.Code != stdhttp.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for verify on locked step-2, got %d", verifyRec.Code)
	}

	fricForm := url.Values{"blocker": {"stuck on context"}}
	fricReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/steps/step-2/friction", strings.NewReader(fricForm.Encode()))
	fricReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	fricRec := httptest.NewRecorder()
	env.doAuth(fricRec, fricReq)
	if fricRec.Code != stdhttp.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for friction on locked step-2, got %d", fricRec.Code)
	}

	// 8. Chapter 1 itself IS accessible.
	ch1Req := httptest.NewRequest(stdhttp.MethodGet, "/paths/"+lp.ID+"/chapters/step-1", nil)
	ch1Rec := httptest.NewRecorder()
	env.doAuth(ch1Rec, ch1Req)
	if ch1Rec.Code != stdhttp.StatusOK {
		t.Fatalf("expected 200 OK for unlocked chapter 1, got %d", ch1Rec.Code)
	}

	// 9. Failing Chapter 1 mastery test keeps Chapter 2 locked.
	failForm := url.Values{"choice_q1": {"B"}}
	failReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/chapters/step-1/submit", strings.NewReader(failForm.Encode()))
	failReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	failRec := httptest.NewRecorder()
	env.doAuth(failRec, failReq)
	if failRec.Code != stdhttp.StatusOK {
		t.Fatalf("expected 200 OK for failed chapter 1 test, got %d", failRec.Code)
	}
	if !strings.Contains(failRec.Body.String(), "Next Chapter Locked") {
		t.Fatalf("expected failed chapter result to indicate Next Chapter Locked")
	}

	stillLockedReq := httptest.NewRequest(stdhttp.MethodGet, "/paths/"+lp.ID+"/chapters/step-2", nil)
	stillLockedRec := httptest.NewRecorder()
	env.doAuth(stillLockedRec, stillLockedReq)
	if stillLockedRec.Code != stdhttp.StatusSeeOther {
		t.Fatalf("expected Chapter 2 to stay locked after failing Chapter 1, got %d", stillLockedRec.Code)
	}

	// 10. Passing Chapter 1 mastery test completes Chapter 1 and unlocks Chapter 2!
	passForm := url.Values{"choice_q1": {"A"}}
	passReq := httptest.NewRequest(stdhttp.MethodPost, "/api/paths/"+lp.ID+"/chapters/step-1/submit", strings.NewReader(passForm.Encode()))
	passReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	passRec := httptest.NewRecorder()
	env.doAuth(passRec, passReq)
	if passRec.Code != stdhttp.StatusOK {
		t.Fatalf("expected 200 OK for passed chapter 1 test, got %d", passRec.Code)
	}

	ch2Req := httptest.NewRequest(stdhttp.MethodGet, "/paths/"+lp.ID+"/chapters/step-2", nil)
	ch2Rec := httptest.NewRecorder()
	env.doAuth(ch2Rec, ch2Req)
	if ch2Rec.Code != stdhttp.StatusOK {
		t.Fatalf("expected 200 OK for Chapter 2 after passing Chapter 1, got %d", ch2Rec.Code)
	}
}

func TestDisableDeveloperLoginHidesFormAndBlocksDemoAuth(t *testing.T) {
	env := newTestEnv(t, "nonexistent-agy-bin")
	env.server.SetAllowDemoLogin(false)

	loginReq := httptest.NewRequest(stdhttp.MethodGet, "/login", nil)
	loginRec := httptest.NewRecorder()
	env.server.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != stdhttp.StatusOK {
		t.Fatalf("GET /login: expected 200, got %d", loginRec.Code)
	}
	body := loginRec.Body.String()
	if !strings.Contains(body, `id="google-signin-btn"`) {
		t.Fatalf("GET /login: expected Google Sign-In button to remain visible")
	}
	if strings.Contains(body, `id="demo-signin-form"`) || strings.Contains(body, `action="/auth/demo"`) {
		t.Fatalf("GET /login: expected developer login form to be removed from view when disabled")
	}

	demoReq := httptest.NewRequest(stdhttp.MethodPost, "/auth/demo", strings.NewReader("name=Dev&email=dev@athena.local"))
	demoReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	demoRec := httptest.NewRecorder()
	env.server.ServeHTTP(demoRec, demoReq)
	if demoRec.Code != stdhttp.StatusForbidden {
		t.Fatalf("POST /auth/demo when disabled: expected 403 Forbidden, got %d", demoRec.Code)
	}
}
