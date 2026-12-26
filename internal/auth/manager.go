package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nsigel/rakuten/internal/errkind"
	"github.com/nsigel/rakuten/internal/mobile"
	"github.com/nsigel/rakuten/internal/web"
)

const (
	stateAuthenticated    = "authenticated"
	tokenRefreshSkew      = 60 * time.Second
	defaultAccessTokenTTL = 300 * time.Second
	defaultCookieTTL      = 24 * time.Hour
)

// Store persists opaque session bytes.
type Store interface {
	Load(ctx context.Context) ([]byte, error)
	Save(ctx context.Context, data []byte) error
	Delete(ctx context.Context) error
}

// Session is the internal persisted authentication state.
type Session struct {
	State             string             `json:"state"`
	SessionID         string             `json:"sessionId,omitempty"`
	KeySeed           string             `json:"keySeed,omitempty"`
	RefreshToken      string             `json:"refreshToken,omitempty"`
	DPoPNonce         string             `json:"dpopNonce,omitempty"`
	AccessToken       string             `json:"accessToken,omitempty"`
	AccessTokenExpiry string             `json:"accessTokenExpiry,omitempty"`
	IDTokenSub        string             `json:"idTokenSub,omitempty"`
	AccountName       string             `json:"accountName,omitempty"`
	Email             string             `json:"email,omitempty"`
	RzCookie          string             `json:"rzCookie,omitempty"`
	RzExpiry          string             `json:"rzExpiry,omitempty"`
	RaCookie          string             `json:"raCookie,omitempty"`
	RaExpiry          string             `json:"raExpiry,omitempty"`
	RbCookie          string             `json:"rbCookie,omitempty"`
	RbExpiry          string             `json:"rbExpiry,omitempty"`
	CheckoutCookies   []web.StoredCookie `json:"checkoutCookies,omitempty"`
	SSOCookies        []web.StoredCookie `json:"ssoCookies,omitempty"`
	AuthenticatedAt   string             `json:"authenticatedAt,omitempty"`
}

func (s *Session) Authenticated() bool {
	return s != nil && s.State == stateAuthenticated
}

func (s *Session) Clone() *Session {
	if s == nil {
		return nil
	}
	cp := *s
	cp.CheckoutCookies = slices.Clone(s.CheckoutCookies)
	cp.SSOCookies = slices.Clone(s.SSOCookies)
	return &cp
}

func (s *Session) HasSSOCookies(now time.Time) bool {
	if s == nil {
		return false
	}
	for _, c := range s.SSOCookies {
		if web.ValidStoredCookie(c.Name, c.Value) && !web.IsStoredCookieExpired(c.Expires, now) {
			return true
		}
	}
	return false
}

func (s *Session) HasFreshCookies(now time.Time) bool {
	return s != nil &&
		s.RzCookie != "" && !isExpiredOrNear(s.RzExpiry, now, tokenRefreshSkew) &&
		s.RaCookie != "" && !isExpiredOrNear(s.RaExpiry, now, tokenRefreshSkew) &&
		s.RbCookie != "" && !isExpiredOrNear(s.RbExpiry, now, tokenRefreshSkew)
}

func (s *Session) AuthCookieEntries() []web.AuthCookieEntry {
	if s == nil {
		return nil
	}
	return []web.AuthCookieEntry{
		{Name: "Rz", Value: s.RzCookie, Expiry: s.RzExpiry},
		{Name: "Ra", Value: s.RaCookie, Expiry: s.RaExpiry},
		{Name: "Rb", Value: s.RbCookie, Expiry: s.RbExpiry},
	}
}

func (s *Session) PreferredExpiry() time.Time {
	if s == nil {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, s.RzExpiry); err == nil {
		return t
	}
	for _, c := range s.SSOCookies {
		if c.Name == "OSSO" {
			if t, err := time.Parse(time.RFC3339, c.Expires); err == nil {
				return t
			}
		}
	}
	if t, err := time.Parse(time.RFC3339, s.AccessTokenExpiry); err == nil {
		return t
	}
	return time.Time{}
}

func (s *Session) privateKey() (ed25519.PrivateKey, error) {
	if s == nil || s.KeySeed == "" {
		return nil, errkind.New(errkind.LoginRequired, "session incomplete; sign in again")
	}
	seed, err := base64.RawURLEncoding.DecodeString(s.KeySeed)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errkind.New(errkind.LoginRequired, "session corrupted; sign in again")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// Manager coordinates authentication, token refresh, cookie minting, and
// session persistence.
type Manager struct {
	httpClient *http.Client
	store      Store
	tokenSem   chan struct{}

	mu      sync.Mutex
	session *Session
}

func NewManager(httpClient *http.Client, store Store) *Manager {
	return &Manager{
		httpClient: httpClient,
		store:      store,
		tokenSem:   make(chan struct{}, 1),
	}
}

func (m *Manager) acquireTokenSem(ctx context.Context) error {
	select {
	case m.tokenSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Manager) releaseTokenSem() { <-m.tokenSem }

func (m *Manager) LoggedIn(ctx context.Context) (bool, error) {
	s, err := m.Load(ctx)
	if err != nil {
		return false, err
	}
	return s.Authenticated(), nil
}

func (m *Manager) Load(ctx context.Context) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadLocked(ctx)
}

func (m *Manager) LoadAuthenticated(ctx context.Context) (*Session, error) {
	s, err := m.Load(ctx)
	if err != nil {
		return nil, err
	}
	if !s.Authenticated() {
		return nil, errkind.New(errkind.LoginRequired, "not signed in")
	}
	return s, nil
}

func (m *Manager) loadLocked(ctx context.Context) (*Session, error) {
	if m.store != nil {
		raw, err := m.store.Load(ctx)
		if err != nil {
			return nil, err
		}
		if len(raw) == 0 {
			m.session = nil
			return nil, nil
		}
		var s Session
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, errkind.Wrap(errkind.LoginRequired, err, "invalid stored session")
		}
		m.session = &s
		return m.session.Clone(), nil
	}
	return m.session.Clone(), nil
}

func (m *Manager) save(ctx context.Context, s *Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saveLocked(ctx, s)
}

func (m *Manager) saveLocked(ctx context.Context, s *Session) error {
	cp := s.Clone()
	if m.store != nil {
		data, err := json.MarshalIndent(cp, "", "  ")
		if err != nil {
			return err
		}
		if err := m.store.Save(ctx, data); err != nil {
			return err
		}
	}
	m.session = cp
	return nil
}

func (m *Manager) UpdateIfSessionMatches(ctx context.Context, expectedSessionID string, mutate func(*Session) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	latest, err := m.loadLocked(ctx)
	if err != nil || !latest.Authenticated() {
		return
	}
	if expectedSessionID != "" && latest.SessionID != expectedSessionID {
		return
	}
	if mutate(latest) {
		_ = m.saveLocked(ctx, latest)
	}
}

func (m *Manager) Logout(ctx context.Context) error {
	m.mu.Lock()
	var refreshToken string
	if s, _ := m.loadLocked(ctx); s != nil {
		refreshToken = s.RefreshToken
	}
	m.session = nil
	var delErr error
	if m.store != nil {
		delErr = m.store.Delete(ctx)
	}
	m.mu.Unlock()

	if refreshToken != "" {
		m.revokeTokenBestEffort(ctx, refreshToken)
	}
	return delErr
}

func (m *Manager) EnsureAccessToken(ctx context.Context, failedToken string) (string, error) {
	s, err := m.LoadAuthenticated(ctx)
	if err != nil {
		return "", err
	}
	if s.AccessToken != "" && s.AccessToken != failedToken && !isExpiredOrNear(s.AccessTokenExpiry, time.Now(), tokenRefreshSkew) {
		return s.AccessToken, nil
	}

	if err := m.acquireTokenSem(ctx); err != nil {
		return "", err
	}
	defer m.releaseTokenSem()

	s, err = m.LoadAuthenticated(ctx)
	if err != nil {
		return "", err
	}
	if s.AccessToken != "" && s.AccessToken != failedToken && !isExpiredOrNear(s.AccessTokenExpiry, time.Now(), tokenRefreshSkew) {
		return s.AccessToken, nil
	}

	priv, err := s.privateKey()
	if err != nil {
		return "", err
	}

	form := url.Values{
		"grant_type":    {grantTypeRefreshToken},
		"client_id":     {ClientID},
		"refresh_token": {s.RefreshToken},
	}

	err = m.exchangeTokenAndPersist(ctx, priv, s, form, func(next *Session, tok *tokenResponse) {
		next.AccessToken = tok.AccessToken
		next.AccessTokenExpiry = computeExpiry(time.Now(), tok.ExpiresIn, defaultAccessTokenTTL)
	})
	if err != nil {
		return "", err
	}
	return s.AccessToken, nil
}

func (m *Manager) EnsureCookies(ctx context.Context, forceRefresh bool) (*Session, error) {
	s, err := m.LoadAuthenticated(ctx)
	if err != nil {
		return nil, err
	}
	if !forceRefresh && s.HasFreshCookies(time.Now()) {
		return s, nil
	}

	if err := m.acquireTokenSem(ctx); err != nil {
		return nil, err
	}
	defer m.releaseTokenSem()

	s, err = m.LoadAuthenticated(ctx)
	if err != nil {
		return nil, err
	}

	priv, err := s.privateKey()
	if err != nil {
		return nil, err
	}

	now := time.Now()
	checks := []struct {
		tokenType string
		val       *string
		expiry    *string
	}{
		{cookieTokenTypeRz, &s.RzCookie, &s.RzExpiry},
		{cookieTokenTypeRa, &s.RaCookie, &s.RaExpiry},
		{cookieTokenTypeRb, &s.RbCookie, &s.RbExpiry},
	}
	for _, cc := range checks {
		if forceRefresh || *cc.val == "" || isExpiredOrNear(*cc.expiry, now, tokenRefreshSkew) {
			if err := m.mintCookie(ctx, priv, s, cc.tokenType); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

func (m *Manager) NewWebSession(ctx context.Context, s *Session, includeCheckoutCookies bool) *web.Session {
	ws := web.NewSession(m.httpClient, "", func(reqCtx context.Context, authURL *url.URL, jar *web.CookieJar) (string, error) {
		res, err := m.resolveSilentSSO(reqCtx, s, authURL, jar)
		if err != nil {
			return "", err
		}
		m.persistSilentSSOCookies(reqCtx, s, res, jar)
		return res.callbackURL, nil
	})
	if includeCheckoutCookies && s != nil {
		now := time.Now()
		for _, ck := range s.CheckoutCookies {
			if !web.IsStoredCookieExpired(ck.Expires, now) {
				ws.Jar.AddStored(ck)
			}
		}
	}
	ws.Jar.ReconcileAuthCookies(s.AuthCookieEntries())
	return ws
}

func (m *Manager) buildAuthorizeURL(codeChallenge, oauthState string) string {
	params := url.Values{
		"client_id":             {ClientID},
		"redirect_uri":          {RedirectURI},
		"response_type":         {"code"},
		"r10_client_profile":    {Profile},
		"resource":              {Resource},
		"scope":                 {Scope},
		"code_challenge":        {codeChallenge},
		"code_challenge_method": {"S256"},
		"state":                 {oauthState},
	}
	return mobile.JoinURL(AuthBaseURL, "/sso/authorize") + "?" + params.Encode()
}

func (m *Manager) completeOAuthLogin(ctx context.Context, seed []byte, verifier, oauthState, callback string, ssoCookies []web.StoredCookie) (*Session, error) {
	authCode, returnedState, err := extractAuthCodeAndState(callback)
	if err != nil {
		return nil, err
	}
	if returnedState == "" || subtle.ConstantTimeCompare([]byte(returnedState), []byte(oauthState)) != 1 {
		return nil, errkind.New(errkind.BadCredentials, "sign-in state mismatch")
	}

	next := Session{
		KeySeed: base64.RawURLEncoding.EncodeToString(seed),
	}
	priv, err := next.privateKey()
	if err != nil {
		return nil, err
	}
	pub := priv.Public().(ed25519.PublicKey)

	form := url.Values{
		"grant_type":    {grantTypeAuthCode},
		"client_id":     {ClientID},
		"redirect_uri":  {RedirectURI},
		"code":          {authCode},
		"code_verifier": {verifier},
		"r10_cepk":      {publicKeyExchangeFormat(pub)},
	}

	tok, err := m.postTokenWithDPoP(ctx, priv, &next, form, errkind.BadCredentials)
	if err != nil {
		return nil, err
	}
	if tok.AccessToken == "" {
		return nil, errkind.New(errkind.BadCredentials, "sign-in did not complete")
	}

	now := time.Now()
	next.State = stateAuthenticated
	next.SessionID = web.NewUUIDv4()
	next.AccessToken = tok.AccessToken
	next.AccessTokenExpiry = computeExpiry(now, tok.ExpiresIn, defaultAccessTokenTTL)
	if tok.RefreshToken != "" {
		next.RefreshToken = tok.RefreshToken
	}
	if len(ssoCookies) > 0 {
		next.SSOCookies = ssoCookies
	}
	next.AuthenticatedAt = now.UTC().Format(time.RFC3339)

	if claims := parseIDTokenClaims(tok.IDToken); claims != nil {
		if claims.Sub != "" {
			next.IDTokenSub = claims.Sub
		}
		if claims.Email != "" {
			next.Email = claims.Email
		}
		if name := claims.displayName(); name != "" {
			next.AccountName = name
		}
	}

	if err := m.save(ctx, &next); err != nil {
		return nil, err
	}

	if next.RefreshToken != "" {
		for _, cookieType := range []string{cookieTokenTypeRz, cookieTokenTypeRa, cookieTokenTypeRb} {
			if err := m.mintCookie(ctx, priv, &next, cookieType); err != nil {
				break
			}
		}
	}

	return next.Clone(), nil
}

func extractAuthCodeAndState(callback string) (authCode, returnedState string, err error) {
	u, parseErr := url.Parse(callback)
	if parseErr != nil {
		return "", "", errkind.New(errkind.InvalidInput, "invalid callback URL")
	}
	q := u.Query()
	if oauthErr := q.Get("error"); oauthErr != "" {
		return "", "", errkind.New(errkind.BadCredentials, "authorization failed")
	}
	authCode = strings.TrimSpace(q.Get("code"))
	if authCode == "" {
		return "", "", errkind.New(errkind.InvalidInput, "missing authorization code")
	}
	return authCode, strings.TrimSpace(q.Get("state")), nil
}

type tokenResponse struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	IDToken          string `json:"id_token"`
	ExpiresIn        int    `json:"expires_in"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func (m *Manager) postTokenWithDPoP(ctx context.Context, priv ed25519.PrivateKey, s *Session, form url.Values, authKind errkind.Kind) (*tokenResponse, error) {
	tokenURL := mobile.JoinURL(AuthBaseURL, "/sso/token")

	for attempt := range 2 {
		prevNonce := s.DPoPNonce
		proof, err := buildDPoPProof(priv, http.MethodPost, tokenURL, prevNonce, time.Now())
		if err != nil {
			return nil, err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", IDSDKUserAgent)
		req.Header.Set("DPoP", proof)

		resp, err := m.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		body, readErr := mobile.ReadBody(resp)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}

		if newNonce := strings.TrimSpace(resp.Header.Get("DPoP-Nonce")); newNonce != "" {
			s.DPoPNonce = newNonce
		}

		var tok tokenResponse
		unmarshalErr := json.Unmarshal(body, &tok)

		if resp.StatusCode == http.StatusOK {
			if unmarshalErr != nil {
				return nil, errkind.New(errkind.Unknown, "invalid sign-in response")
			}
			return &tok, nil
		}

		if attempt == 0 && (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized) &&
			tok.Error == "use_dpop_nonce" && s.DPoPNonce != "" && s.DPoPNonce != prevNonce {
			continue
		}

		return nil, mapTokenError(resp.StatusCode, authKind)
	}
	return nil, errkind.New(authKind, "sign-in rejected")
}

func mapTokenError(statusCode int, authKind errkind.Kind) error {
	switch {
	case statusCode == http.StatusTooManyRequests:
		return errkind.New(errkind.RateLimited, "too many sign-in attempts")
	case statusCode >= 500:
		return errkind.New(errkind.Unknown, "sign-in service error (%d)", statusCode)
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden || statusCode == http.StatusBadRequest:
		return errkind.New(authKind, "session expired or credentials rejected")
	default:
		return errkind.New(errkind.Unknown, "sign-in failed (%d)", statusCode)
	}
}

func (m *Manager) exchangeTokenAndPersist(
	ctx context.Context,
	priv ed25519.PrivateKey,
	s *Session,
	form url.Values,
	apply func(next *Session, tok *tokenResponse),
) error {
	if s.RefreshToken == "" {
		return errkind.New(errkind.LoginRequired, "session expired")
	}

	next := *s.Clone()
	tok, err := m.postTokenWithDPoP(ctx, priv, &next, form, errkind.LoginRequired)
	if err != nil {
		if next.DPoPNonce != s.DPoPNonce {
			s.DPoPNonce = next.DPoPNonce
			_ = m.save(ctx, s)
		}
		return err
	}

	if tok.RefreshToken != "" {
		next.RefreshToken = tok.RefreshToken
	}
	if tok.AccessToken == "" {
		if next.RefreshToken != s.RefreshToken || next.DPoPNonce != s.DPoPNonce {
			_ = m.save(ctx, &next)
			*s = next
		}
		return errkind.New(errkind.LoginRequired, "session expired")
	}

	apply(&next, tok)
	if err := m.save(ctx, &next); err != nil {
		return err
	}
	*s = next
	return nil
}

func (m *Manager) mintCookie(ctx context.Context, priv ed25519.PrivateKey, s *Session, requestedTokenType string) error {
	form := url.Values{
		"grant_type":           {grantTypeTokenExchange},
		"client_id":            {ClientID},
		"subject_token_type":   {tokenTypeRefreshToken},
		"subject_token":        {s.RefreshToken},
		"requested_token_type": {requestedTokenType},
	}

	return m.exchangeTokenAndPersist(ctx, priv, s, form, func(next *Session, tok *tokenResponse) {
		expiry := computeExpiry(time.Now(), tok.ExpiresIn, defaultCookieTTL)
		switch requestedTokenType {
		case cookieTokenTypeRz:
			next.RzCookie, next.RzExpiry = tok.AccessToken, expiry
		case cookieTokenTypeRa:
			next.RaCookie, next.RaExpiry = tok.AccessToken, expiry
		case cookieTokenTypeRb:
			next.RbCookie, next.RbExpiry = tok.AccessToken, expiry
		}
	})
}

func (m *Manager) revokeTokenBestEffort(ctx context.Context, refreshToken string) {
	form := url.Values{
		"client_id":       {ClientID},
		"token":           {refreshToken},
		"token_type_hint": {"refresh_token"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, mobile.JoinURL(AuthBaseURL, "/sso/revoke"), strings.NewReader(form.Encode()))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", IDSDKUserAgent)
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
}

func computeExpiry(now time.Time, expiresIn int, fallback time.Duration) string {
	ttl := fallback
	if expiresIn > 0 {
		ttl = time.Duration(expiresIn) * time.Second
	}
	return now.Add(ttl).UTC().Format(time.RFC3339)
}

func isExpiredOrNear(rfc3339 string, now time.Time, skew time.Duration) bool {
	if rfc3339 == "" {
		return true
	}
	exp, err := time.Parse(time.RFC3339, rfc3339)
	if err != nil {
		return true
	}
	return !now.Add(skew).Before(exp)
}
