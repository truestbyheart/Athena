package auth

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestJWTIssueVerifyAndBearerAuth(t *testing.T) {
	mgr := &Manager{SessionSecret: "super-secret-jwt-key-for-tests"}

	tok, err := mgr.IssueJWT("usr-123")
	if err != nil {
		t.Fatalf("IssueJWT: %v", err)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3-segment JWT, got %d segments", len(parts))
	}

	claims, ok := mgr.VerifyJWT(tok)
	if !ok {
		t.Fatal("VerifyJWT rejected valid token")
	}
	if claims.Subject != "usr-123" || claims.Issuer != "athena" || claims.TokenID == "" {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	// Authorization: Bearer header must authenticate via VerifyRequestAuth.
	req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	sub, ok := mgr.VerifyRequestAuth(req)
	if !ok || sub != "usr-123" {
		t.Fatalf("VerifyRequestAuth(Bearer) = (%q, %v), want (usr-123, true)", sub, ok)
	}

	// HttpOnly session cookie must carry a valid 3-segment JWT.
	cookie := mgr.SignSessionCookie("usr-456")
	if len(strings.Split(cookie.Value, ".")) != 3 {
		t.Fatalf("expected session cookie to contain 3-segment JWT, got %q", cookie.Value)
	}
	cookieReq := httptest.NewRequest(http.MethodGet, "/", nil)
	cookieReq.AddCookie(cookie)
	sub, ok = mgr.VerifyRequestAuth(cookieReq)
	if !ok || sub != "usr-456" {
		t.Fatalf("VerifyRequestAuth(Cookie) = (%q, %v), want (usr-456, true)", sub, ok)
	}

	// Invalid Authorization header must NOT fall back silently to cookie.
	badAuthReq := httptest.NewRequest(http.MethodGet, "/", nil)
	badAuthReq.Header.Set("Authorization", "Bearer tampered.jwt.token")
	badAuthReq.AddCookie(cookie)
	if _, ok := mgr.VerifyRequestAuth(badAuthReq); ok {
		t.Fatal("expected invalid Authorization header to fail even when cookie is present")
	}
}

func TestJWTRejectsTamperedAlgNoneAndExpired(t *testing.T) {
	mgr := &Manager{SessionSecret: "super-secret-jwt-key-for-tests"}

	// alg: none attack
	noneHdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"athena","sub":"admin","iat":1700000000,"nbf":1700000000,"exp":9999999999,"jti":"x"}`))
	if _, ok := mgr.VerifyJWT(noneHdr + "." + payload + "."); ok {
		t.Fatal("VerifyJWT accepted alg:none token")
	}

	// Wrong secret
	other := &Manager{SessionSecret: "different-secret"}
	tok, err := other.IssueJWT("usr-999")
	if err != nil {
		t.Fatalf("IssueJWT(other): %v", err)
	}
	if _, ok := mgr.VerifyJWT(tok); ok {
		t.Fatal("VerifyJWT accepted token signed with different secret")
	}

	// Expired token
	expiredClaims, _ := json.Marshal(JWTClaims{
		Issuer:    jwtIssuer,
		Subject:   "usr-expired",
		IssuedAt:  time.Now().UTC().Add(-2 * time.Hour).Unix(),
		NotBefore: time.Now().UTC().Add(-2 * time.Hour).Unix(),
		ExpiresAt: time.Now().UTC().Add(-1 * time.Minute).Unix(),
		TokenID:   "expired-1",
	})
	hdrBytes, _ := json.Marshal(jwtHeader{Alg: jwtAlgorithmHS256, Typ: jwtType})
	signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." + base64.RawURLEncoding.EncodeToString(expiredClaims)
	expiredTok := signingInput + "." + base64.RawURLEncoding.EncodeToString(mgr.signJWTInput(signingInput))
	if _, ok := mgr.VerifyJWT(expiredTok); ok {
		t.Fatal("VerifyJWT accepted expired token")
	}
}
