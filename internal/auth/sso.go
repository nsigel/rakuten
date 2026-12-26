package auth

import (
	"bytes"
	"cmp"
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"

	"github.com/nsigel/rakuten/internal/errkind"
	"github.com/nsigel/rakuten/internal/mobile"
	"github.com/nsigel/rakuten/internal/web"
)

const (
	sessionAlignPath      = "/rms/nid/sessionAlign"
	maxSilentSSOBodyBytes = 64 << 10
)

type silentSSOResult struct {
	callbackURL    string
	ssoCookies     []web.StoredCookie
	ssoChanged     bool
	alignedCookies bool
}

func (m *Manager) resolveSilentSSO(ctx context.Context, s *Session, authorizeURL *url.URL, cartJar *web.CookieJar) (*silentSSOResult, error) {
	if s == nil || authorizeURL == nil || !s.HasSSOCookies(time.Now()) {
		return nil, web.ErrSilentSSOInteractive
	}
	authBase, _ := url.Parse(AuthBaseURL)
	if authorizeURL.User != nil ||
		!strings.EqualFold(authorizeURL.Scheme, "https") ||
		!strings.EqualFold(authorizeURL.Host, authBase.Host) ||
		(authorizeURL.Path != "/sso/authorize" && authorizeURL.Path != "/sso/authorize/") {
		return nil, web.ErrSilentSSOInteractive
	}

	silentURL := *authorizeURL
	q := silentURL.Query()
	q.Set("prompt", "none")
	silentURL.RawQuery = q.Encode()

	ssoJar := web.NewCookieJar(nil, nil)
	now := time.Now()
	for _, ck := range s.SSOCookies {
		if !web.IsStoredCookieExpired(ck.Expires, now) {
			ssoJar.AddStored(ck)
		}
	}
	cookieHdr := ssoJar.HeaderForURL(&silentURL)
	if cookieHdr == "" {
		return nil, web.ErrSilentSSOInteractive
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, silentURL.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", web.WebUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("Accept-Language", "ja-JP")
	req.Header.Set("Cookie", cookieHdr)

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxSilentSSOBodyBytes))
	_ = resp.Body.Close()

	res := &silentSSOResult{}
	if setKeys, delKeys := ssoJar.AbsorbSetCookies(&silentURL, resp.Header.Values("Set-Cookie")); len(setKeys) > 0 || len(delKeys) > 0 {
		res.ssoCookies = ssoJar.Export()
		res.ssoChanged = true
	}

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return nil, mobile.MapHTTPStatus(resp.StatusCode, true)
	}
	if web.IsRedirectStatus(resp.StatusCode) {
		cb, ok := validateSilentSSORedirect(&silentURL, resp.Header.Get("Location"))
		if !ok {
			return nil, web.ErrSilentSSOInteractive
		}
		res.callbackURL = cb
		return res, nil
	}
	if resp.StatusCode != http.StatusOK || readErr != nil {
		return nil, web.ErrSilentSSOInteractive
	}

	actionRaw, formVals, ok := extractSessionAlignForm(body)
	if !ok {
		return nil, web.ErrSilentSSOInteractive
	}
	alignURL, ok := validateSessionAlignURL(&silentURL, actionRaw)
	if !ok {
		return nil, web.ErrSilentSSOInteractive
	}

	alignReq, err := http.NewRequestWithContext(ctx, http.MethodPost, alignURL.String(), strings.NewReader(formVals.Encode()))
	if err != nil {
		return nil, err
	}
	alignReq.Header.Set("User-Agent", web.WebUserAgent)
	alignReq.Header.Set("Accept", "text/html,application/xhtml+xml")
	alignReq.Header.Set("Accept-Language", "ja-JP")
	alignReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	alignReq.Header.Set("Origin", AuthBaseURL)
	alignReq.Header.Set("Referer", AuthBaseURL+"/")
	if cartJar != nil {
		if hdr := cartJar.HeaderForURL(alignURL); hdr != "" {
			alignReq.Header.Set("Cookie", hdr)
		}
	}

	alignResp, err := m.httpClient.Do(alignReq)
	if err != nil {
		return nil, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(alignResp.Body, 4096))
	_ = alignResp.Body.Close()

	if alignResp.StatusCode == http.StatusTooManyRequests || alignResp.StatusCode >= 500 {
		return nil, mobile.MapHTTPStatus(alignResp.StatusCode, true)
	}

	if alignSetCookies := alignResp.Header.Values("Set-Cookie"); len(alignSetCookies) > 0 && cartJar != nil {
		if setKeys, delKeys := cartJar.AbsorbSetCookies(alignURL, alignSetCookies); len(setKeys) > 0 || len(delKeys) > 0 {
			res.alignedCookies = true
		}
	}

	if !web.IsRedirectStatus(alignResp.StatusCode) {
		return nil, web.ErrSilentSSOInteractive
	}
	cb, ok := validateSilentSSORedirect(alignURL, alignResp.Header.Get("Location"))
	if !ok {
		return nil, web.ErrSilentSSOInteractive
	}
	res.callbackURL = cb
	return res, nil
}

func validateSilentSSORedirect(baseURL *url.URL, rawLoc string) (string, bool) {
	loc := strings.TrimSpace(rawLoc)
	if loc == "" {
		return "", false
	}
	nextURL, err := baseURL.Parse(loc)
	if err != nil || nextURL.Query().Get("error") != "" {
		return "", false
	}
	if !web.IsAllowedCheckoutURL(nextURL) {
		return "", false
	}
	return nextURL.String(), true
}

func validateSessionAlignURL(baseURL *url.URL, rawAction string) (*url.URL, bool) {
	memberBase, _ := url.Parse(MemberIDBaseURL)
	actionURL, err := baseURL.Parse(strings.TrimSpace(rawAction))
	if err != nil || actionURL.User != nil {
		return nil, false
	}
	if !strings.EqualFold(actionURL.Scheme, "https") || !strings.EqualFold(actionURL.Host, memberBase.Host) || actionURL.Path != sessionAlignPath {
		return nil, false
	}
	return actionURL, true
}

func extractSessionAlignForm(body []byte) (string, url.Values, bool) {
	tok := html.NewTokenizer(bytes.NewReader(body))
	var (
		inForm bool
		action string
		vals   url.Values
	)
	for {
		tt := tok.Next()
		if tt == html.ErrorToken {
			return "", nil, false
		}
		switch tt {
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := tok.TagName()
			if bytes.EqualFold(name, []byte("form")) && hasAttr {
				var id, act, method string
				for hasAttr {
					var k, v []byte
					k, v, hasAttr = tok.TagAttr()
					switch strings.ToLower(string(k)) {
					case "id":
						id = strings.TrimSpace(string(v))
					case "action":
						act = html.UnescapeString(strings.TrimSpace(string(v)))
					case "method":
						method = strings.ToLower(strings.TrimSpace(string(v)))
					}
				}
				if act != "" && (id == "post_form" || method == "post") {
					inForm, action, vals = true, act, url.Values{}
				}
			} else if inForm && bytes.EqualFold(name, []byte("input")) && hasAttr {
				var kName, vVal string
				for hasAttr {
					var k, v []byte
					k, v, hasAttr = tok.TagAttr()
					switch strings.ToLower(string(k)) {
					case "name":
						kName = html.UnescapeString(string(v))
					case "value":
						vVal = html.UnescapeString(string(v))
					}
				}
				if kName != "" {
					vals.Set(kName, vVal)
				}
			}
		case html.EndTagToken:
			name, _ := tok.TagName()
			if inForm && bytes.EqualFold(name, []byte("form")) {
				if vals.Get("align_token") != "" {
					return action, vals, true
				}
				inForm = false
			}
		}
	}
}

func (m *Manager) persistSilentSSOCookies(ctx context.Context, s *Session, res *silentSSOResult, jar *web.CookieJar) {
	if s == nil || res == nil || (!res.ssoChanged && !res.alignedCookies) {
		return
	}
	var rz, rzExp, ra, raExp, rb, rbExp string
	if res.alignedCookies && jar != nil {
		if ck, ok := jar.LookupDomainRoot("Rz"); ok {
			rz, rzExp = ck.Value, ck.Expires
		}
		if ck, ok := jar.LookupDomainRoot("Ra"); ok {
			ra, raExp = ck.Value, ck.Expires
		}
		if ck, ok := jar.LookupDomainRoot("Rb"); ok {
			rb, rbExp = ck.Value, ck.Expires
		}
	}

	apply := func(st *Session) {
		if res.ssoChanged {
			st.SSOCookies = res.ssoCookies
		}
		if rz != "" {
			st.RzCookie, st.RzExpiry = rz, cmp.Or(rzExp, st.RzExpiry)
		}
		if ra != "" {
			st.RaCookie, st.RaExpiry = ra, cmp.Or(raExp, st.RaExpiry)
		}
		if rb != "" {
			st.RbCookie, st.RbExpiry = rb, cmp.Or(rbExp, st.RbExpiry)
		}
	}
	apply(s)
	m.UpdateIfSessionMatches(ctx, s.SessionID, func(latest *Session) bool {
		apply(latest)
		return true
	})
}

func (m *Manager) CompleteStepUp(ctx context.Context, callbackURL string) (*Session, error) {
	callbackURL = strings.TrimSpace(callbackURL)
	if callbackURL == "" {
		return nil, errkind.New(errkind.InvalidInput, "callback URL is required")
	}
	if _, err := m.LoadAuthenticated(ctx); err != nil {
		return nil, err
	}

	cbURL, err := url.Parse(callbackURL)
	if err != nil || !web.IsAllowedCheckoutURL(cbURL) {
		return nil, errkind.New(errkind.InvalidInput, "invalid verification callback URL")
	}

	s, err := m.EnsureCookies(ctx, false)
	if err != nil {
		return nil, err
	}

	ws := m.NewWebSession(ctx, s, true)
	received, err := ws.FollowCallback(ctx, cbURL, s.AuthCookieEntries())
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	latest, err := m.loadLocked(ctx)
	if err != nil {
		return nil, err
	}
	if !latest.Authenticated() {
		return nil, errkind.New(errkind.LoginRequired, "not signed in")
	}
	if s.SessionID != "" && latest.SessionID != s.SessionID {
		return nil, errkind.New(errkind.LoginRequired, "session changed; try again")
	}
	latest.CheckoutCookies = received
	if err := m.saveLocked(ctx, latest); err != nil {
		return nil, err
	}
	return latest.Clone(), nil
}
