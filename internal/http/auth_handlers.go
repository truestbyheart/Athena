package http

import (
	"errors"
	"log/slog"
	stdhttp "net/http"
	"net/url"
	"strings"
	"time"

	"athena/internal/auth"
	"athena/internal/domain"
	"athena/internal/repo"
	"athena/internal/ui"
)

func (s *Server) currentUser(r *stdhttp.Request) *domain.User {
	if s.authMgr == nil {
		return nil
	}
	userID, ok := s.authMgr.VerifySessionCookie(r)
	if !ok {
		return nil
	}
	u, err := s.repo.GetUserByID(r.Context(), userID)
	if err != nil {
		if !errors.Is(err, repo.ErrNotFound) {
			slog.Warn("load session user failed", "user_id", userID, "err", err)
		}
		return nil
	}
	return &u
}

func (s *Server) requireOwner(w stdhttp.ResponseWriter, r *stdhttp.Request, resourceUserID string) bool {
	if strings.TrimSpace(resourceUserID) == "" {
		return true
	}
	u := s.currentUser(r)
	if u == nil || u.ID != resourceUserID {
		if wantsJSON(r) {
			writeExamJSONError(w, stdhttp.StatusForbidden, "forbidden")
		} else {
			stdhttp.Error(w, "forbidden", stdhttp.StatusForbidden)
		}
		return false
	}
	return true
}

func (s *Server) requireProfileOwner(w stdhttp.ResponseWriter, r *stdhttp.Request, profileID string) bool {
	if strings.TrimSpace(profileID) == "" {
		return true
	}
	profile, err := s.repo.GetProfile(r.Context(), profileID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			return true
		}
		slog.Error("load profile for ownership check", "profile_id", profileID, "err", err)
		if wantsJSON(r) {
			writeExamJSONError(w, stdhttp.StatusInternalServerError, "internal error")
		} else {
			stdhttp.Error(w, "internal error", stdhttp.StatusInternalServerError)
		}
		return false
	}
	return s.requireOwner(w, r, profile.UserID)
}

func (s *Server) handleLoginPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	errMsg := strings.TrimSpace(r.URL.Query().Get("error"))
	googleEnabled := s.authMgr != nil && s.authMgr.Enabled()
	geminiScope := s.authMgr != nil && s.authMgr.IncludeGeminiScope
	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.LoginPage(googleEnabled, geminiScope, s.authMode, errMsg))
}

func (s *Server) handleGoogleLogin(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.authMgr == nil || !s.authMgr.Enabled() {
		stdhttp.Redirect(w, r, "/login?error="+url.QueryEscape("Google OAuth is not configured (set GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET), or use Local Demo Sign-In below."), stdhttp.StatusSeeOther)
		return
	}

	state, err := auth.GenerateState()
	if err != nil {
		slog.Error("generate oauth state", "err", err)
		stdhttp.Redirect(w, r, "/login?error="+url.QueryEscape("Failed to start Google sign-in."), stdhttp.StatusSeeOther)
		return
	}

	stdhttp.SetCookie(w, s.authMgr.SignStateCookie(state))
	stdhttp.Redirect(w, r, s.authMgr.AuthURLWithState(state), stdhttp.StatusFound)
}

func (s *Server) handleGoogleCallback(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.authMgr == nil || !s.authMgr.Enabled() {
		stdhttp.Redirect(w, r, "/login?error="+url.QueryEscape("Google OAuth is not configured."), stdhttp.StatusSeeOther)
		return
	}

	if oauthErr := strings.TrimSpace(r.URL.Query().Get("error")); oauthErr != "" {
		slog.Warn("google oauth callback returned error", "oauth_error", oauthErr)
		stdhttp.Redirect(w, r, "/login?error="+url.QueryEscape("Google sign-in was cancelled or denied."), stdhttp.StatusSeeOther)
		return
	}

	state := strings.TrimSpace(r.URL.Query().Get("state"))
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if !s.authMgr.VerifyState(r, state) {
		slog.Warn("google oauth invalid state")
		stdhttp.Redirect(w, r, "/login?error="+url.QueryEscape("Invalid OAuth state. Please try signing in again."), stdhttp.StatusSeeOther)
		return
	}
	stdhttp.SetCookie(w, s.authMgr.ClearStateCookie())

	u, err := s.authMgr.ExchangeAndFetchUser(r.Context(), code)
	if err != nil {
		slog.Error("google oauth exchange failed", "err", err)
		stdhttp.Redirect(w, r, "/login?error="+url.QueryEscape("Google sign-in failed. Please try again."), stdhttp.StatusSeeOther)
		return
	}
	if strings.TrimSpace(u.ID) == "" {
		u.ID = newID("usr")
	}

	saved, err := s.repo.UpsertUser(r.Context(), u)
	if err != nil {
		slog.Error("upsert google user", "email", u.Email, "err", err)
		stdhttp.Redirect(w, r, "/login?error="+url.QueryEscape("Failed to save developer account."), stdhttp.StatusSeeOther)
		return
	}

	slog.Info("user_signed_in", "provider", "google", "user_id", saved.ID, "gemini_access", saved.GeminiAccess)
	stdhttp.SetCookie(w, s.authMgr.SignSessionCookie(saved.ID))
	stdhttp.Redirect(w, r, "/", stdhttp.StatusSeeOther)
}

func (s *Server) handleDemoLogin(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if !s.allowDemoLogin {
		stdhttp.Error(w, "demo login is disabled when Google OAuth is active", stdhttp.StatusForbidden)
		return
	}
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		stdhttp.Redirect(w, r, "/login?error="+url.QueryEscape("Invalid form submission."), stdhttp.StatusSeeOther)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	email := strings.TrimSpace(r.FormValue("email"))
	if name == "" {
		name = "Athena Developer"
	}
	if email == "" {
		email = "developer@athena.local"
	}

	// Never allow demo login to adopt an existing Google OAuth user account.
	if existing, err := s.repo.GetUserByEmail(r.Context(), email); err == nil && existing.GoogleSub != "" {
		slog.Warn("blocked demo login takeover attempt on google account", "email", existing.Email)
		stdhttp.Error(w, "this email is linked to Google Sign-In; please continue with Google", stdhttp.StatusForbidden)
		return
	}

	now := time.Now().UTC()
	saved, err := s.repo.UpsertUser(r.Context(), domain.User{
		ID:           newID("usr"),
		Name:         name,
		Email:        email,
		GeminiAccess: true,
		CreatedAt:    now,
		UpdatedAt:    now,
	})
	if err != nil {
		slog.Error("upsert demo user", "err", err)
		stdhttp.Redirect(w, r, "/login?error="+url.QueryEscape("Failed to sign in."), stdhttp.StatusSeeOther)
		return
	}

	slog.Info("user_signed_in", "provider", "demo", "user_id", saved.ID)
	stdhttp.SetCookie(w, s.authMgr.SignSessionCookie(saved.ID))
	stdhttp.Redirect(w, r, "/", stdhttp.StatusSeeOther)
}

func (s *Server) handleLogout(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.authMgr != nil {
		stdhttp.SetCookie(w, s.authMgr.ClearSessionCookie())
	}
	stdhttp.Redirect(w, r, "/login", stdhttp.StatusSeeOther)
}
