package http

import (
	"encoding/json"
	"log/slog"
	stdhttp "net/http"
	"net/url"
	"regexp"
	"strings"

	"athena/internal/agent"
	"athena/internal/ui"
)

var safeModelNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

func isAgyOnboardingRequest(r *stdhttp.Request) bool {
	if r == nil {
		return false
	}
	for _, raw := range []string{r.URL.Query().Get("onboarding"), r.FormValue("onboarding")} {
		v := strings.TrimSpace(raw)
		if v == "1" || strings.EqualFold(v, "true") {
			return true
		}
	}
	if cur := strings.TrimSpace(r.Header.Get("HX-Current-URL")); cur != "" {
		if u, err := url.Parse(cur); err == nil {
			v := strings.TrimSpace(u.Query().Get("onboarding"))
			if v == "1" || strings.EqualFold(v, "true") {
				return true
			}
		}
	}
	return false
}

func (s *Server) handleAgyAuthPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	user := s.currentUser(r)
	model, effort, mode := s.runner.GetRuntimeSettings()
	onboarding := isAgyOnboardingRequest(r)
	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.AgyAuthPageWithOnboarding(user, s.agyAuth.Status(), s.authMode, model, effort, mode, onboarding))
}

func (s *Server) handleAgyAuthSettings(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		stdhttp.Error(w, "invalid form payload", stdhttp.StatusBadRequest)
		return
	}
	onboarding := isAgyOnboardingRequest(r)
	if onboarding && s.agyAuth != nil && s.agyAuth.Status().State != agent.AgyAuthAuthenticated {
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
		if err := s.repo.SetAppSetting(r.Context(), "agy_model", model); err != nil {
			slog.Error("persist agy_model failed", "err", err)
			stdhttp.Error(w, "failed to save AI settings", stdhttp.StatusInternalServerError)
			return
		}
		if err := s.repo.SetAppSetting(r.Context(), "agy_effort", effort); err != nil {
			slog.Error("persist agy_effort failed", "err", err)
			stdhttp.Error(w, "failed to save AI settings", stdhttp.StatusInternalServerError)
			return
		}
		if err := s.repo.SetAppSetting(r.Context(), "agy_mode", mode); err != nil {
			slog.Error("persist agy_mode failed", "err", err)
			stdhttp.Error(w, "failed to save AI settings", stdhttp.StatusInternalServerError)
			return
		}
	}
	s.runner.SetRuntimeSettings(model, effort, mode)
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
	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.AgySettingsCard(model, effort, mode, true))
}

func (s *Server) renderAgyAuthFragment(w stdhttp.ResponseWriter, r *stdhttp.Request, st agent.AgyAuthStatus) {
	onboarding := isAgyOnboardingRequest(r)
	if onboarding && st.State == agent.AgyAuthAuthenticated {
		model, effort, mode := s.runner.GetRuntimeSettings()
		renderComponent(r.Context(), w, stdhttp.StatusOK, ui.AgyAuthCardWithUnlockedSettings(st, model, effort, mode, true))
		return
	}
	renderComponent(r.Context(), w, stdhttp.StatusOK, ui.AgyAuthCardWithMode(st, onboarding))
}

func (s *Server) handleAgyAuthStatus(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	st := s.agyAuth.Status()
	if wantsJSON(r) {
		writeExamJSON(w, stdhttp.StatusOK, st)
		return
	}
	s.renderAgyAuthFragment(w, r, st)
}

func (s *Server) handleAgyAuthStart(w stdhttp.ResponseWriter, r *stdhttp.Request) {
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
