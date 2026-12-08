package http

import (
	"context"
	"encoding/json"
	"log/slog"
	stdhttp "net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"athena/internal/agent"
	"athena/internal/repo"
	"athena/internal/ui"
)

var safeModelNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

func (s *Server) restoreAgyAuthFromDB() {
	if s.repo == nil || s.agyAuth == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rec, found, err := s.repo.GetAgyAuthState(ctx)
	if err != nil {
		slog.Warn("restore agy auth state from db failed", "err", err)
		return
	}
	if found {
		s.agyAuth.RestorePersisted(rec.Connected, rec.Message, rec.CheckedAt)
	}
}

func (s *Server) persistAgyAuthStatus(st agent.AgyAuthStatus) {
	if s.repo == nil {
		return
	}
	if st.State == agent.AgyAuthStarting || st.State == agent.AgyAuthAwaitingCode || st.State == agent.AgyAuthVerifying {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
	defer cancel()
	rec := repo.AgyAuthRecord{
		Connected: st.State == agent.AgyAuthAuthenticated,
		Message:   st.Message,
		CheckedAt: st.UpdatedAt,
	}
	if err := s.repo.SaveAgyAuthState(ctx, rec); err != nil {
		slog.Warn("persist agy auth state failed", "connected", rec.Connected, "err", err)
	}
}

// isAgyAuthConnected reports whether Antigravity CLI login is marked active in
// the database (falling back to in-memory manager state if no DB record exists).
func (s *Server) isAgyAuthConnected(ctx context.Context) bool {
	if s.repo != nil {
		rec, found, err := s.repo.GetAgyAuthState(ctx)
		if err == nil {
			if found {
				return rec.Connected
			}
		} else {
			slog.Warn("read agy auth state from db failed", "err", err)
		}
	}
	if s.agyAuth != nil {
		return s.agyAuth.Status().State == agent.AgyAuthAuthenticated
	}
	return false
}

func (s *Server) getRuntimeSettings() (model, effort, mode string) {
	if s.runner == nil {
		return "gemini-4-neon-medium", "", "accept-edits"
	}
	return s.runner.GetRuntimeSettings()
}

// requireAgyLogin blocks AI-dependent activities when Antigravity login is
// required and not currently marked active in the database.
func (s *Server) requireAgyLogin(w stdhttp.ResponseWriter, r *stdhttp.Request) bool {
	if !s.requireAgyAuth.Load() {
		return true
	}
	if s.isAgyAuthConnected(r.Context()) {
		return true
	}

	const msg = "Antigravity CLI sign-in is required before starting AI-powered activities."
	w.Header().Set("X-Athena-Agy-Auth-Required", "1")
	if wantsJSON(r) {
		writeExamJSON(w, stdhttp.StatusForbidden, map[string]any{
			"error":    msg,
			"code":     "agy_auth_required",
			"auth_url": "/settings/agy-auth",
		})
		return false
	}
	if isHTMXRequest(r) {
		renderComponent(r.Context(), w, stdhttp.StatusForbidden, ui.AgyAuthRequiredBanner(msg))
		return false
	}
	stdhttp.Redirect(w, r, "/settings/agy-auth?required=1", stdhttp.StatusSeeOther)
	return false
}

func isAgyOnboardingRequest(r *stdhttp.Request) bool {
	if r == nil {
		return false
	}
	v := strings.TrimSpace(r.URL.Query().Get("onboarding"))
	if v == "1" || strings.EqualFold(v, "true") {
		return true
	}
	if r.Form != nil {
		fv := strings.TrimSpace(r.Form.Get("onboarding"))
		if fv == "1" || strings.EqualFold(fv, "true") {
			return true
		}
	}
	if cur := strings.TrimSpace(r.Header.Get("HX-Current-URL")); cur != "" {
		if u, err := url.Parse(cur); err == nil {
			cv := strings.TrimSpace(u.Query().Get("onboarding"))
			if cv == "1" || strings.EqualFold(cv, "true") {
				return true
			}
		}
	}
	return false
}

func (s *Server) handleAgyAuthPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	user := s.currentUser(r)
	model, effort, mode := s.getRuntimeSettings()
	onboarding := isAgyOnboardingRequest(r)

	var st agent.AgyAuthStatus
	if s.agyAuth != nil && s.interactiveAgyOAuthEnabled() {
		st, _ = s.agyAuth.Check(r.Context(), false)
	} else if !s.interactiveAgyOAuthEnabled() {
		st = agent.AgyAuthStatus{
			State:   agent.AgyAuthAuthenticated,
			Message: "API-key runtime mode active; interactive Antigravity OAuth is not required.",
		}
	}
	ctx := ui.WithAgyAuthState(r.Context(), s.requireAgyAuth.Load(), st.State == agent.AgyAuthAuthenticated)
	renderComponent(ctx, w, stdhttp.StatusOK, ui.AgyAuthPageWithOnboarding(user, st, s.getAuthMode(), model, effort, mode, onboarding))
}

func (s *Server) handleAgyAuthSettings(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		stdhttp.Error(w, "invalid form payload", stdhttp.StatusBadRequest)
		return
	}
	onboarding := isAgyOnboardingRequest(r)
	if s.requireAgyAuth.Load() && !s.isAgyAuthConnected(r.Context()) {
		w.Header().Set("X-Athena-Agy-Auth-Required", "1")
		if wantsJSON(r) {
			writeExamJSON(w, stdhttp.StatusForbidden, map[string]any{
				"error":    "please complete Antigravity sign-in before selecting your model",
				"code":     "agy_auth_required",
				"auth_url": "/settings/agy-auth",
			})
			return
		}
		if isHTMXRequest(r) {
			var st agent.AgyAuthStatus
			if s.agyAuth != nil {
				st = s.agyAuth.Status()
			}
			curModel, curEffort, curMode := s.getRuntimeSettings()
			ctx := ui.WithAgyAuthState(r.Context(), s.requireAgyAuth.Load(), false)
			renderComponent(ctx, w, stdhttp.StatusForbidden, ui.AgyUnifiedCard(st, s.getAuthMode(), curModel, curEffort, curMode, false, onboarding))
			return
		}
		stdhttp.Error(w, "please complete Antigravity sign-in before selecting your model", stdhttp.StatusForbidden)
		return
	}
	model := strings.TrimSpace(r.FormValue("model"))
	effort := strings.TrimSpace(r.FormValue("effort"))
	mode := strings.TrimSpace(r.FormValue("mode"))
	switch mode {
	case "accept-edits", "auto", "plan":
	default:
		mode = "accept-edits"
	}
	switch effort {
	case "", "low", "medium", "high", "xhigh", "max":
	default:
		effort = ""
	}
	if model == "" {
		model = "gemini-4-neon-medium"
	}
	if !safeModelNamePattern.MatchString(model) {
		stdhttp.Error(w, "invalid model identifier", stdhttp.StatusBadRequest)
		return
	}
	if s.repo != nil {
		if err := s.repo.SaveAgyRuntimeSettings(r.Context(), model, effort, mode); err != nil {
			slog.Error("persist agy runtime settings failed", "err", err)
			stdhttp.Error(w, "failed to save AI settings", stdhttp.StatusInternalServerError)
			return
		}
	}
	if s.runner != nil {
		s.runner.SetRuntimeSettings(model, effort, mode)
	}
	userID := ""
	if u := s.currentUser(r); u != nil {
		userID = u.ID
	}
	slog.Info("agy_runtime_settings_updated",
		"req_id", RequestIDFromContext(r.Context()),
		"user_id", userID,
		"model", model,
		"effort", effort,
		"mode", mode,
	)
	if wantsJSON(r) {
		writeExamJSON(w, stdhttp.StatusOK, map[string]any{
			"model":  model,
			"effort": effort,
			"mode":   mode,
		})
		return
	}
	if onboarding {
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true") {
			w.Header().Set("HX-Redirect", "/")
			w.WriteHeader(stdhttp.StatusOK)
			return
		}
		stdhttp.Redirect(w, r, "/", stdhttp.StatusSeeOther)
		return
	}
	var st agent.AgyAuthStatus
	if s.agyAuth != nil {
		st = s.agyAuth.Status()
	}
	ctx := ui.WithAgyAuthState(r.Context(), s.requireAgyAuth.Load(), st.State == agent.AgyAuthAuthenticated)
	renderComponent(ctx, w, stdhttp.StatusOK, ui.AgyUnifiedCard(st, s.getAuthMode(), model, effort, mode, true, false))
}

func (s *Server) renderAgyAuthFragment(w stdhttp.ResponseWriter, r *stdhttp.Request, st agent.AgyAuthStatus) {
	onboarding := isAgyOnboardingRequest(r)
	model, effort, mode := s.getRuntimeSettings()
	ctx := ui.WithAgyAuthState(r.Context(), s.requireAgyAuth.Load(), st.State == agent.AgyAuthAuthenticated)
	renderComponent(ctx, w, stdhttp.StatusOK, ui.AgyUnifiedCard(st, s.getAuthMode(), model, effort, mode, false, onboarding))
}

func (s *Server) handleAgyAuthStatus(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	var st agent.AgyAuthStatus
	if s.agyAuth != nil {
		st = s.agyAuth.Status()
	}
	if wantsJSON(r) {
		writeExamJSON(w, stdhttp.StatusOK, map[string]any{
			"state":      st.State,
			"connected":  st.State == agent.AgyAuthAuthenticated,
			"auth_url":   st.AuthURL,
			"message":    st.Message,
			"updated_at": st.UpdatedAt,
		})
		return
	}
	s.renderAgyAuthFragment(w, r, st)
}

func (s *Server) handleAgyAuthCheck(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	st, _ := s.agyAuth.Check(r.Context(), true)
	if wantsJSON(r) {
		writeExamJSON(w, stdhttp.StatusOK, map[string]any{
			"state":      st.State,
			"connected":  st.State == agent.AgyAuthAuthenticated,
			"auth_url":   st.AuthURL,
			"message":    st.Message,
			"updated_at": st.UpdatedAt,
		})
		return
	}
	s.renderAgyAuthFragment(w, r, st)
}

func (s *Server) handleAgyAuthStart(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if !s.interactiveAgyOAuthEnabled() {
		const msg = "Interactive Antigravity OAuth is disabled in API-key runtime mode."
		if wantsJSON(r) {
			writeExamJSONError(w, stdhttp.StatusConflict, msg)
			return
		}
		stdhttp.Error(w, msg, stdhttp.StatusConflict)
		return
	}
	userID := ""
	if u := s.currentUser(r); u != nil {
		userID = u.ID
	}
	slog.Info("agy_auth_start_requested", "req_id", RequestIDFromContext(r.Context()), "user_id", userID)
	st, err := s.agyAuth.Start(r.Context())
	if wantsJSON(r) {
		code := stdhttp.StatusOK
		if err != nil {
			code = stdhttp.StatusInternalServerError
		}
		writeExamJSON(w, code, st)
		return
	}
	s.renderAgyAuthFragment(w, r, st)
}

func (s *Server) handleAgyAuthCode(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if !s.interactiveAgyOAuthEnabled() {
		const msg = "Interactive Antigravity OAuth is disabled in API-key runtime mode."
		if wantsJSON(r) {
			writeExamJSONError(w, stdhttp.StatusConflict, msg)
			return
		}
		stdhttp.Error(w, msg, stdhttp.StatusConflict)
		return
	}
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	var rawCode string
	if strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		var body struct {
			Code string `json:"code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			if wantsJSON(r) {
				writeExamJSONError(w, stdhttp.StatusBadRequest, "invalid JSON payload")
				return
			}
			stdhttp.Error(w, "invalid JSON payload", stdhttp.StatusBadRequest)
			return
		}
		rawCode = body.Code
	} else {
		if err := r.ParseForm(); err != nil {
			stdhttp.Error(w, "invalid form payload", stdhttp.StatusBadRequest)
			return
		}
		rawCode = r.FormValue("code")
	}

	st, err := s.agyAuth.SubmitCode(r.Context(), rawCode)
	if wantsJSON(r) {
		if err != nil {
			writeExamJSON(w, stdhttp.StatusBadRequest, map[string]any{
				"error":  err.Error(),
				"status": st,
			})
			return
		}
		writeExamJSON(w, stdhttp.StatusOK, st)
		return
	}
	if err != nil && st.State != "error" {
		st.Message = err.Error()
	}
	s.renderAgyAuthFragment(w, r, st)
}
