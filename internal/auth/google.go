package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"athena/internal/domain"
)

const (
	// DefaultAuthURL is Google's OAuth 2.0 authorization endpoint.
	DefaultAuthURL = "https://accounts.google.com/o/oauth2/v2/auth"
	// DefaultTokenURL is Google's OAuth 2.0 token exchange endpoint.
	DefaultTokenURL = "https://oauth2.googleapis.com/token"
	// DefaultUserInfoURL is Google's OpenID Connect userinfo endpoint.
	DefaultUserInfoURL = "https://openidconnect.googleapis.com/v1/userinfo"

	// GeminiRetrieverScope requests access to Google's Generative Language API.
	GeminiRetrieverScope = "https://www.googleapis.com/auth/generative-language.retriever"

	// SessionCookieName is the HTTP-only cookie storing the signed user session.
	SessionCookieName = "athena_session"
	// StateCookieName is the HTTP-only cookie storing the signed OAuth CSRF state.
	StateCookieName = "athena_oauth_state"

	sessionMaxAgeSeconds = 7 * 24 * 60 * 60
	stateMaxAgeSeconds   = 10 * 60
	maxResponseBodyBytes = 1 << 20 // 1 MiB
)

// Manager implements Google OAuth 2.0 authorization, token exchange, userinfo
// retrieval, and HMAC-SHA256 session/state cookies using only the Go stdlib.
type Manager struct {
	ClientID           string
	ClientSecret       string
	RedirectURL        string
	IncludeGeminiScope bool
	SessionSecret      string
	HTTPClient         *http.Client

	// Optional endpoint overrides for offline testing; default to Google OAuth URLs.
	AuthURL     string
	TokenURL    string
	UserInfoURL string

	// SecureCookies sets the Secure attribute on issued cookies (enable behind HTTPS).
	SecureCookies bool
}

// Enabled reports whether Google OAuth client credentials are configured.
func (m *Manager) Enabled() bool {
	return strings.TrimSpace(m.ClientID) != "" && strings.TrimSpace(m.ClientSecret) != ""
}

// GenerateState returns a cryptographically random URL-safe OAuth state token.
func GenerateState() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate oauth state: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// AuthURLWithState constructs the Google OAuth 2.0 authorization URL with
// OpenID Connect scopes and, when IncludeGeminiScope is true, the Gemini scope.
func (m *Manager) AuthURLWithState(state string) string {
	base := m.authURL()
	u, err := url.Parse(base)
	if err != nil {
		u = &url.URL{Scheme: "https", Host: "accounts.google.com", Path: "/o/oauth2/v2/auth"}
	}

	scopes := []string{"openid", "email", "profile"}
	if m.IncludeGeminiScope {
		scopes = append(scopes, GeminiRetrieverScope)
	}

	q := u.Query()
	q.Set("client_id", m.ClientID)
	q.Set("redirect_uri", m.RedirectURL)
	q.Set("response_type", "code")
	q.Set("scope", strings.Join(scopes, " "))
	q.Set("state", state)
	q.Set("access_type", "offline")
	q.Set("prompt", "consent")
	u.RawQuery = q.Encode()
	return u.String()
}

// ExchangeAndFetchUser exchanges an OAuth authorization code for an access token
// and fetches the authenticated user's profile from Google's userinfo endpoint.
func (m *Manager) ExchangeAndFetchUser(ctx context.Context, code string) (domain.User, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return domain.User{}, errors.New("exchange oauth code: code is required")
	}

	tok, err := m.exchangeCode(ctx, code)
	if err != nil {
		return domain.User{}, err
	}

	info, err := m.fetchUserInfo(ctx, tok.AccessToken)
	if err != nil {
		return domain.User{}, err
	}

	if !info.EmailVerified {
		return domain.User{}, errors.New("fetch google userinfo: email is not verified")
	}

	email := strings.ToLower(strings.TrimSpace(info.Email))
	sub := strings.TrimSpace(info.Sub)
	if sub == "" {
		return domain.User{}, errors.New("fetch google userinfo: missing sub claim")
	}
	if email == "" {
		return domain.User{}, errors.New("fetch google userinfo: missing email claim")
	}

	name := strings.TrimSpace(info.Name)
	if name == "" {
		if local, _, ok := strings.Cut(email, "@"); ok && local != "" {
			name = local
		} else {
			name = "Developer"
		}
	}

	grantedGemini := slices.Contains(strings.Fields(tok.Scope), GeminiRetrieverScope)
	return domain.User{
		ID:           "google-" + sub,
		GoogleSub:    sub,
		Name:         name,
		Email:        email,
		AvatarURL:    strings.TrimSpace(info.Picture),
		GeminiAccess: grantedGemini,
	}, nil
}

// SignSessionCookie returns an HTTP-only HMAC-SHA256 signed session cookie for userID.
func (m *Manager) SignSessionCookie(userID string) *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    m.signValue("session", strings.TrimSpace(userID), sessionMaxAgeSeconds),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   m.SecureCookies,
		MaxAge:   sessionMaxAgeSeconds,
	}
}

// ClearSessionCookie returns an expired session cookie to sign out a user.
func (m *Manager) ClearSessionCookie() *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   m.SecureCookies,
		MaxAge:   -1,
	}
}

// VerifySessionCookie validates the HMAC-SHA256 signature of the athena_session
// cookie and returns the authenticated user ID if valid.
func (m *Manager) VerifySessionCookie(r *http.Request) (string, bool) {
	if r == nil {
		return "", false
	}
	cookie, err := r.Cookie(SessionCookieName)
	if err != nil {
		return "", false
	}
	userID, ok := m.verifyValue("session", cookie.Value)
	if !ok || strings.TrimSpace(userID) == "" {
		return "", false
	}
	return userID, true
}

// SignStateCookie returns an HTTP-only HMAC-SHA256 signed CSRF state cookie.
func (m *Manager) SignStateCookie(state string) *http.Cookie {
	return &http.Cookie{
		Name:     StateCookieName,
		Value:    m.signValue("state", strings.TrimSpace(state), stateMaxAgeSeconds),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   m.SecureCookies,
		MaxAge:   stateMaxAgeSeconds,
	}
}

// ClearStateCookie returns an expired state cookie to clean up after callback.
func (m *Manager) ClearStateCookie() *http.Cookie {
	return &http.Cookie{
		Name:     StateCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   m.SecureCookies,
		MaxAge:   -1,
	}
}

// VerifyState validates the signed OAuth state cookie against the callback state query parameter.
func (m *Manager) VerifyState(r *http.Request, state string) bool {
	state = strings.TrimSpace(state)
	if r == nil || state == "" {
		return false
	}
	cookie, err := r.Cookie(StateCookieName)
	if err != nil {
		return false
	}
	expected, ok := m.verifyValue("state", cookie.Value)
	if !ok || expected == "" {
		return false
	}
	return hmac.Equal([]byte(expected), []byte(state))
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	Scope       string `json:"scope"`
}

type userInfoResponse struct {
	Sub           string `json:"sub"`
	Name          string `json:"name"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Picture       string `json:"picture"`
}

func (m *Manager) exchangeCode(ctx context.Context, code string) (tokenResponse, error) {
	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", m.ClientID)
	form.Set("client_secret", m.ClientSecret)
	form.Set("redirect_uri", m.RedirectURL)
	form.Set("grant_type", "authorization_code")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.tokenURL(), strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, fmt.Errorf("build token exchange request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := m.httpClient().Do(req)
	if err != nil {
		return tokenResponse{}, fmt.Errorf("exchange oauth code: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if err != nil {
		return tokenResponse{}, fmt.Errorf("read token exchange response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return tokenResponse{}, fmt.Errorf("exchange oauth code: upstream status %d", resp.StatusCode)
	}

	var tok tokenResponse
	if err := json.Unmarshal(body, &tok); err != nil {
		return tokenResponse{}, fmt.Errorf("decode token exchange response: %w", err)
	}
	if strings.TrimSpace(tok.AccessToken) == "" {
		return tokenResponse{}, errors.New("exchange oauth code: empty access_token in response")
	}
	return tok, nil
}

func (m *Manager) fetchUserInfo(ctx context.Context, accessToken string) (userInfoResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.userInfoURL(), nil)
	if err != nil {
		return userInfoResponse{}, fmt.Errorf("build userinfo request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")

	resp, err := m.httpClient().Do(req)
	if err != nil {
		return userInfoResponse{}, fmt.Errorf("fetch google userinfo: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if err != nil {
		return userInfoResponse{}, fmt.Errorf("read userinfo response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return userInfoResponse{}, fmt.Errorf("fetch google userinfo: upstream status %d", resp.StatusCode)
	}

	var info userInfoResponse
	if err := json.Unmarshal(body, &info); err != nil {
		return userInfoResponse{}, fmt.Errorf("decode userinfo response: %w", err)
	}
	return info, nil
}

func (m *Manager) signValue(purpose, payload string, ttlSeconds int) string {
	exp := time.Now().UTC().Add(time.Duration(ttlSeconds) * time.Second).Unix()
	raw := payload + "|" + strconv.FormatInt(exp, 10)
	encodedPayload := base64.RawURLEncoding.EncodeToString([]byte(raw))
	mac := m.computeMAC(purpose, encodedPayload)
	return encodedPayload + "." + base64.RawURLEncoding.EncodeToString(mac)
}

func (m *Manager) verifyValue(purpose, token string) (string, bool) {
	if strings.TrimSpace(m.SessionSecret) == "" {
		return "", false
	}
	encodedPayload, encodedSig, ok := strings.Cut(token, ".")
	if !ok || encodedPayload == "" || encodedSig == "" {
		return "", false
	}
	providedSig, err := base64.RawURLEncoding.DecodeString(encodedSig)
	if err != nil {
		return "", false
	}
	expectedSig := m.computeMAC(purpose, encodedPayload)
	if !hmac.Equal(providedSig, expectedSig) {
		return "", false
	}
	rawPayload, err := base64.RawURLEncoding.DecodeString(encodedPayload)
	if err != nil {
		return "", false
	}
	sep := strings.LastIndexByte(string(rawPayload), '|')
	if sep <= 0 {
		return "", false
	}
	payload := string(rawPayload[:sep])
	expUnix, err := strconv.ParseInt(string(rawPayload[sep+1:]), 10, 64)
	if err != nil || time.Now().UTC().Unix() > expUnix {
		return "", false
	}
	return payload, true
}

func (m *Manager) computeMAC(purpose, encodedPayload string) []byte {
	h := hmac.New(sha256.New, []byte(m.SessionSecret))
	_, _ = h.Write([]byte(purpose))
	_, _ = h.Write([]byte(":"))
	_, _ = h.Write([]byte(encodedPayload))
	return h.Sum(nil)
}

func (m *Manager) authURL() string {
	if strings.TrimSpace(m.AuthURL) != "" {
		return m.AuthURL
	}
	return DefaultAuthURL
}

func (m *Manager) tokenURL() string {
	if strings.TrimSpace(m.TokenURL) != "" {
		return m.TokenURL
	}
	return DefaultTokenURL
}

func (m *Manager) userInfoURL() string {
	if strings.TrimSpace(m.UserInfoURL) != "" {
		return m.UserInfoURL
	}
	return DefaultUserInfoURL
}

func (m *Manager) httpClient() *http.Client {
	if m.HTTPClient != nil {
		return m.HTTPClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}
