package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	stdhttp "net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"athena/internal/agent"
	"athena/internal/auth"
	"athena/internal/domain"
	athenahttp "athena/internal/http"
	"athena/internal/repo"
)

func newExamV3TestServer(t *testing.T) (*httptest.Server, *repo.Repo) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "exam_v3.db")
	dbRepo, err := repo.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("repo.Open: %v", err)
	}
	t.Cleanup(func() { _ = dbRepo.Close() })

	graph, err := domain.LoadSkillGraph(filepath.Join("..", "..", "skills.json"))
	if err != nil {
		t.Fatalf("LoadSkillGraph: %v", err)
	}

	broker := agent.NewBroker()
	runner := agent.NewRunner(t.TempDir(), filepath.Join("..", "..", "runtime", "skills"), "/nonexistent/agy", 2*time.Second, broker)
	srv := athenahttp.NewServer(dbRepo, graph, runner, broker, "/nonexistent/agy")
	srv.SetAuth(&auth.Manager{
		SessionSecret:      "test-v3-session-secret",
		IncludeGeminiScope: true,
	}, "auto")

	ts := httptest.NewServer(srv)
	t.Cleanup(func() {
		ts.Close()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	})
	return ts, dbRepo
}

func demoSignedInClient(t *testing.T, baseURL, name, email string) *stdhttp.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New: %v", err)
	}
	client := &stdhttp.Client{Jar: jar, Timeout: 10 * time.Second}
	resp, err := client.PostForm(baseURL+"/auth/demo", url.Values{
		"name":  {name},
		"email": {email},
	})
	if err != nil {
		t.Fatalf("POST /auth/demo: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST /auth/demo status=%d, want 200", resp.StatusCode)
	}
	return client
}

func TestExamV3JSONGenerateFetchSubmitAndResults(t *testing.T) {
	ts, dbRepo := newExamV3TestServer(t)
	client := demoSignedInClient(t, ts.URL, "Ada Lovelace", "ada@athena.dev")

	// 1. JSON POST /api/exams/generate with language_experience, experience_years, exam_duration_mins.
	genPayload := map[string]any{
		"name":             "Ada Lovelace",
		"email":            "ada@athena.dev",
		"experience_years": 7,
		"focus_field":      "Backend",
		"industry":         "FinTech",
		"current_stack":    []string{"PostgreSQL"},
		"language_experience": []map[string]any{
			{"language": "Python", "years_used": 5, "proficiency": "production"},
			{"language": "TypeScript", "years_used": 2.5, "proficiency": "working"},
		},
		"target_language":    "Go",
		"target_goal":        "Build concurrent Go microservices",
		"exam_duration_mins": 90,
	}
	rawGen, err := json.Marshal(genPayload)
	if err != nil {
		t.Fatalf("marshal generate payload: %v", err)
	}

	req, err := stdhttp.NewRequest(stdhttp.MethodPost, ts.URL+"/api/exams/generate", bytes.NewReader(rawGen))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST /api/exams/generate: %v", err)
	}
	genBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusAccepted {
		t.Fatalf("POST /api/exams/generate status=%d, want 202; body=%s", resp.StatusCode, string(genBody))
	}

	var genResp struct {
		SchemaVersion string `json:"schema_version"`
		JobID         string `json:"job_id"`
		ExamID        string `json:"exam_id"`
		ProfileID     string `json:"profile_id"`
		DurationMins  int    `json:"duration_mins"`
		ExamURL       string `json:"exam_url"`
		StreamURL     string `json:"stream_url"`
	}
	if err := json.Unmarshal(genBody, &genResp); err != nil {
		t.Fatalf("decode generate response: %v; body=%s", err, string(genBody))
	}
	if genResp.SchemaVersion != domain.ExamSchemaVersion {
		t.Fatalf("schema_version=%q, want %q", genResp.SchemaVersion, domain.ExamSchemaVersion)
	}
	if genResp.ExamID == "" || genResp.JobID == "" || genResp.ProfileID == "" {
		t.Fatalf("missing ids in response: %+v", genResp)
	}
	if genResp.DurationMins != 90 {
		t.Fatalf("duration_mins=%d, want 90", genResp.DurationMins)
	}
	if genResp.ExamURL != "/api/exams/"+genResp.ExamID {
		t.Fatalf("exam_url=%q, want %q", genResp.ExamURL, "/api/exams/"+genResp.ExamID)
	}
	if genResp.StreamURL != "/api/jobs/"+genResp.JobID+"/stream" {
		t.Fatalf("stream_url=%q, want %q", genResp.StreamURL, "/api/jobs/"+genResp.JobID+"/stream")
	}

	// Verify profile persistence merged LanguageExperience into CurrentStack and synthesized Experience.
	savedProfile, err := dbRepo.GetProfile(context.Background(), genResp.ProfileID)
	if err != nil {
		t.Fatalf("GetProfile(%s): %v", genResp.ProfileID, err)
	}
	if savedProfile.ExperienceYears != 7 || savedProfile.ExamDurationMins != 90 {
		t.Fatalf("saved profile years=%d duration=%d, want 7 and 90", savedProfile.ExperienceYears, savedProfile.ExamDurationMins)
	}
	if strings.TrimSpace(savedProfile.Experience) == "" {
		t.Fatalf("expected synthesized experience label when experience_years=7")
	}
	if len(savedProfile.LanguageExperience) != 2 {
		t.Fatalf("len(language_experience)=%d, want 2", len(savedProfile.LanguageExperience))
	}
	for _, wantSkill := range []string{"PostgreSQL", "Python", "TypeScript"} {
		if !slices.Contains(savedProfile.CurrentStack, wantSkill) {
			t.Fatalf("expected %q in merged CurrentStack %v", wantSkill, savedProfile.CurrentStack)
		}
	}

	// 2. Drain SSE stream so background exam generation finishes deterministically.
	sseResp, err := client.Get(ts.URL + genResp.StreamURL)
	if err != nil {
		t.Fatalf("GET %s: %v", genResp.StreamURL, err)
	}
	_, _ = io.ReadAll(sseResp.Body)
	_ = sseResp.Body.Close()

	// 3. GET /api/exams/{id} returns public envelope without rubric.
	examResp, err := client.Get(ts.URL + genResp.ExamURL)
	if err != nil {
		t.Fatalf("GET %s: %v", genResp.ExamURL, err)
	}
	examBody, _ := io.ReadAll(examResp.Body)
	_ = examResp.Body.Close()
	if examResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("GET %s status=%d, want 200; body=%s", genResp.ExamURL, examResp.StatusCode, string(examBody))
	}
	if strings.Contains(strings.ToLower(string(examBody)), `"rubric"`) {
		t.Fatalf("GET %s leaked rubric in JSON payload: %s", genResp.ExamURL, string(examBody))
	}

	var env domain.ExamPublicEnvelope
	if err := json.Unmarshal(examBody, &env); err != nil {
		t.Fatalf("decode ExamPublicEnvelope: %v", err)
	}
	if env.SchemaVersion != domain.ExamSchemaVersion {
		t.Fatalf("envelope schema_version=%q, want %q", env.SchemaVersion, domain.ExamSchemaVersion)
	}
	if env.DurationMins != 90 {
		t.Fatalf("envelope duration_mins=%d, want 90", env.DurationMins)
	}
	if len(env.Questions) == 0 {
		t.Fatalf("expected generated questions in public envelope")
	}

	// Also verify GET /exams/{id} with Accept: application/json returns the same public envelope.
	altReq, _ := stdhttp.NewRequest(stdhttp.MethodGet, ts.URL+"/exams/"+genResp.ExamID, nil)
	altReq.Header.Set("Accept", "application/json")
	altResp, err := client.Do(altReq)
	if err != nil {
		t.Fatalf("GET /exams/%s (Accept json): %v", genResp.ExamID, err)
	}
	altBody, _ := io.ReadAll(altResp.Body)
	_ = altResp.Body.Close()
	if altResp.StatusCode != stdhttp.StatusOK || strings.Contains(strings.ToLower(string(altBody)), `"rubric"`) {
		t.Fatalf("GET /exams/%s JSON unexpected status=%d body=%s", genResp.ExamID, altResp.StatusCode, string(altBody))
	}

	// Unauthenticated caller must be rejected with 401 Unauthorized.
	anonResp, err := (&stdhttp.Client{Timeout: 5 * time.Second}).Get(ts.URL + genResp.ExamURL)
	if err != nil {
		t.Fatalf("anon GET %s: %v", genResp.ExamURL, err)
	}
	_ = anonResp.Body.Close()
	if anonResp.StatusCode != stdhttp.StatusUnauthorized {
		t.Fatalf("anon GET %s status=%d, want 401", genResp.ExamURL, anonResp.StatusCode)
	}

	// 4. JSON POST /api/exams/{id}/submit returns 200 JSON ExamResult.
	answers := make([]domain.ExamAnswer, 0, len(env.Questions))
	for _, q := range env.Questions {
		switch q.QuestionType {
		case domain.QuestionTypeMultipleChoice:
			choice := "opt-1"
			if len(q.Choices) > 0 {
				choice = q.Choices[0].Text
			}
			answers = append(answers, domain.ExamAnswer{
				QuestionID:      q.ID,
				QuestionType:    domain.QuestionTypeMultipleChoice,
				SelectedOptions: []string{choice},
			})
		case domain.QuestionTypeCoding:
			answers = append(answers, domain.ExamAnswer{
				QuestionID:   q.ID,
				QuestionType: domain.QuestionTypeCoding,
				Code:         "func process(ctx context.Context) error {\n\tselect {\n\tcase <-ctx.Done():\n\t\treturn ctx.Err()\n\tdefault:\n\t\treturn nil\n\t}\n}",
			})
		default:
			answers = append(answers, domain.ExamAnswer{
				QuestionID:        q.ID,
				QuestionType:      domain.QuestionTypeAudio,
				AudioTranscript:   "In Go we pass context.Context as the first parameter and wrap errors with fmt.Errorf %w.",
				AudioDurationSecs: 42,
				AudioMimeType:     "audio/webm",
			})
		}
	}

	rawSubmit, _ := json.Marshal(map[string]any{"answers": answers})
	submitReq, _ := stdhttp.NewRequest(stdhttp.MethodPost, ts.URL+"/api/exams/"+genResp.ExamID+"/submit", bytes.NewReader(rawSubmit))
	submitReq.Header.Set("Content-Type", "application/json")
	submitReq.Header.Set("Accept", "application/json")

	submitResp, err := client.Do(submitReq)
	if err != nil {
		t.Fatalf("POST /api/exams/%s/submit: %v", genResp.ExamID, err)
	}
	submitBody, _ := io.ReadAll(submitResp.Body)
	_ = submitResp.Body.Close()
	if submitResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST /api/exams/%s/submit status=%d, want 200; body=%s", genResp.ExamID, submitResp.StatusCode, string(submitBody))
	}

	var submitJSON struct {
		SchemaVersion string            `json:"schema_version"`
		ExamID        string            `json:"exam_id"`
		Result        domain.ExamResult `json:"result"`
		UsedFallback  bool              `json:"used_fallback"`
	}
	if err := json.Unmarshal(submitBody, &submitJSON); err != nil {
		t.Fatalf("decode submit response: %v; body=%s", err, string(submitBody))
	}
	if submitJSON.SchemaVersion != domain.ExamSchemaVersion || submitJSON.ExamID != genResp.ExamID {
		t.Fatalf("unexpected submit response header: %+v", submitJSON)
	}
	if submitJSON.Result.ExamID != genResp.ExamID || len(submitJSON.Result.ConceptMastery) == 0 {
		t.Fatalf("invalid graded result: %+v", submitJSON.Result)
	}

	// 5. GET /api/exams/{id}/results returns 200 JSON with exam + result and no rubric.
	resResp, err := client.Get(ts.URL + "/api/exams/" + genResp.ExamID + "/results")
	if err != nil {
		t.Fatalf("GET /api/exams/%s/results: %v", genResp.ExamID, err)
	}
	resBody, _ := io.ReadAll(resResp.Body)
	_ = resResp.Body.Close()
	if resResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("GET /api/exams/%s/results status=%d, want 200; body=%s", genResp.ExamID, resResp.StatusCode, string(resBody))
	}
	if strings.Contains(strings.ToLower(string(resBody)), `"rubric"`) {
		t.Fatalf("GET results JSON leaked rubric: %s", string(resBody))
	}

	var resultsJSON struct {
		SchemaVersion string                    `json:"schema_version"`
		Exam          domain.ExamPublicEnvelope `json:"exam"`
		Result        domain.ExamResult         `json:"result"`
	}
	if err := json.Unmarshal(resBody, &resultsJSON); err != nil {
		t.Fatalf("decode results response: %v", err)
	}
	if resultsJSON.SchemaVersion != domain.ExamSchemaVersion {
		t.Fatalf("results schema_version=%q, want %q", resultsJSON.SchemaVersion, domain.ExamSchemaVersion)
	}
	if resultsJSON.Exam.ExamID != genResp.ExamID || resultsJSON.Result.ExamID != genResp.ExamID {
		t.Fatalf("results exam/result mismatch: exam=%q result=%q", resultsJSON.Exam.ExamID, resultsJSON.Result.ExamID)
	}
}

func TestExamV3AllThreeQuestionTypesJSONContract(t *testing.T) {
	ts, dbRepo := newExamV3TestServer(t)
	ctx := context.Background()
	now := time.Now().UTC()

	profile := domain.SkillProfile{
		ID:               "prof-v3-tri",
		Name:             "Linus",
		Email:            "linus@athena.dev",
		TargetLanguage:   "Go",
		CurrentStack:     []string{"C", "Python"},
		Experience:       "Senior Engineer (7 yrs)",
		ExperienceYears:  7,
		ExamDurationMins: 90,
		TargetGoal:       "Master Go concurrency",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := dbRepo.SaveProfile(ctx, profile); err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}

	exam := domain.DiagnosticExam{
		SchemaVersion:  domain.ExamSchemaVersion,
		ID:             "exam-v3-tri",
		ProfileID:      profile.ID,
		TargetLanguage: "Go",
		DurationMins:   90,
		Summary:        "Multimodal Go diagnostic",
		Status:         domain.ExamStatusPending,
		CreatedAt:      now,
		UpdatedAt:      now,
		Questions: []domain.ExamQuestion{
			{
				ID:           "q-mc",
				Category:     domain.ExamCategoryGeneral,
				QuestionType: domain.QuestionTypeMultipleChoice,
				Concept:      "Error Wrapping",
				Difficulty:   "foundational",
				Prompt:       "How do you wrap an error while preserving errors.Is matching?",
				Choices: []domain.ExamChoice{
					{ID: "a", Label: "A", Text: "Use fmt.Errorf with %w"},
					{ID: "b", Label: "B", Text: "Use fmt.Sprintf with %v"},
				},
				Rubric: "SECRET_RUBRIC_MC_DO_NOT_LEAK",
			},
			{
				ID:           "q-code",
				Category:     domain.ExamCategoryCoding,
				QuestionType: domain.QuestionTypeCoding,
				Concept:      "Context Cancellation",
				Difficulty:   "intermediate",
				Prompt:       "Implement a worker that exits cleanly when ctx is cancelled.",
				StarterCode:  "func run(ctx context.Context) error {\n\treturn nil\n}",
				Rubric:       "SECRET_RUBRIC_CODE_DO_NOT_LEAK",
			},
			{
				ID:           "q-audio",
				Category:     domain.ExamCategoryGeneral,
				QuestionType: domain.QuestionTypeAudio,
				Concept:      "Go Scheduler & Goroutines",
				Difficulty:   "advanced",
				Prompt:       "Explain M:N scheduling and why goroutines scale better than OS threads.",
				Rubric:       "SECRET_RUBRIC_AUDIO_DO_NOT_LEAK",
			},
		},
	}
	if err := dbRepo.SaveExam(ctx, exam); err != nil {
		t.Fatalf("SaveExam: %v", err)
	}

	client := demoSignedInClient(t, ts.URL, "Tri Dev", "tri@athena.dev")

	// GET /api/exams/{id} must return all 3 question types and NEVER leak rubric.
	resp, err := client.Get(ts.URL + "/api/exams/" + exam.ID)
	if err != nil {
		t.Fatalf("GET /api/exams/%s: %v", exam.ID, err)
	}
	rawExam, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("GET /api/exams/%s status=%d, want 200", exam.ID, resp.StatusCode)
	}
	if strings.Contains(string(rawExam), "SECRET_RUBRIC") || strings.Contains(strings.ToLower(string(rawExam)), `"rubric"`) {
		t.Fatalf("rubric leaked in GET /api/exams/%s: %s", exam.ID, string(rawExam))
	}

	var env domain.ExamPublicEnvelope
	if err := json.Unmarshal(rawExam, &env); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if env.SchemaVersion != "2.0" || env.DurationMins != 90 {
		t.Fatalf("unexpected envelope metadata: schema=%q duration=%d", env.SchemaVersion, env.DurationMins)
	}
	if env.QuestionCounts[domain.QuestionTypeMultipleChoice] != 1 ||
		env.QuestionCounts[domain.QuestionTypeCoding] != 1 ||
		env.QuestionCounts[domain.QuestionTypeAudio] != 1 {
		t.Fatalf("expected 1 of each question type, got %+v", env.QuestionCounts)
	}

	// Submit JSON with selected_options, code, and audio_transcript.
	submitPayload := map[string]any{
		"answers": []map[string]any{
			{
				"question_id":      "q-mc",
				"question_type":    "multiple_choice",
				"selected_options": []string{"Use fmt.Errorf with %w"},
			},
			{
				"question_id":   "q-code",
				"question_type": "coding",
				"code":          "func run(ctx context.Context) error {\n\t<-ctx.Done()\n\treturn ctx.Err()\n}",
			},
			{
				"question_id":         "q-audio",
				"question_type":       "audio",
				"audio_transcript":    "Go multiplexes goroutines onto OS threads using the GMP work-stealing scheduler with small growable stacks.",
				"audio_duration_secs": 35,
				"audio_mime_type":     "audio/webm",
			},
		},
	}
	rawSubmit, _ := json.Marshal(submitPayload)
	req, _ := stdhttp.NewRequest(stdhttp.MethodPost, ts.URL+"/api/exams/"+exam.ID+"/submit", bytes.NewReader(rawSubmit))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	subResp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST submit: %v", err)
	}
	subBody, _ := io.ReadAll(subResp.Body)
	_ = subResp.Body.Close()
	if subResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST submit status=%d, want 200; body=%s", subResp.StatusCode, string(subBody))
	}

	var subOut struct {
		SchemaVersion string            `json:"schema_version"`
		ExamID        string            `json:"exam_id"`
		Result        domain.ExamResult `json:"result"`
	}
	if err := json.Unmarshal(subBody, &subOut); err != nil {
		t.Fatalf("decode submit result: %v", err)
	}
	if subOut.SchemaVersion != "2.0" || subOut.ExamID != exam.ID || len(subOut.Result.QuestionFeedback) != 3 {
		t.Fatalf("unexpected submit output: %+v", subOut)
	}

	// GET /api/exams/{id}/results returns exam + result without rubric.
	resResp, err := client.Get(ts.URL + "/api/exams/" + exam.ID + "/results")
	if err != nil {
		t.Fatalf("GET results: %v", err)
	}
	resBody, _ := io.ReadAll(resResp.Body)
	_ = resResp.Body.Close()
	if resResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("GET results status=%d, want 200; body=%s", resResp.StatusCode, string(resBody))
	}
	if strings.Contains(string(resBody), "SECRET_RUBRIC") || strings.Contains(strings.ToLower(string(resBody)), `"rubric"`) {
		t.Fatalf("rubric leaked in GET results: %s", string(resBody))
	}
}

func TestExamV3HTMLFormProfileAndMultimodalSubmission(t *testing.T) {
	ts, dbRepo := newExamV3TestServer(t)
	ctx := context.Background()

	// 1. HTML form POST /api/exams/generate with repeatable lang_exp_*[], experience_years, exam_duration_mins.
	// Include HX-Request: true alongside Accept: application/json to confirm HTMX still gets HTML.
	form := url.Values{}
	form.Set("name", "Ken Thompson")
	form.Set("email", "ken@athena.dev")
	form.Set("experience_years", "7")
	form.Set("exam_duration_mins", "90")
	form.Set("focus_field", "Systems")
	form.Set("industry", "Infrastructure")
	form.Add("current_stack", "Docker")
	form.Add("lang_exp_name[]", "Rust")
	form.Add("lang_exp_years[]", "4.5")
	form.Add("lang_exp_level[]", "production")
	form.Add("lang_exp_name[]", "SQL")
	form.Add("lang_exp_years[]", "6")
	form.Add("lang_exp_level[]", "expert")
	form.Set("target_language", "Go")
	form.Set("target_goal", "Build distributed Go storage services")

	req, _ := stdhttp.NewRequest(stdhttp.MethodPost, ts.URL+"/api/exams/generate", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("HX-Request", "true")

	client := demoSignedInClient(t, ts.URL, "Form Dev", "formdev@athena.dev")
	client.CheckRedirect = func(*stdhttp.Request, []*stdhttp.Request) error {
		return stdhttp.ErrUseLastResponse
	}

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST form /api/exams/generate: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("HTMX form generate status=%d, want 200; body=%s", resp.StatusCode, string(body))
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("expected text/html for HX-Request: true, got %q", resp.Header.Get("Content-Type"))
	}

	jobMatch := regexp.MustCompile(`/api/jobs/([^"/]+)/stream`).FindStringSubmatch(string(body))
	if len(jobMatch) < 2 {
		t.Fatalf("could not extract jobID from HTML stream panel: %s", string(body))
	}
	sseResp, err := client.Get(ts.URL + "/api/jobs/" + jobMatch[1] + "/stream")
	if err != nil {
		t.Fatalf("GET SSE stream: %v", err)
	}
	sseBytes, _ := io.ReadAll(sseResp.Body)
	_ = sseResp.Body.Close()

	examMatch := regexp.MustCompile(`/exams/(exam-[a-zA-Z0-9-]+)`).FindStringSubmatch(string(sseBytes))
	if len(examMatch) < 2 {
		t.Fatalf("expected /exams/<id> in SSE stream, got: %s", string(sseBytes))
	}
	examID := examMatch[1]

	savedExam, err := dbRepo.GetExam(ctx, examID)
	if err != nil {
		t.Fatalf("GetExam(%s): %v", examID, err)
	}
	if savedExam.DurationMins != 90 {
		t.Fatalf("saved exam duration_mins=%d, want 90", savedExam.DurationMins)
	}

	savedProfile, err := dbRepo.GetProfile(ctx, savedExam.ProfileID)
	if err != nil {
		t.Fatalf("GetProfile(%s): %v", savedExam.ProfileID, err)
	}
	if savedProfile.ExperienceYears != 7 || savedProfile.ExamDurationMins != 90 {
		t.Fatalf("profile years=%d duration=%d, want 7 and 90", savedProfile.ExperienceYears, savedProfile.ExamDurationMins)
	}
	if strings.TrimSpace(savedProfile.Experience) == "" {
		t.Fatalf("expected synthesized Experience label from experience_years=7")
	}
	if len(savedProfile.LanguageExperience) != 2 {
		t.Fatalf("len(LanguageExperience)=%d, want 2", len(savedProfile.LanguageExperience))
	}
	if savedProfile.LanguageExperience[0].Language != "Rust" || savedProfile.LanguageExperience[0].YearsUsed != 4.5 || savedProfile.LanguageExperience[0].Proficiency != "production" {
		t.Fatalf("unexpected LanguageExperience[0]: %+v", savedProfile.LanguageExperience[0])
	}
	for _, skill := range []string{"Docker", "Rust", "SQL"} {
		if !slices.Contains(savedProfile.CurrentStack, skill) {
			t.Fatalf("expected %q in CurrentStack %v", skill, savedProfile.CurrentStack)
		}
	}

	// 2. HTML form submission with choice_<qID>, code_<qID>, and audio_transcript_<qID> returns 303 redirect.
	submitForm := url.Values{}
	for _, q := range savedExam.Questions {
		switch q.EffectiveQuestionType() {
		case domain.QuestionTypeMultipleChoice:
			submitForm.Add("choice_"+q.ID, "Static compile-time contracts")
		case domain.QuestionTypeCoding:
			submitForm.Set("code_"+q.ID, "package main\nfunc main() {}")
		default:
			submitForm.Set("audio_transcript_"+q.ID, "Goroutines use channels and context for safe cancellation.")
			submitForm.Set("audio_duration_"+q.ID, "28")
			submitForm.Set("audio_mime_"+q.ID, "audio/webm")
		}
	}

	subResp, err := client.PostForm(ts.URL+"/api/exams/"+examID+"/submit", submitForm)
	if err != nil {
		t.Fatalf("POST form submit: %v", err)
	}
	_, _ = io.ReadAll(subResp.Body)
	_ = subResp.Body.Close()
	if subResp.StatusCode != stdhttp.StatusSeeOther {
		t.Fatalf("HTML form submit status=%d, want 303 See Other", subResp.StatusCode)
	}
	loc := subResp.Header.Get("Location")
	if !strings.HasPrefix(loc, "/exams/"+examID+"/results") {
		t.Fatalf("redirect Location=%q, want prefix %q", loc, "/exams/"+examID+"/results")
	}

	res, err := dbRepo.GetExamResult(ctx, examID)
	if err != nil {
		t.Fatalf("GetExamResult(%s): %v", examID, err)
	}
	if res.ExamID != examID || len(res.ConceptMastery) == 0 {
		t.Fatalf("unexpected persisted result: %+v", res)
	}
}

func TestExamV3LangExpYearsNaNReturns400(t *testing.T) {
	ts, _ := newExamV3TestServer(t)
	client := demoSignedInClient(t, ts.URL, "Grace Hopper", "grace@athena.dev")

	form := url.Values{}
	form.Set("name", "Grace Hopper")
	form.Set("email", "grace@athena.dev")
	form.Set("experience_years", "6")
	form.Add("lang_exp_name[]", "Go")
	form.Add("lang_exp_years[]", "NaN")
	form.Add("lang_exp_level[]", "working")
	form.Set("target_language", "Rust")
	form.Set("target_goal", "Master Rust ownership")

	req, err := stdhttp.NewRequest(stdhttp.MethodPost, ts.URL+"/api/exams/generate", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST /api/exams/generate: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusBadRequest {
		t.Fatalf("POST /api/exams/generate with lang_exp_years=NaN status=%d, want 400; body=%s", resp.StatusCode, string(body))
	}
}

func TestExamV3UntouchedStarterCodeScoresZero(t *testing.T) {
	ts, dbRepo := newExamV3TestServer(t)
	ctx := context.Background()
	now := time.Now().UTC()

	starter := "func process(ctx context.Context) error {\n\t// TODO: handle context cancellation\n\treturn nil\n}"

	cases := []struct {
		name   string
		asJSON bool
	}{
		{name: "json_with_crlf", asJSON: true},
		{name: "html_form_with_crlf", asJSON: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			profileID := "prof-starter-" + tc.name
			examID := "exam-starter-" + tc.name

			profile := domain.SkillProfile{
				ID:               profileID,
				Name:             "Ada",
				Email:            "ada@athena.dev",
				TargetLanguage:   "Go",
				CurrentStack:     []string{"Python"},
				Experience:       "Senior Engineer (6 yrs)",
				ExperienceYears:  6,
				ExamDurationMins: 30,
				TargetGoal:       "Master Go concurrency",
				CreatedAt:        now,
				UpdatedAt:        now,
			}
			if err := dbRepo.SaveProfile(ctx, profile); err != nil {
				t.Fatalf("SaveProfile: %v", err)
			}

			exam := domain.DiagnosticExam{
				SchemaVersion:  domain.ExamSchemaVersion,
				ID:             examID,
				ProfileID:      profile.ID,
				TargetLanguage: "Go",
				DurationMins:   30,
				Summary:        "Starter code grading test",
				Status:         domain.ExamStatusPending,
				CreatedAt:      now,
				UpdatedAt:      now,
				Questions: []domain.ExamQuestion{
					{
						ID:           "q-code",
						Category:     domain.ExamCategoryCoding,
						QuestionType: domain.QuestionTypeCoding,
						Concept:      "Context Cancellation",
						Difficulty:   "intermediate",
						Prompt:       "Implement context cancellation handling.",
						StarterCode:  starter,
						Rubric:       "context cancellation select done return err",
					},
				},
			}
			if err := dbRepo.SaveExam(ctx, exam); err != nil {
				t.Fatalf("SaveExam: %v", err)
			}

			crlfStarter := strings.ReplaceAll(starter, "\n", "\r\n")
			client := demoSignedInClient(t, ts.URL, "Starter Dev", "starter@athena.dev")
			client.CheckRedirect = func(*stdhttp.Request, []*stdhttp.Request) error {
				return stdhttp.ErrUseLastResponse
			}

			if tc.asJSON {
				payload, _ := json.Marshal(map[string]any{
					"answers": []map[string]any{
						{
							"question_id":   "q-code",
							"question_type": "coding",
							"code":          crlfStarter,
						},
					},
				})
				req, _ := stdhttp.NewRequest(stdhttp.MethodPost, ts.URL+"/api/exams/"+examID+"/submit", bytes.NewReader(payload))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "application/json")
				resp, err := client.Do(req)
				if err != nil {
					t.Fatalf("POST submit JSON: %v", err)
				}
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != stdhttp.StatusOK {
					t.Fatalf("POST submit JSON status=%d, want 200; body=%s", resp.StatusCode, string(body))
				}
			} else {
				form := url.Values{}
				form.Set("code_q-code", crlfStarter)
				resp, err := client.PostForm(ts.URL+"/api/exams/"+examID+"/submit", form)
				if err != nil {
					t.Fatalf("POST submit form: %v", err)
				}
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != stdhttp.StatusSeeOther {
					t.Fatalf("POST submit form status=%d, want 303; body=%s", resp.StatusCode, string(body))
				}
			}

			res, err := dbRepo.GetExamResult(ctx, examID)
			if err != nil {
				t.Fatalf("GetExamResult(%s): %v", examID, err)
			}
			if len(res.QuestionFeedback) != 1 {
				t.Fatalf("len(QuestionFeedback)=%d, want 1", len(res.QuestionFeedback))
			}
			if res.QuestionFeedback[0].Score != 0 {
				t.Fatalf("untouched StarterCode score=%d, want 0 (feedback=%q)", res.QuestionFeedback[0].Score, res.QuestionFeedback[0].Feedback)
			}
		})
	}
}

func TestExamV3MCQNotesFieldCapturedOnFormSubmit(t *testing.T) {
	ts, dbRepo := newExamV3TestServer(t)
	ctx := context.Background()
	now := time.Now().UTC()

	profile := domain.SkillProfile{
		ID:               "prof-mcq-notes",
		Name:             "Barbara Liskov",
		Email:            "barbara@athena.dev",
		TargetLanguage:   "Go",
		CurrentStack:     []string{"Java"},
		Experience:       "Staff Engineer (10 yrs)",
		ExperienceYears:  10,
		ExamDurationMins: 30,
		TargetGoal:       "Master Go resilience patterns",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := dbRepo.SaveProfile(ctx, profile); err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}

	exam := domain.DiagnosticExam{
		SchemaVersion:  domain.ExamSchemaVersion,
		ID:             "exam-mcq-notes",
		ProfileID:      profile.ID,
		TargetLanguage: "Go",
		DurationMins:   30,
		Summary:        "MCQ notes capture test",
		Status:         domain.ExamStatusPending,
		CreatedAt:      now,
		UpdatedAt:      now,
		Questions: []domain.ExamQuestion{
			{
				ID:           "q-mc",
				Category:     domain.ExamCategoryGeneral,
				QuestionType: domain.QuestionTypeMultipleChoice,
				Concept:      "Resilience",
				Difficulty:   "intermediate",
				Prompt:       "Which retry strategy is safest for non-idempotent downstream calls?",
				Choices: []domain.ExamChoice{
					{ID: "a", Label: "A", Text: "Choice A"},
					{ID: "b", Label: "B", Text: "Choice B"},
				},
				Rubric: "idempotency backoff circuitbreaker",
			},
		},
	}
	if err := dbRepo.SaveExam(ctx, exam); err != nil {
		t.Fatalf("SaveExam: %v", err)
	}

	client := demoSignedInClient(t, ts.URL, "MCQ Notes Dev", "mcqnotes@athena.dev")
	client.CheckRedirect = func(*stdhttp.Request, []*stdhttp.Request) error {
		return stdhttp.ErrUseLastResponse
	}

	form := url.Values{}
	form.Add("choice_q-mc", "a")
	form.Set("notes_q-mc", "Use idempotency keys with exponential backoff and a circuitbreaker.")

	resp, err := client.PostForm(ts.URL+"/api/exams/"+exam.ID+"/submit", form)
	if err != nil {
		t.Fatalf("POST submit form: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusSeeOther {
		t.Fatalf("POST submit form status=%d, want 303; body=%s", resp.StatusCode, string(body))
	}

	res, err := dbRepo.GetExamResult(ctx, exam.ID)
	if err != nil {
		t.Fatalf("GetExamResult(%s): %v", exam.ID, err)
	}
	if len(res.QuestionFeedback) != 1 {
		t.Fatalf("len(QuestionFeedback)=%d, want 1", len(res.QuestionFeedback))
	}
	// Primary choice alone ("Choice A") matches 0 rubric keywords -> score 60.
	// Capturing notes_q-mc matches idempotency, backoff, circuitbreaker -> score 90.
	if res.QuestionFeedback[0].Score <= 60 {
		t.Fatalf("expected notes_q-mc to be captured and raise MCQ score above 60, got %d (feedback=%q)", res.QuestionFeedback[0].Score, res.QuestionFeedback[0].Feedback)
	}
}

func TestExamV3ForbiddenReturnsJSONWhenAcceptJSON(t *testing.T) {
	ts, dbRepo := newExamV3TestServer(t)
	ctx := context.Background()
	now := time.Now().UTC()

	_ = demoSignedInClient(t, ts.URL, "Alice Owner", "alice@athena.dev")
	owner, err := dbRepo.GetUserByEmail(ctx, "alice@athena.dev")
	if err != nil {
		t.Fatalf("GetUserByEmail(alice): %v", err)
	}

	profile := domain.SkillProfile{
		ID:               "prof-owner-403",
		UserID:           owner.ID,
		Name:             owner.Name,
		Email:            owner.Email,
		TargetLanguage:   "Go",
		CurrentStack:     []string{"Python"},
		Experience:       "Senior Engineer (6 yrs)",
		ExperienceYears:  6,
		ExamDurationMins: 30,
		TargetGoal:       "Master Go",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := dbRepo.SaveProfile(ctx, profile); err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}

	exam := domain.DiagnosticExam{
		SchemaVersion:  domain.ExamSchemaVersion,
		ID:             "exam-owner-403",
		ProfileID:      profile.ID,
		UserID:         owner.ID,
		TargetLanguage: "Go",
		DurationMins:   30,
		Summary:        "Owned exam",
		Status:         domain.ExamStatusPending,
		CreatedAt:      now,
		UpdatedAt:      now,
		Questions: []domain.ExamQuestion{
			{
				ID:           "q1",
				Category:     domain.ExamCategoryGeneral,
				QuestionType: domain.QuestionTypeAudio,
				Concept:      "Goroutines",
				Difficulty:   "foundational",
				Prompt:       "Explain goroutines.",
			},
		},
	}
	if err := dbRepo.SaveExam(ctx, exam); err != nil {
		t.Fatalf("SaveExam: %v", err)
	}

	otherClient := demoSignedInClient(t, ts.URL, "Bob Intruder", "bob@athena.dev")
	anonClient := &stdhttp.Client{Timeout: 5 * time.Second}

	for _, tc := range []struct {
		name       string
		client     *stdhttp.Client
		wantStatus int
		wantError  string
	}{
		{name: "unauthenticated", client: anonClient, wantStatus: stdhttp.StatusUnauthorized, wantError: "unauthorized"},
		{name: "wrong_user", client: otherClient, wantStatus: stdhttp.StatusForbidden, wantError: "forbidden"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := stdhttp.NewRequest(stdhttp.MethodGet, ts.URL+"/api/exams/"+exam.ID, nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Header.Set("Accept", "application/json")

			resp, err := tc.client.Do(req)
			if err != nil {
				t.Fatalf("GET /api/exams/%s: %v", exam.ID, err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()

			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status=%d, want %d; body=%s", resp.StatusCode, tc.wantStatus, string(body))
			}
			if ct := resp.Header.Get("Content-Type"); !strings.Contains(strings.ToLower(ct), "application/json") {
				t.Fatalf("Content-Type=%q, want application/json", ct)
			}
			var payload map[string]string
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("decode JSON error body: %v; raw=%s", err, string(body))
			}
			if payload["error"] != tc.wantError {
				t.Fatalf("error=%q, want %q; raw=%s", payload["error"], tc.wantError, string(body))
			}
		})
	}
}
