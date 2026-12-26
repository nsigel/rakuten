// Package auth implements Rakuten account sign-in, OAuth2/DPoP token refresh,
// session cookie minting, and silent re-authentication.
package auth

import (
	"cmp"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/nsigel/rakuten/internal/web"
)

const (
	AuthBaseURL          = "https://login.account.rakuten.com"
	MemberIDBaseURL      = "https://member.id.rakuten.co.jp"
	ChallengerAPIBaseURL = "https://challenger.api.global.rakuten.com/v1.0"

	ClientID       = "ichiba_android_long"
	RedirectURI    = "jp.co.rakuten.android://localhost/oauth-callback"
	Resource       = "urn:r10:riam:resource:ichiba_bff"
	Scope          = "openid ichiba_mobile_app"
	Profile        = "riam-2025"
	IDSDKUserAgent = "idsdk5.0.0-e0be755/ichiba_android_long"

	grantTypeAuthCode      = "authorization_code"
	grantTypeRefreshToken  = "refresh_token"
	grantTypeTokenExchange = "urn:ietf:params:oauth:grant-type:token-exchange"
	tokenTypeRefreshToken  = "urn:ietf:params:oauth:token-type:refresh_token"

	cookieTokenTypeRz = "urn:r10:riam:cookie:rz"
	cookieTokenTypeRa = "urn:r10:riam:cookie:ra:i117"
	cookieTokenTypeRb = "urn:r10:riam:cookie:rb:i117"
)

func generateKeyPair() ([]byte, ed25519.PublicKey) {
	seed := make([]byte, ed25519.SeedSize)
	_, _ = rand.Read(seed)
	priv := ed25519.NewKeyFromSeed(seed)
	return seed, priv.Public().(ed25519.PublicKey)
}

func publicKeyExchangeFormat(pub ed25519.PublicKey) string {
	buf := make([]byte, 3+len(pub))
	buf[0] = '1'
	buf[1] = 'a'
	buf[2] = 0x00
	copy(buf[3:], pub)
	return base64.RawURLEncoding.EncodeToString(buf)
}

type dpopHeader struct {
	Typ string  `json:"typ"`
	Alg string  `json:"alg"`
	JWK dpopJWK `json:"jwk"`
}

type dpopJWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
}

type dpopClaims struct {
	JTI   string `json:"jti"`
	HTM   string `json:"htm"`
	HTU   string `json:"htu"`
	IAT   int64  `json:"iat"`
	Nonce string `json:"nonce,omitempty"`
}

func buildDPoPProof(priv ed25519.PrivateKey, method, htu, nonce string, now time.Time) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("invalid signing key")
	}
	pub := priv.Public().(ed25519.PublicKey)
	cleanHTU, err := stripQueryFragment(htu)
	if err != nil {
		return "", err
	}

	hdrBytes, err := json.Marshal(dpopHeader{
		Typ: "dpop+jwt",
		Alg: "EdDSA",
		JWK: dpopJWK{
			Kty: "OKP",
			Crv: "Ed25519",
			X:   base64.RawURLEncoding.EncodeToString(pub),
		},
	})
	if err != nil {
		return "", err
	}

	claimsBytes, err := json.Marshal(dpopClaims{
		JTI:   web.NewUUIDv4(),
		HTM:   method,
		HTU:   cleanHTU,
		IAT:   now.Unix(),
		Nonce: nonce,
	})
	if err != nil {
		return "", err
	}

	signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." +
		base64.RawURLEncoding.EncodeToString(claimsBytes)
	sig := ed25519.Sign(priv, []byte(signingInput))
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func stripQueryFragment(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	return u.String(), nil
}

func generatePKCE() (verifier, challenge string) {
	var buf [32]byte
	_, _ = rand.Read(buf[:])
	verifier = base64.RawURLEncoding.EncodeToString(buf[:])
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func generateState() string {
	var buf [16]byte
	_, _ = rand.Read(buf[:])
	return base64.RawURLEncoding.EncodeToString(buf[:])
}

type idTokenClaims struct {
	Sub        string `json:"sub"`
	Email      string `json:"email"`
	Name       string `json:"name"`
	GivenName  string `json:"given_name"`
	FamilyName string `json:"family_name"`
}

func (c *idTokenClaims) displayName() string {
	if c == nil {
		return ""
	}
	return cmp.Or(
		strings.TrimSpace(c.Name),
		strings.TrimSpace(strings.TrimSpace(c.FamilyName)+" "+strings.TrimSpace(c.GivenName)),
	)
}

func parseIDTokenClaims(idToken string) *idTokenClaims {
	parts := strings.Split(idToken, ".")
	if len(parts) < 2 {
		return nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var claims idTokenClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil
	}
	return &claims
}
