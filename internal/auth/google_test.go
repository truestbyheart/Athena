package auth_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"athena/internal/auth"
)

func TestAuthURLWithState_Scopes(t *testing.T) {
	t.Run("includes Gemini scope when enabled", func(t *testing.T) {
		mgr := &auth.Manager{
			ClientID:           "client-123",
			ClientSecret:       "secret-xyz",
			RedirectURL:        "http://localhost:8080/auth/google/callback",
			IncludeGeminiScope: true,
		}

		raw := mgr.AuthURLWithState("state-abc")
		parsed, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse AuthURLWithState: %v", err)
		}
		q := parsed.Query()
		if q.Get("client_id") != "client-123" {
			t.Fatalf("expected client_id=client-123, got %q", q.Get("client_id"))
		}
		if q.Get("redirect_uri") != mgr.RedirectURL {
			t.Fatalf("unexpected redirect_uri: %q", q.Get("redirect_uri"))
		}
		if q.Get("response_type") != "code" || q.Get("state") != "state-abc" {
			t.Fatalf("unexpected response_type/state: %v", q)
		}
		scope := q.Get("scope")
		for _, want := range []string{"openid", "email", "profile", auth.GeminiRetrieverScope} {
			if !strings.Contains(scope, want) {
				t.Fatalf("expected scope %q to contain %q", scope, want)
			}
		}
	})

	t.Run("omits Gemini scope when disabled", func(t *testing.T) {
		mgr := &auth.Manager{
			ClientID:           "client-123",
			RedirectURL:        "http://localhost:8080/auth/google/callback",
			IncludeGeminiScope: false,
		}

		parsed, err := url.Parse(mgr.AuthURLWithState("state-def"))
		if err != nil {
			t.Fatalf("parse AuthURLWithState: %v", err)
		}
		scope := parsed.Query().Get("scope")
		if strings.Contains(scope, auth.GeminiRetrieverScope) {
			t.Fatalf("did not expect Gemini scope when IncludeGeminiScope=false, got %q", scope)
		}
		for _, want := range []string{"openid", "email", "profile"} {
			if !strings.Contains(scope, want) {
				t.Fatalf("expected scope %q to contain %q", scope, want)
			}
		}
	})
}

func TestExchangeAndFetchUser_MockEndpoints(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		if r.Form.Get("code") != "good-code" ||
			r.Form.Get("client_id") != "cid" ||
			r.Form.Get("client_secret") != "csec" ||
			r.Form.Get("grant_type") != "authorization_code" {
			http.Error(w, "invalid token request", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"access_token": "mock-access-token",
			"token_type":   "Bearer",
			"scope":        "openid email profile " + auth.GeminiRetrieverScope,
		})
	})
	mux.HandleFunc("GET /userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mock-access-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sub":            "10987654321",
			"name":           "Ada Lovelace",
			"email":          "Ada@Example.com",
			"email_verified": true,
			"picture":        "https://example.com/ada.png",
		})
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	mgr := &auth.Manager{
		ClientID:           "cid",
		ClientSecret:       "csec",
		RedirectURL:        "http://localhost:8080/auth/google/callback",
		IncludeGeminiScope: true,
		SessionSecret:      "super-secret",
		HTTPClient:         srv.Client(),
		TokenURL:           srv.URL + "/token",
		UserInfoURL:        srv.URL + "/userinfo",
	}

	user, err := mgr.ExchangeAndFetchUser(context.Background(), "good-code")
	if err != nil {
		t.Fatalf("ExchangeAndFetchUser: %v", err)
	}
	if user.ID != "google-10987654321" || user.GoogleSub != "10987654321" {
		t.Fatalf("unexpected user ID/sub: %+v", user)
	}
	if user.Name != "Ada Lovelace" || user.Email != "ada@example.com" || user.AvatarURL != "https://example.com/ada.png" {
		t.Fatalf("unexpected user profile: %+v", user)
	}
	if !user.GeminiAccess {
		t.Fatalf("expected GeminiAccess=true when IncludeGeminiScope=true")
	}

	// Bad auth code must fail cleanly without leaking client secret.
	_, err = mgr.ExchangeAndFetchUser(context.Background(), "bad-code")
	if err == nil {
		t.Fatalf("expected error for bad-code")
	}
	if strings.Contains(err.Error(), "csec") {
		t.Fatalf("error message leaked client secret: %v", err)
	}

	// Empty code must fail.
	if _, err := mgr.ExchangeAndFetchUser(context.Background(), "   "); err == nil {
		t.Fatalf("expected error for empty code")
	}
}

func TestSessionAndStateCookies(t *testing.T) {
	mgr := &auth.Manager{
		SessionSecret: "test-hmac-secret-key",
	}

	// Session cookie round-trip.
	sessionCookie := mgr.SignSessionCookie("user-42")
	if sessionCookie.Name != auth.SessionCookieName {
		t.Fatalf("expected cookie name %q, got %q", auth.SessionCookieName, sessionCookie.Name)
	}
	if !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("expected HttpOnly + SameSite=Lax cookie, got %+v", sessionCookie)
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(sessionCookie)
	userID, ok := mgr.VerifySessionCookie(req)
	if !ok || userID != "user-42" {
		t.Fatalf("expected verified user-42, got (%q, %v)", userID, ok)
	}

	// Tampered cookie must be rejected.
	tampered := *sessionCookie
	tampered.Value = sessionCookie.Value + "x"
	badReq := httptest.NewRequest(http.MethodGet, "/", nil)
	badReq.AddCookie(&tampered)
	if _, ok := mgr.VerifySessionCookie(badReq); ok {
		t.Fatalf("expected tampered session cookie to fail verification")
	}

	// Different secret must reject cookie.
	otherMgr := &auth.Manager{SessionSecret: "different-secret"}
	if _, ok := otherMgr.VerifySessionCookie(req); ok {
		t.Fatalf("expected verification with different secret to fail")
	}

	// Empty secret must fail closed.
	emptySecretMgr := &auth.Manager{}
	if _, ok := emptySecretMgr.VerifySessionCookie(req); ok {
		t.Fatalf("expected empty secret manager to fail closed")
	}

	// State cookie CSRF verification.
	state, err := auth.GenerateState()
	if err != nil || state == "" {
		t.Fatalf("GenerateState failed: %q, %v", state, err)
	}
	stateCookie := mgr.SignStateCookie(state)
	cbReq := httptest.NewRequest(http.MethodGet, "/auth/google/callback?state="+state, nil)
	cbReq.AddCookie(stateCookie)

	if !mgr.VerifyState(cbReq, state) {
		t.Fatalf("expected valid state cookie to pass VerifyState")
	}
	if mgr.VerifyState(cbReq, "wrong-state") {
		t.Fatalf("expected mismatched state to fail VerifyState")
	}
	if mgr.VerifyState(cbReq, "") {
		t.Fatalf("expected empty state to fail VerifyState")
	}

	// Domain separation: a signed state cookie must NEVER verify as a session cookie.
	replayReq := httptest.NewRequest(http.MethodGet, "/", nil)
	replayReq.AddCookie(&http.Cookie{
		Name:  auth.SessionCookieName,
		Value: stateCookie.Value,
	})
	if _, ok := mgr.VerifySessionCookie(replayReq); ok {
		t.Fatalf("state cookie value was accepted as a session cookie")
	}
}
