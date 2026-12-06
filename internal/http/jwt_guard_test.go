package http_test

import (
	"encoding/json"
	"io"
	stdhttp "net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestJWTRouteGuardsAndFrontendRedirects(t *testing.T) {
	env := newTestEnv(t, "nonexistent-agy-binary-xyz")
	ts := httptest.NewServer(env.server)
	defer ts.Close()

	noRedirect := &stdhttp.Client{
		CheckRedirect: func(*stdhttp.Request, []*stdhttp.Request) error {
			return stdhttp.ErrUseLastResponse
		},
	}

	// 1. Unauthenticated GET / redirects directly to /login.
	resp, err := noRedirect.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("GET / unauthenticated: status=%d location=%q, want 303 /login", resp.StatusCode, resp.Header.Get("Location"))
	}

	// 2. Unauthenticated deep page routes redirect to /login?next=<encoded>.
	for _, tc := range []struct {
		path     string
		wantNext string
	}{
		{"/kb", "/login?next=%2Fkb"},
		{"/exams/exam-123", "/login?next=%2Fexams%2Fexam-123"},
		{"/dashboard/path-123", "/login?next=%2Fdashboard%2Fpath-123"},
	} {
		r, err := noRedirect.Get(ts.URL + tc.path)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.path, err)
		}
		_ = r.Body.Close()
		if r.StatusCode != stdhttp.StatusSeeOther || r.Header.Get("Location") != tc.wantNext {
			t.Errorf("GET %s unauthenticated: status=%d location=%q, want 303 %q", tc.path, r.StatusCode, r.Header.Get("Location"), tc.wantNext)
		}
	}

	// 3. Unauthenticated HTMX partial requests get 401 + HX-Redirect so HTMX navigates cleanly.
	hxReq, _ := stdhttp.NewRequest(stdhttp.MethodGet, ts.URL+"/kb", nil)
	hxReq.Header.Set("HX-Request", "true")
	hxResp, err := noRedirect.Do(hxReq)
	if err != nil {
		t.Fatalf("HTMX GET /kb: %v", err)
	}
	_ = hxResp.Body.Close()
	if hxResp.StatusCode != stdhttp.StatusUnauthorized || hxResp.Header.Get("HX-Redirect") != "/login?next=%2Fkb" {
		t.Fatalf("HTMX GET /kb: status=%d HX-Redirect=%q, want 401 /login?next=%%2Fkb", hxResp.StatusCode, hxResp.Header.Get("HX-Redirect"))
	}

	// 4. Unauthenticated backend API routes return 401 JSON + WWW-Authenticate: Bearer.
	for _, apiPath := range []string{"/api/auth/me", "/api/kb/sources", "/api/kb/search?lang=go&q=test"} {
		apiResp, err := noRedirect.Get(ts.URL + apiPath)
		if err != nil {
			t.Fatalf("GET %s: %v", apiPath, err)
		}
		body, _ := io.ReadAll(apiResp.Body)
		_ = apiResp.Body.Close()
		if apiResp.StatusCode != stdhttp.StatusUnauthorized {
			t.Errorf("GET %s unauthenticated: status=%d, want 401; body=%s", apiPath, apiResp.StatusCode, string(body))
		}
		if !strings.Contains(apiResp.Header.Get("WWW-Authenticate"), "Bearer") {
			t.Errorf("GET %s missing WWW-Authenticate Bearer header", apiPath)
		}
	}

	// 5. POST /auth/demo with Accept: application/json returns a real 3-segment HS256 JWT.
	tokenReq, _ := stdhttp.NewRequest(stdhttp.MethodPost, ts.URL+"/auth/demo", strings.NewReader(url.Values{
		"name":  {"JWT Dev"},
		"email": {"jwt@athena.dev"},
	}.Encode()))
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokenReq.Header.Set("Accept", "application/json")
	tokenResp, err := noRedirect.Do(tokenReq)
	if err != nil {
		t.Fatalf("POST /auth/demo (JSON): %v", err)
	}
	tokenBody, _ := io.ReadAll(tokenResp.Body)
	_ = tokenResp.Body.Close()
	if tokenResp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST /auth/demo (JSON): status=%d body=%s", tokenResp.StatusCode, string(tokenBody))
	}
	var tokenPayload struct {
		Token     string `json:"token"`
		TokenType string `json:"token_type"`
	}
	if err := json.Unmarshal(tokenBody, &tokenPayload); err != nil {
		t.Fatalf("decode token payload: %v", err)
	}
	if tokenPayload.TokenType != "Bearer" || len(strings.Split(tokenPayload.Token, ".")) != 3 {
		t.Fatalf("unexpected JWT payload: %+v", tokenPayload)
	}

	// 6. Calling guarded backend API & page routes with Authorization: Bearer <jwt> succeeds.
	meReq, _ := stdhttp.NewRequest(stdhttp.MethodGet, ts.URL+"/api/auth/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+tokenPayload.Token)
	meResp, err := noRedirect.Do(meReq)
	if err != nil {
		t.Fatalf("GET /api/auth/me: %v", err)
	}
	meBody, _ := io.ReadAll(meResp.Body)
	_ = meResp.Body.Close()
	if meResp.StatusCode != stdhttp.StatusOK || !strings.Contains(string(meBody), `"jwt@athena.dev"`) {
		t.Fatalf("GET /api/auth/me with Bearer JWT: status=%d body=%s", meResp.StatusCode, string(meBody))
	}

	// 7. Tampered Bearer JWT is rejected with 401.
	badMeReq, _ := stdhttp.NewRequest(stdhttp.MethodGet, ts.URL+"/api/auth/me", nil)
	badMeReq.Header.Set("Authorization", "Bearer "+tokenPayload.Token+"tampered")
	badMeResp, err := noRedirect.Do(badMeReq)
	if err != nil {
		t.Fatalf("GET /api/auth/me tampered: %v", err)
	}
	_ = badMeResp.Body.Close()
	if badMeResp.StatusCode != stdhttp.StatusUnauthorized {
		t.Fatalf("tampered Bearer JWT: status=%d, want 401", badMeResp.StatusCode)
	}

	// 8. Authenticated user visiting /login is redirected to / (guestOnly) and open-redirect is blocked.
	loginReq, _ := stdhttp.NewRequest(stdhttp.MethodGet, ts.URL+"/login?next=//evil.example.com", nil)
	loginReq.Header.Set("Authorization", "Bearer "+tokenPayload.Token)
	loginResp, err := noRedirect.Do(loginReq)
	if err != nil {
		t.Fatalf("GET /login authenticated: %v", err)
	}
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != stdhttp.StatusSeeOther || loginResp.Header.Get("Location") != "/" {
		t.Fatalf("authenticated GET /login?next=//evil: status=%d location=%q, want 303 /", loginResp.StatusCode, loginResp.Header.Get("Location"))
	}

	// 9. Safe relative next path is honored on POST /auth/demo.
	nextFormReq, _ := stdhttp.NewRequest(stdhttp.MethodPost, ts.URL+"/auth/demo", strings.NewReader(url.Values{
		"name":  {"JWT Dev"},
		"email": {"jwt@athena.dev"},
		"next":  {"/kb"},
	}.Encode()))
	nextFormReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	nextFormResp, err := noRedirect.Do(nextFormReq)
	if err != nil {
		t.Fatalf("POST /auth/demo with next=/kb: %v", err)
	}
	_ = nextFormResp.Body.Close()
	if nextFormResp.StatusCode != stdhttp.StatusSeeOther || nextFormResp.Header.Get("Location") != "/kb" {
		t.Fatalf("POST /auth/demo next=/kb: status=%d location=%q, want 303 /kb", nextFormResp.StatusCode, nextFormResp.Header.Get("Location"))
	}
}
