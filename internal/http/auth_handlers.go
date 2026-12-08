package http

import (
	"encoding/json"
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
	userID, ok := s.authMgr.VerifyRequestAuth(r)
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

func sanitizeNextPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") {
		return ""
	}
	if strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, `/\`) || strings.ContainsAny(raw, "\r\n") {
		return ""
	}
	if raw == "/login" || strings.HasPrefix(raw, "/login?") || strings.HasPrefix(raw, "/auth/") {
		return ""
	}
	return raw
}

func loginRedirectURL(r *stdhttp.Request) string {
	if r == nil || r.URL == nil {
		return "/login"
	}
	next := sanitizeNextPath(r.URL.RequestURI())
	if next == "" || next == "/" {
		return "/login"
	}
	return "/login?next=" + url.QueryEscape(next)
}

// requireAuth guards page and API handlers using Athena's HS256 JWT (either
// Authorization: Bearer <jwt> or the HttpOnly athena_session JWT cookie).
func (s *Server) requireAuth(next stdhttp.HandlerFunc) stdhttp.HandlerFunc {
	return func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if s.currentUser(r) == nil {
			if strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true") {
				w.Header().Set("HX-Redirect", loginRedirectURL(r))
				w.WriteHeader(stdhttp.StatusUnauthorized)
				return
			}
			if wantsJSON(r) || strings.HasPrefix(r.URL.Path, "/api/") {
				w.Header().Set("WWW-Authenticate", `Bearer realm="athena"`)
				writeExamJSONError(w, stdhttp.StatusUnauthorized, "unauthorized")
				return
			}
			stdhttp.Redirect(w, r, loginRedirectURL(r), stdhttp.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

// guestOnly redirects already-authenticated users away from /login.
func (s *Server) guestOnly(next stdhttp.HandlerFunc) stdhttp.HandlerFunc {
	return func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		if s.currentUser(r) != nil {
			target := sanitizeNextPath(r.URL.Query().Get("next"))
			if target == "" {
				target = "/"
			}
			stdhttp.Redirect(w, r, target, stdhttp.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

func (s *Server) handleAuthMe(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	u := s.currentUser(r)
	if u == nil {
		w.Header().Set("WWW-Authenticate", `Bearer realm="athena"`)
		writeExamJSONError(w, stdhttp.StatusUnauthorized, "unauthorized")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(stdhttp.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":            u.ID,
		"name":          u.Name,
		"email":         u.Email,
		"gemini_access": u.GeminiAccess,
		"auth_scheme":   "jwt",
	})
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
	nextPath := sanitizeNextPath(r.URL.Query().Get("next"))
	googleEnabled := s.authMgr != nil && s.authMgr.Enabled()
	geminiScope := s.authMgr != nil && s.authMgr.IncludeGeminiScope
	w.Header().Set("Cache-Control", "no-store")
	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.LoginPageWithOptions(googleEnabled, geminiScope, s.allowDemoLogin, s.authMode, errMsg, nextPath))
}

func (s *Server) handleGoogleLogin(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.authMgr == nil || !s.authMgr.Enabled() {
		msg := "Google OAuth is not configured (set GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET)."
		if s.allowDemoLogin {
			msg = "Google OAuth is not configured (set GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET), or use Local Demo Sign-In below."
		}
		stdhttp.Redirect(w, r, "/login?error="+url.QueryEscape(msg), stdhttp.StatusSeeOther)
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

	_, existingErr := s.repo.GetUserByEmail(r.Context(), u.Email)
	isNewUser := errors.Is(existingErr, repo.ErrNotFound)

	saved, err := s.repo.UpsertUser(r.Context(), u)
	if err != nil {
		slog.Error("upsert google user", "email", u.Email, "err", err)
		stdhttp.Redirect(w, r, "/login?error="+url.QueryEscape("Failed to save developer account."), stdhttp.StatusSeeOther)
		return
	}

	slog.Info("user_signed_in", "provider", "google", "user_id", saved.ID, "gemini_access", saved.GeminiAccess, "is_new_user", isNewUser)
	stdhttp.SetCookie(w, s.authMgr.SignSessionCookie(saved.ID))
	target := "/"
	if isNewUser {
		target = "/settings/agy-auth?onboarding=1"
	}
	stdhttp.Redirect(w, r, target, stdhttp.StatusSeeOther)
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
	isNewUser := false
	if existing, err := s.repo.GetUserByEmail(r.Context(), email); err == nil {
		if existing.GoogleSub != "" {
			slog.Warn("blocked demo login takeover attempt on google account", "email", existing.Email)
			stdhttp.Error(w, "this email is linked to Google Sign-In; please continue with Google", stdhttp.StatusForbidden)
			return
		}
	} else if errors.Is(err, repo.ErrNotFound) {
		isNewUser = true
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

	slog.Info("user_signed_in", "provider", "demo", "user_id", saved.ID, "is_new_user", isNewUser)
	cookie := s.authMgr.SignSessionCookie(saved.ID)
	stdhttp.SetCookie(w, cookie)
	if wantsJSON(r) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(stdhttp.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":       cookie.Value,
			"token_type":  "Bearer",
			"is_new_user": isNewUser,
			"user": map[string]any{
				"id":    saved.ID,
				"name":  saved.Name,
				"email": saved.Email,
			},
		})
		return
	}
	target := sanitizeNextPath(r.FormValue("next"))
	if target == "" {
		if isNewUser {
			target = "/settings/agy-auth?onboarding=1"
		} else {
			target = "/"
		}
	}
	stdhttp.Redirect(w, r, target, stdhttp.StatusSeeOther)
}

func (s *Server) handleLogout(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.authMgr != nil {
		stdhttp.SetCookie(w, s.authMgr.ClearSessionCookie())
	}
	stdhttp.Redirect(w, r, "/login", stdhttp.StatusSeeOther)
}
