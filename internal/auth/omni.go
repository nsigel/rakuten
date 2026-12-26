package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/nsigel/rakuten/internal/auth/challenge"
	"github.com/nsigel/rakuten/internal/errkind"
	"github.com/nsigel/rakuten/internal/mobile"
	"github.com/nsigel/rakuten/internal/web"
)

const (
	omniUILocale                  = "ja-JP"
	omniPageLoginStart            = "LOGIN_START"
	omniPageLoginCompletePassword = "LOGIN_COMPLETE_PASSWORD"
	maxLoginRedirects             = 5
)

type omniAuthorizeRequest struct {
	ClientID                   string `json:"client_id"`
	RedirectURI                string `json:"redirect_uri"`
	Scope                      string `json:"scope"`
	ResponseType               string `json:"response_type"`
	UILocales                  string `json:"ui_locales"`
	State                      string `json:"state"`
	MaxAge                     any    `json:"max_age"`
	Nonce                      string `json:"nonce"`
	Display                    string `json:"display"`
	CodeChallenge              string `json:"code_challenge"`
	CodeChallengeMethod        string `json:"code_challenge_method"`
	R10RequiredClaims          string `json:"r10_required_claims"`
	R10Audience                string `json:"r10_audience"`
	R10JIDServiceID            string `json:"r10_jid_service_id"`
	R10PreferredAuthentication any    `json:"r10_preferred_authentication"`
	R10GuestLogin              bool   `json:"r10_guest_login"`
	R10DisableIntra            bool   `json:"r10_disable_intra"`
	R10ForceAccount            any    `json:"r10_force_account"`
	R10OwnScope                any    `json:"r10_own_scope"`
	R10Rejection               any    `json:"r10_rejection"`
	Token                      any    `json:"token"`
	R10ClientProfile           string `json:"r10_client_profile"`
	Resource                   string `json:"resource"`
}

func buildOmniAuthorizeRequest(codeChallenge, oauthState string) omniAuthorizeRequest {
	return omniAuthorizeRequest{
		ClientID:            ClientID,
		RedirectURI:         RedirectURI,
		Scope:               Scope,
		ResponseType:        "code",
		UILocales:           omniUILocale,
		State:               oauthState,
		Display:             "page",
		CodeChallenge:       codeChallenge,
		CodeChallengeMethod: "S256",
		R10GuestLogin:       false,
		R10DisableIntra:     true,
		R10ClientProfile:    Profile,
		Resource:            Resource,
	}
}

type omniChallengeField struct {
	Cres  string `json:"cres"`
	Token string `json:"token"`
}

type omniLoginInitRequest struct {
	AuthorizeRequest omniAuthorizeRequest `json:"authorize_request"`
}

type omniGCRequest struct {
	PageType string          `json:"page_type"`
	Lang     string          `json:"lang"`
	Rat      json.RawMessage `json:"rat,omitempty"`
}

type omniGCResponse struct {
	CData string `json:"cdata"`
	MData string `json:"mdata,omitempty"`
	Token string `json:"token,omitempty"`
}

type omniLoginStartRequest struct {
	UserID            string               `json:"user_id"`
	Type              *string              `json:"type"`
	LinkageToken      string               `json:"linkage_token"`
	WithoutSSO        bool                 `json:"without_sso"`
	AuthorizeRequest  omniAuthorizeRequest `json:"authorize_request"`
	Challenge         omniChallengeField   `json:"challenge"`
	Bio               json.RawMessage      `json:"bio,omitempty"`
	Rat               json.RawMessage      `json:"rat,omitempty"`
	WebAuthnSupported bool                 `json:"webauthn_supported"`
}

type omniLoginStartSwitchRequest struct {
	Token     string             `json:"token"`
	Type      string             `json:"type"`
	Challenge omniChallengeField `json:"challenge"`
}

type omniLoginCompleteRequest struct {
	UserKey                  string             `json:"user_key"`
	Token                    string             `json:"token"`
	TrustDevice              bool               `json:"trust_device"`
	RevokeToken              any                `json:"revoke_token"`
	Challenge                omniChallengeField `json:"challenge"`
	PasskeyCreationRequested bool               `json:"passkey_creation_requested"`
}

type omniAPIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type omniLoginStepResponse struct {
	UserID      string          `json:"user_id,omitempty"`
	Token       string          `json:"token,omitempty"`
	Type        string          `json:"type,omitempty"`
	Types       []string        `json:"types,omitempty"`
	RedirectURI string          `json:"redirect_uri,omitempty"`
	Payload     json.RawMessage `json:"payload,omitempty"`
	Action      string          `json:"action,omitempty"`
	Error       *omniAPIError   `json:"error,omitempty"`
}

type omniSession struct {
	mgr        *Manager
	authOrigin *url.URL
	jar        *web.CookieJar
	trackingID string
	sticky     string
}

func (m *Manager) Login(ctx context.Context, username, password string) (*Session, error) {
	if err := m.acquireTokenSem(ctx); err != nil {
		return nil, err
	}
	defer m.releaseTokenSem()

	seed, _ := generateKeyPair()
	verifier, codeChallenge := generatePKCE()
	oauthState := generateState()

	authOrigin, _ := url.Parse(AuthBaseURL)
	omni := &omniSession{
		mgr:        m,
		authOrigin: authOrigin,
		jar:        web.NewCookieJar(nil, nil),
	}

	authURL := m.buildAuthorizeURL(codeChallenge, oauthState)
	if directCB, err := omni.bootstrapAuthorize(ctx, authURL); err != nil {
		return nil, err
	} else if directCB != "" {
		return m.completeOAuthLogin(ctx, seed, verifier, oauthState, directCB, omni.jar.Export())
	}

	solver := challenge.NewSession(time.Now().UnixMilli())
	authReq := buildOmniAuthorizeRequest(codeChallenge, oauthState)

	if _, err := omni.postJSON(ctx, "/v2/login", omniLoginInitRequest{AuthorizeRequest: authReq}); err != nil {
		return nil, err
	}

	startCh, startCres, err := omni.solveStepChallenge(ctx, solver, omniPageLoginStart)
	if err != nil {
		return nil, err
	}

	var startResp omniLoginStepResponse
	startReq := omniLoginStartRequest{
		UserID:            username,
		AuthorizeRequest:  authReq,
		Challenge:         omniChallengeField{Cres: startCres, Token: startCh.Token},
		Bio:               rawJSONOrNil(solver.BioJSON()),
		Rat:               rawJSONOrNil(solver.RatJSON()),
		WebAuthnSupported: false,
	}
	if err := omni.postJSONInto(ctx, "/v2/login/start", startReq, &startResp); err != nil {
		return nil, err
	}
	if startResp.Error != nil {
		return nil, mapOmniError(startResp.Error)
	}
	if cb, done, err := omni.resolveStepRedirect(ctx, &startResp); err != nil {
		return nil, err
	} else if done {
		return m.completeOAuthLogin(ctx, seed, verifier, oauthState, cb, omni.jar.Export())
	}
	if startResp.Action != "" {
		return nil, &errkind.VerificationError{Kind: strings.ToLower(startResp.Action)}
	}

	flowToken := strings.TrimSpace(startResp.Token)
	if flowToken == "" {
		return nil, errkind.New(errkind.BadCredentials, "sign-in rejected")
	}

	if startResp.Type != "" && startResp.Type != "password" {
		if !slices.Contains(startResp.Types, "password") {
			return nil, &errkind.VerificationError{Kind: strings.ToLower(startResp.Type)}
		}
		switchCh, switchCres, err := omni.solveStepChallenge(ctx, solver, omniPageLoginStart)
		if err != nil {
			return nil, err
		}
		var switchResp omniLoginStepResponse
		if err := omni.postJSONInto(ctx, "/v2/login/start/switch", omniLoginStartSwitchRequest{
			Token:     flowToken,
			Type:      "password",
			Challenge: omniChallengeField{Cres: switchCres, Token: switchCh.Token},
		}, &switchResp); err != nil {
			return nil, err
		}
		if switchResp.Error != nil {
			return nil, mapOmniError(switchResp.Error)
		}
		if tok := strings.TrimSpace(switchResp.Token); tok != "" {
			flowToken = tok
		}
	}

	if payload := rawJSONOrNil(solver.TelemetryPush(startCh.CID)); len(payload) > 0 {
		_ = omni.pushTelemetry(ctx, payload)
	}

	completeCh, completeCres, err := omni.solveStepChallenge(ctx, solver, omniPageLoginCompletePassword)
	if err != nil {
		return nil, err
	}

	var completeResp omniLoginStepResponse
	completeReq := omniLoginCompleteRequest{
		UserKey:   password,
		Token:     flowToken,
		Challenge: omniChallengeField{Cres: completeCres, Token: completeCh.Token},
	}
	if err := omni.postJSONInto(ctx, "/v2/login/complete", completeReq, &completeResp); err != nil {
		return nil, err
	}
	if completeResp.Error != nil {
		return nil, mapOmniError(completeResp.Error)
	}
	if cb, done, err := omni.resolveStepRedirect(ctx, &completeResp); err != nil {
		return nil, err
	} else if done {
		return m.completeOAuthLogin(ctx, seed, verifier, oauthState, cb, omni.jar.Export())
	}
	if completeResp.Action != "" {
		return nil, &errkind.VerificationError{Kind: strings.ToLower(completeResp.Action)}
	}
	return nil, errkind.New(errkind.BadCredentials, "sign-in did not complete")
}

func (o *omniSession) absorbHeaders(reqURL *url.URL, hdr http.Header) {
	o.jar.AbsorbSetCookies(reqURL, hdr.Values("Set-Cookie"))
	if sticky := strings.TrimSpace(hdr.Get("X-Membership-Sticky")); sticky != "" {
		o.sticky = sticky
	}
	if o.trackingID == "" {
		if cid := strings.TrimSpace(hdr.Get("X-Correlation-ID")); cid != "" {
			o.trackingID = cid
		}
	}
}

func (o *omniSession) bootstrapAuthorize(ctx context.Context, rawAuthURL string) (string, error) {
	authURL, err := url.Parse(rawAuthURL)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, authURL.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", web.WebUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7")
	req.Header.Set("Accept-Language", omniUILocale)
	req.Header.Set("Sec-Fetch-Site", "none")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Upgrade-Insecure-Requests", "1")
	if hdr := o.jar.HeaderForURL(authURL); hdr != "" {
		req.Header.Set("Cookie", hdr)
	}

	resp, err := o.mgr.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	_, readErr := mobile.ReadBody(resp)
	_ = resp.Body.Close()

	o.absorbHeaders(authURL, resp.Header)
	if o.trackingID == "" {
		o.trackingID = web.NewUUIDv4()
	}

	if web.IsRedirectStatus(resp.StatusCode) {
		loc := strings.TrimSpace(resp.Header.Get("Location"))
		if isOAuthCallbackURL(loc) {
			return loc, nil
		}
		return "", errkind.New(errkind.Unknown, "unexpected sign-in redirect")
	}
	if readErr != nil {
		return "", readErr
	}
	if resp.StatusCode != http.StatusOK {
		return "", mobile.MapHTTPStatus(resp.StatusCode, false)
	}
	return "", nil
}

func (o *omniSession) solveStepChallenge(ctx context.Context, solver *challenge.Session, pageType string) (challenge.Challenge, string, error) {
	gcPath := "/util/gc?" + url.Values{
		"client_id":   {ClientID},
		"tracking_id": {o.trackingID},
	}.Encode()

	var gcResp omniGCResponse
	if err := o.postJSONInto(ctx, gcPath, omniGCRequest{
		PageType: pageType,
		Lang:     omniUILocale,
		Rat:      rawJSONOrNil(solver.RatJSON()),
	}, &gcResp); err != nil {
		return challenge.Challenge{}, "", err
	}

	var cdata challenge.CData
	if strings.TrimSpace(gcResp.CData) != "" {
		if err := json.Unmarshal([]byte(gcResp.CData), &cdata); err != nil {
			return challenge.Challenge{}, "", errkind.New(errkind.Unknown, "invalid verification response")
		}
	}

	ch := challenge.Challenge{
		PageType: pageType,
		MData:    gcResp.MData,
		Token:    gcResp.Token,
		CType:    cdata.Body.Result.CType,
		CID:      cdata.Body.Result.CID,
	}
	cres, err := solver.Solve(ctx, ch)
	if err != nil {
		return challenge.Challenge{}, "", err
	}
	return ch, cres, nil
}

func (o *omniSession) pushTelemetry(ctx context.Context, payload json.RawMessage) error {
	endpoint := ChallengerAPIBaseURL + "/p?tracking_id=" + url.QueryEscape(o.trackingID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	origin := o.authOrigin.Scheme + "://" + o.authOrigin.Host
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", omniUILocale)
	req.Header.Set("Origin", origin)
	req.Header.Set("Referer", origin+"/")
	req.Header.Set("User-Agent", web.WebUserAgent)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Sec-Fetch-Dest", "empty")

	resp, err := o.mgr.httpClient.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return nil
}

func (o *omniSession) postJSONInto(ctx context.Context, path string, body any, dest any) error {
	raw, err := o.postJSON(ctx, path, body)
	if err != nil {
		return err
	}
	if dest == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, dest); err != nil {
		return errkind.New(errkind.Unknown, "invalid sign-in response")
	}
	return nil
}

func (o *omniSession) postJSON(ctx context.Context, path string, body any) ([]byte, error) {
	payload, err := challenge.MarshalCompactJSON(body)
	if err != nil {
		return nil, err
	}
	reqURL, err := url.Parse(mobile.JoinURL(AuthBaseURL, path))
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL.String(), bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	origin := o.authOrigin.Scheme + "://" + o.authOrigin.Host
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", omniUILocale)
	req.Header.Set("Origin", origin)
	req.Header.Set("Referer", origin+"/")
	req.Header.Set("User-Agent", web.WebUserAgent)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Sec-Fetch-Dest", "empty")
	if o.trackingID != "" {
		req.Header.Set("X-Correlation-ID", o.trackingID)
		req.Header.Set("X-Device-Touch-Capable", "true")
	}
	if o.sticky != "" {
		req.Header.Set("X-Membership-Sticky", o.sticky)
	}
	if hdr := o.jar.HeaderForURL(reqURL); hdr != "" {
		req.Header.Set("Cookie", hdr)
	}

	resp, err := o.mgr.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	raw, readErr := mobile.ReadBody(resp)
	_ = resp.Body.Close()

	o.absorbHeaders(reqURL, resp.Header)

	if readErr != nil {
		return nil, readErr
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500 {
			var errBody struct {
				Error *omniAPIError `json:"error"`
			}
			if json.Unmarshal(raw, &errBody) == nil && errBody.Error != nil && (errBody.Error.Code != "" || errBody.Error.Message != "") {
				return nil, mapOmniError(errBody.Error)
			}
		}
		return nil, mobile.MapHTTPStatus(resp.StatusCode, false)
	}
	return raw, nil
}

func (o *omniSession) resolveStepRedirect(ctx context.Context, resp *omniLoginStepResponse) (string, bool, error) {
	if cb := extractCallbackFromOmniPayload(resp.Payload); cb != "" {
		return cb, true, nil
	}
	rawRedirect := strings.TrimSpace(resp.RedirectURI)
	if rawRedirect == "" {
		return "", false, nil
	}
	if isOAuthCallbackURL(rawRedirect) {
		return rawRedirect, true, nil
	}
	nextURL, err := o.authOrigin.Parse(rawRedirect)
	if err != nil {
		return "", false, errkind.New(errkind.Unknown, "invalid sign-in redirect")
	}
	cb, err := o.followAuthorizeRedirect(ctx, nextURL)
	if err != nil {
		return "", false, err
	}
	return cb, true, nil
}

func (o *omniSession) followAuthorizeRedirect(ctx context.Context, startURL *url.URL) (string, error) {
	currentURL := startURL
	for range maxLoginRedirects {
		if currentURL == nil || currentURL.User != nil ||
			!strings.EqualFold(currentURL.Scheme, o.authOrigin.Scheme) ||
			!strings.EqualFold(currentURL.Host, o.authOrigin.Host) {
			return "", errkind.New(errkind.Unknown, "unexpected sign-in redirect")
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, currentURL.String(), nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("User-Agent", web.WebUserAgent)
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
		req.Header.Set("Accept-Language", omniUILocale)
		if hdr := o.jar.HeaderForURL(currentURL); hdr != "" {
			req.Header.Set("Cookie", hdr)
		}

		resp, err := o.mgr.httpClient.Do(req)
		if err != nil {
			return "", err
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()

		o.absorbHeaders(currentURL, resp.Header)

		if !web.IsRedirectStatus(resp.StatusCode) {
			return "", errkind.New(errkind.BadCredentials, "sign-in did not complete")
		}
		loc := strings.TrimSpace(resp.Header.Get("Location"))
		if loc == "" {
			return "", errkind.New(errkind.Unknown, "missing redirect location")
		}
		if isOAuthCallbackURL(loc) {
			return loc, nil
		}
		nextURL, err := currentURL.Parse(loc)
		if err != nil {
			return "", errkind.New(errkind.Unknown, "invalid redirect location")
		}
		currentURL = nextURL
	}
	return "", errkind.New(errkind.Unknown, "too many sign-in redirects")
}

func isOAuthCallbackURL(raw string) bool {
	if !strings.HasPrefix(raw, RedirectURI+"?") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	q := u.Query()
	return strings.TrimSpace(q.Get("code")) != "" || strings.TrimSpace(q.Get("error")) != ""
}

func extractCallbackFromOmniPayload(payload json.RawMessage) string {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var pairs []string
	if json.Unmarshal(trimmed, &pairs) == nil && len(pairs) > 0 {
		vals := url.Values{}
		for _, pair := range pairs {
			if k, v, ok := strings.Cut(pair, "="); ok {
				vals.Set(strings.TrimSpace(k), strings.TrimSpace(v))
			}
		}
		if vals.Get("code") != "" {
			return RedirectURI + "?" + vals.Encode()
		}
	}
	var obj struct {
		Code  string `json:"code"`
		State string `json:"state"`
	}
	if json.Unmarshal(trimmed, &obj) == nil && strings.TrimSpace(obj.Code) != "" {
		vals := url.Values{"code": {strings.TrimSpace(obj.Code)}}
		if st := strings.TrimSpace(obj.State); st != "" {
			vals.Set("state", st)
		}
		return RedirectURI + "?" + vals.Encode()
	}
	return ""
}

func rawJSONOrNil(raw json.RawMessage) json.RawMessage {
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		return trimmed
	}
	return nil
}

func mapOmniError(apiErr *omniAPIError) error {
	code := strings.TrimSpace(apiErr.Code)
	switch code {
	case "invalid_credentials", "wrong_password", "password_incorrect", "user_not_found", "invalid_user":
		return errkind.New(errkind.BadCredentials, "invalid email or password")
	case "challenge_failed", "invalid_challenge", "challenge_expired":
		return errkind.New(errkind.BadCredentials, "verification failed")
	case "too_many_attempts", "rate_limited", "locked":
		return errkind.New(errkind.RateLimited, "too many sign-in attempts")
	default:
		return errkind.New(errkind.BadCredentials, "sign-in rejected")
	}
}
