package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

const (
	jwtIssuer           = "athena"
	jwtAlgorithmHS256   = "HS256"
	jwtType             = "JWT"
	jwtClockSkewSeconds = int64(5)
	jwtMaxTokenByteLen  = 4096
)

type jwtHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
}

// JWTClaims represents the standard RFC 7519 claims carried in Athena session JWTs.
type JWTClaims struct {
	Issuer    string `json:"iss"`
	Subject   string `json:"sub"`
	IssuedAt  int64  `json:"iat"`
	NotBefore int64  `json:"nbf"`
	ExpiresAt int64  `json:"exp"`
	TokenID   string `json:"jti"`
}

// IssueJWT signs a standard RFC 7519 HS256 JWT for userID with sessionMaxAgeSeconds TTL.
func (m *Manager) IssueJWT(userID string) (string, error) {
	return m.IssueJWTWithTTL(userID, time.Duration(sessionMaxAgeSeconds)*time.Second)
}

// IssueJWTWithTTL signs an HS256 JWT for userID with the given TTL.
func (m *Manager) IssueJWTWithTTL(userID string, ttl time.Duration) (string, error) {
	if m == nil || strings.TrimSpace(m.SessionSecret) == "" {
		return "", errors.New("session secret is not configured")
	}
	sub := strings.TrimSpace(userID)
	if sub == "" {
		return "", errors.New("jwt subject is required")
	}
	if ttl <= 0 {
		return "", errors.New("jwt ttl must be positive")
	}

	now := time.Now().UTC().Unix()
	jti, err := generateTokenID()
	if err != nil {
		return "", err
	}

	hdrBytes, err := json.Marshal(jwtHeader{
		Alg: jwtAlgorithmHS256,
		Typ: jwtType,
	})
	if err != nil {
		return "", err
	}

	claimsBytes, err := json.Marshal(JWTClaims{
		Issuer:    jwtIssuer,
		Subject:   sub,
		IssuedAt:  now,
		NotBefore: now,
		ExpiresAt: now + int64(ttl.Seconds()),
		TokenID:   jti,
	})
	if err != nil {
		return "", err
	}

	encHdr := base64.RawURLEncoding.EncodeToString(hdrBytes)
	encClaims := base64.RawURLEncoding.EncodeToString(claimsBytes)
	signingInput := encHdr + "." + encClaims
	sig := m.signJWTInput(signingInput)
	encSig := base64.RawURLEncoding.EncodeToString(sig)
	return signingInput + "." + encSig, nil
}

// VerifyJWT validates an HS256 JWT's signature, header, issuer, subject, and timestamps.
func (m *Manager) VerifyJWT(token string) (JWTClaims, bool) {
	if m == nil || strings.TrimSpace(m.SessionSecret) == "" {
		return JWTClaims{}, false
	}
	token = strings.TrimSpace(token)
	if token == "" || len(token) > jwtMaxTokenByteLen {
		return JWTClaims{}, false
	}

	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return JWTClaims{}, false
	}

	providedSig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(providedSig) != sha256.Size {
		return JWTClaims{}, false
	}

	signingInput := parts[0] + "." + parts[1]
	expectedSig := m.signJWTInput(signingInput)
	if !hmac.Equal(providedSig, expectedSig) {
		return JWTClaims{}, false
	}

	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return JWTClaims{}, false
	}
	var hdr jwtHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return JWTClaims{}, false
	}
	if hdr.Alg != jwtAlgorithmHS256 || hdr.Typ != jwtType {
		return JWTClaims{}, false
	}

	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return JWTClaims{}, false
	}
	var claims JWTClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return JWTClaims{}, false
	}

	now := time.Now().UTC().Unix()
	if claims.Issuer != jwtIssuer || strings.TrimSpace(claims.Subject) == "" {
		return JWTClaims{}, false
	}
	if claims.ExpiresAt <= now {
		return JWTClaims{}, false
	}
	if claims.NotBefore > now+jwtClockSkewSeconds {
		return JWTClaims{}, false
	}
	if claims.IssuedAt > now+jwtClockSkewSeconds {
		return JWTClaims{}, false
	}
	return claims, true
}

// VerifyRequestAuth authenticates an HTTP request via either an
// Authorization: Bearer <jwt> header or the HttpOnly athena_session JWT cookie.
func (m *Manager) VerifyRequestAuth(r *http.Request) (string, bool) {
	if m == nil || r == nil {
		return "", false
	}
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); authz != "" {
		scheme, token, ok := strings.Cut(authz, " ")
		if !ok || !strings.EqualFold(strings.TrimSpace(scheme), "Bearer") {
			return "", false
		}
		claims, valid := m.VerifyJWT(strings.TrimSpace(token))
		if !valid {
			return "", false
		}
		return claims.Subject, true
	}
	return m.VerifySessionCookie(r)
}

func (m *Manager) signJWTInput(signingInput string) []byte {
	mac := hmac.New(sha256.New, []byte(m.SessionSecret))
	_, _ = mac.Write([]byte(signingInput))
	return mac.Sum(nil)
}

func generateTokenID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
