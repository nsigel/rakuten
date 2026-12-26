package web

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/nsigel/rakuten/internal/errkind"
	"github.com/nsigel/rakuten/internal/mobile"
)

const (
	CartBaseURL        = "https://sp.cart.step.rakuten.co.jp"
	CartAddURL         = "https://direct.step.rakuten.co.jp/rms/mall/cartAdd/"
	CheckoutAPIBaseURL = "https://ui-api.cart.step.rakuten.co.jp"
	WebUserAgent       = "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/136.0.0.0 Mobile Safari/537.36"

	cartBootstrapPath    = "/cart/"
	maxRedirects         = 5
	uiAPIClientID        = "dui-sp"
	initialStateVarName  = "window.__INITIAL_STATE__"
	checkoutTokenVarName = "window.__CHECKOUT_TOKEN__"

	directCartAddOrigin  = "https://item.rakuten.co.jp"
	directCartAddReferer = "https://item.rakuten.co.jp/"
)

var (
	cartOriginURL, _ = url.Parse(CartBaseURL)
	apiOriginURL, _  = url.Parse(CheckoutAPIBaseURL)
)

// ErrSilentSSOInteractive signals that silent re-authentication cannot proceed
// without user interaction.
var ErrSilentSSOInteractive = errors.New("interactive sign-in required")

// SilentSSOFunc attempts a silent auth redirect hop and returns the callback URL.
type SilentSSOFunc func(ctx context.Context, authURL *url.URL, jar *CookieJar) (string, error)

// Session manages cookies, CSRF token, tab ID, and last visited URL across
// Rakuten's web cart and checkout pages.
type Session struct {
	HTTPClient  *http.Client
	Jar         *CookieJar
	CSRFToken   string
	TabID       string
	LastPageURL string
	SilentSSO   SilentSSOFunc
}

func NewSession(httpClient *http.Client, tabID string, sso SilentSSOFunc) *Session {
	if tabID == "" {
		tabID = NewUUIDv4()
	}
	return &Session{
		HTTPClient: httpClient,
		Jar:        NewCookieJar(cartOriginURL, apiOriginURL),
		TabID:      tabID,
		SilentSSO:  sso,
	}
}

func (s *Session) LoadCartState(ctx context.Context) (*CartStatePayload, error) {
	var state CartStatePayload
	if err := s.LoadPageState(ctx, mobile.JoinURL(CartBaseURL, cartBootstrapPath), &state); err != nil {
		return nil, err
	}
	return &state, nil
}

func (s *Session) LoadPageState(ctx context.Context, pageURL string, dest any) error {
	originURL, err := url.Parse(pageURL)
	if err != nil {
		return errkind.New(errkind.InvalidInput, "invalid page URL")
	}
	body, _, err := s.DoPageGet(ctx, originURL, "text/html,application/xhtml+xml", errkind.LoginRequired, false)
	if err != nil {
		return err
	}
	scripts := ExtractInlineScripts(string(body))
	if tok, ok := ExtractJSStringLiteral(scripts, checkoutTokenVarName); ok && tok != "" {
		s.CSRFToken = tok
	}
	rawState, err := ExtractJSObjectLiteral(scripts, initialStateVarName)
	if err != nil {
		return errkind.New(errkind.Unknown, "could not read page state")
	}
	s.absorbTabIDFromJSON(rawState)
	if dest != nil {
		if err := json.Unmarshal(rawState, dest); err != nil {
			return errkind.New(errkind.Unknown, "invalid page state")
		}
	}
	return nil
}

func (s *Session) FollowCallback(ctx context.Context, callbackURL *url.URL, authEntries []AuthCookieEntry) ([]StoredCookie, error) {
	_, receivedKeys, err := s.DoPageGet(ctx, callbackURL, "text/html,application/xhtml+xml,application/json", errkind.BadCredentials, true)
	if err != nil {
		return nil, err
	}
	for _, baseKey := range s.Jar.ReconcileAuthCookies(authEntries) {
		delete(receivedKeys, baseKey)
	}
	return s.Jar.ExportKeys(receivedKeys), nil
}

func (s *Session) DoPageGet(ctx context.Context, startURL *url.URL, accept string, authKind errkind.Kind, trackReceived bool) ([]byte, map[CookieKey]bool, error) {
	currentURL := startURL
	triedSilentSSO := false
	var receivedKeys map[CookieKey]bool
	if trackReceived {
		receivedKeys = make(map[CookieKey]bool)
	}

	for redirects := 0; ; redirects++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, currentURL.String(), nil)
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("User-Agent", WebUserAgent)
		req.Header.Set("Accept-Language", "ja-JP")
		req.Header.Set("Accept", accept)
		if hdr := s.Jar.HeaderForURL(currentURL); hdr != "" {
			req.Header.Set("Cookie", hdr)
		}

		resp, err := s.HTTPClient.Do(req)
		if err != nil {
			return nil, nil, err
		}

		setKeys, deletedKeys := s.AbsorbHeaders(currentURL, resp.Header)
		if receivedKeys != nil {
			for _, k := range deletedKeys {
				delete(receivedKeys, k)
			}
			for _, k := range setKeys {
				receivedKeys[k] = true
			}
		}

		if IsRedirectStatus(resp.StatusCode) {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()

			if redirects >= maxRedirects {
				return nil, nil, errkind.New(errkind.Unknown, "too many redirects")
			}
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			if loc == "" {
				return nil, nil, errkind.New(errkind.Unknown, "empty redirect location")
			}
			nextURL, parseErr := currentURL.Parse(loc)
			if parseErr != nil {
				return nil, nil, errkind.New(errkind.Unknown, "invalid redirect location")
			}
			if IsAuthRedirect(nextURL) {
				if authKind == errkind.LoginRequired && !triedSilentSSO && s.SilentSSO != nil {
					triedSilentSSO = true
					cb, ssoErr := s.SilentSSO(ctx, nextURL, s.Jar)
					if ssoErr == nil {
						if cbURL, cbErr := url.Parse(cb); cbErr == nil {
							currentURL = cbURL
							continue
						}
					} else if !errors.Is(ssoErr, ErrSilentSSOInteractive) {
						return nil, nil, ssoErr
					}
				}
				if authKind == errkind.LoginRequired {
					return nil, nil, &errkind.StepUpError{URL: nextURL.String()}
				}
				return nil, nil, errkind.New(authKind, "verification rejected")
			}
			if !IsAllowedCheckoutURL(nextURL) {
				return nil, nil, errkind.New(errkind.Unknown, "unexpected redirect host")
			}
			currentURL = nextURL
			continue
		}

		body, readErr := mobile.ReadBody(resp)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, nil, readErr
		}
		if authKind == errkind.BadCredentials && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return nil, nil, errkind.New(errkind.BadCredentials, "verification rejected")
		}
		if (authKind == errkind.LoginRequired && resp.StatusCode != http.StatusOK) || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, nil, mobile.MapHTTPStatus(resp.StatusCode, true)
		}

		s.LastPageURL = currentURL.String()
		return body, receivedKeys, nil
	}
}

func (s *Session) AbsorbHeaders(reqURL *url.URL, hdr http.Header) (setKeys, deletedKeys []CookieKey) {
	setKeys, deletedKeys = s.Jar.AbsorbSetCookies(reqURL, hdr.Values("Set-Cookie"))
	if tok := strings.TrimSpace(hdr.Get("x-csrf-token")); tok != "" {
		s.CSRFToken = tok
	}
	return setKeys, deletedKeys
}

func (s *Session) DoAPI(ctx context.Context, method, path string, body any, useTabID bool, dest any) error {
	var bodyReader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(payload)
	}

	reqURL, err := url.Parse(mobile.JoinURL(CheckoutAPIBaseURL, path))
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, reqURL.String(), bodyReader)
	if err != nil {
		return err
	}

	referer := cmp.Or(s.LastPageURL, mobile.JoinURL(CartBaseURL, cartBootstrapPath))
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-client-id", uiAPIClientID)
	req.Header.Set("x-co-request-id", NewUUIDv4())
	req.Header.Set("Origin", originFromURL(referer))
	req.Header.Set("Referer", referer)
	req.Header.Set("User-Agent", WebUserAgent)
	req.Header.Set("Accept-Language", "ja-JP")
	if useTabID && s.TabID != "" {
		req.Header.Set("x-client-tab-id", s.TabID)
	}
	if s.CSRFToken != "" {
		req.Header.Set("x-csrf-token", s.CSRFToken)
	}
	if hdr := s.Jar.HeaderForURL(reqURL); hdr != "" {
		req.Header.Set("Cookie", hdr)
	}

	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := mobile.ReadBody(resp)
	if err != nil {
		return err
	}
	s.AbsorbHeaders(reqURL, resp.Header)

	trimmed := bytes.TrimSpace(respBody)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var meta uiAPIMetaEnvelope
		if json.Unmarshal(trimmed, &meta) == nil {
			s.absorbTabIDFromMeta(&meta)
			if len(meta.Error) > 0 {
				var apiErr uiAPIError
				if json.Unmarshal(meta.Error, &apiErr) == nil &&
					cmp.Or(strings.TrimSpace(apiErr.ErrorType), strings.TrimSpace(apiErr.ErrorCode), strings.TrimSpace(apiErr.ErrorMessage)) != "" {
					return mapUIAPIError(resp.StatusCode, &apiErr)
				}
			}
		}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mobile.MapHTTPStatus(resp.StatusCode, true)
	}
	if dest != nil && len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, dest); err != nil {
			return errkind.New(errkind.Unknown, "invalid server response")
		}
	}
	return nil
}

func (s *Session) PostCartAdd(ctx context.Context, shopID, itemID int64, variantID string, quantity int) (*DirectCartAddResponse, error) {
	addURL, err := url.Parse(CartAddURL)
	if err != nil {
		return nil, err
	}
	form := url.Values{
		"device":          {"sp"},
		"shopid":          {strconv.FormatInt(shopID, 10)},
		"itemid":          {strconv.FormatInt(itemID, 10)},
		"units":           {strconv.Itoa(quantity)},
		"response_encode": {"utf8"},
	}
	if variantID != "" {
		form.Set("variant_id", variantID)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, addURL.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Origin", directCartAddOrigin)
	req.Header.Set("Referer", directCartAddReferer)
	req.Header.Set("Accept-Language", "ja-JP,ja;q=0.9")
	req.Header.Set("User-Agent", WebUserAgent)
	if hdr := s.Jar.HeaderForURL(addURL); hdr != "" {
		req.Header.Set("Cookie", hdr)
	}

	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	s.AbsorbHeaders(addURL, resp.Header)

	body, err := mobile.ReadBody(resp)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, mobile.MapHTTPStatus(resp.StatusCode, true)
	}

	var parsed DirectCartAddResponse
	if err := json.Unmarshal(bytes.TrimSpace(body), &parsed); err != nil {
		return nil, errkind.New(errkind.Unknown, "invalid cart response")
	}
	return &parsed, nil
}

type uiAPIMetaEnvelope struct {
	ClientTabID json.RawMessage `json:"clientTabId,omitempty"`
	UIControl   json.RawMessage `json:"uiControl,omitempty"`
	Error       json.RawMessage `json:"error,omitempty"`
}

type cartUIControl struct {
	ClientTabID string `json:"clientTabId,omitempty"`
	ActionLog   *struct {
		TabID string `json:"tabId,omitempty"`
	} `json:"actionLog,omitempty"`
}

type uiAPIError struct {
	ErrorType    string `json:"errorType,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
	ErrorCode    string `json:"errorCode,omitempty"`
}

func (s *Session) absorbTabIDFromJSON(raw []byte) {
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && trimmed[0] == '{' {
		var meta uiAPIMetaEnvelope
		if json.Unmarshal(trimmed, &meta) == nil {
			s.absorbTabIDFromMeta(&meta)
		}
	}
}

func (s *Session) absorbTabIDFromMeta(meta *uiAPIMetaEnvelope) {
	var topLevel, ctrlID, logID string
	if len(meta.ClientTabID) > 0 {
		_ = json.Unmarshal(meta.ClientTabID, &topLevel)
	}
	if len(meta.UIControl) > 0 {
		var c cartUIControl
		if json.Unmarshal(meta.UIControl, &c) == nil {
			ctrlID = strings.TrimSpace(c.ClientTabID)
			if c.ActionLog != nil {
				logID = strings.TrimSpace(c.ActionLog.TabID)
			}
		}
	}
	if tid := cmp.Or(ctrlID, logID, strings.TrimSpace(topLevel)); tid != "" {
		s.TabID = tid
	}
}

func IsRedirectStatus(code int) bool {
	return code == http.StatusMovedPermanently || code == http.StatusFound ||
		code == http.StatusSeeOther || code == http.StatusTemporaryRedirect ||
		code == http.StatusPermanentRedirect
}

func IsAuthRedirect(u *url.URL) bool {
	if u == nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return false
	}
	host := NormalizeHost(u.Hostname())
	return host == "login.account.rakuten.com" || host == "id.rakuten.co.jp" || strings.HasSuffix(host, ".id.rakuten.co.jp")
}

func IsAllowedCheckoutURL(u *url.URL) bool {
	if u == nil || u.User != nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	if u.Port() != "" && u.Port() != "443" {
		return false
	}
	host := NormalizeHost(u.Hostname())
	return strings.HasSuffix(host, ".step.rakuten.co.jp") && !strings.HasPrefix(host, ".")
}

func IsCheckoutErrorRedirect(u *url.URL) bool {
	if !IsAllowedCheckoutURL(u) {
		return false
	}
	p := strings.TrimRight(strings.ToLower(strings.TrimSpace(u.Path)), "/")
	return p == "/error" || strings.HasPrefix(p, "/error/")
}

func IsCompletePath(p string) bool {
	p = strings.ToLower(strings.TrimSpace(p))
	p, _, _ = strings.Cut(p, "?")
	p, _, _ = strings.Cut(p, "#")
	return strings.TrimRight(p, "/") == "/complete"
}

func originFromURL(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Scheme != "" && u.Host != "" {
		return u.Scheme + "://" + u.Host
	}
	return strings.TrimRight(rawURL, "/")
}

func mapUIAPIError(statusCode int, apiErr *uiAPIError) error {
	errType := strings.TrimSpace(apiErr.ErrorType)
	errCode := strings.TrimSpace(apiErr.ErrorCode)
	errMsg := strings.TrimSpace(apiErr.ErrorMessage)
	detail := cmp.Or(errMsg, "request failed")

	upper := strings.ToUpper(errType + " " + errCode)
	lower := strings.ToLower(errMsg)

	isQtyLimit := containsAny(upper, "QUANTITY", "MAX_QTY", "QTY_LIMIT", "PURCHASE_LIMIT", "ORDER_LIMIT", "CART_LIMIT", "ITEM_LIMIT", "BUY_LIMIT", "UPPER_LIMIT") ||
		containsAny(lower, "quantity limit", "purchase limit", "cart limit", "maximum quantity", "購入上限", "数量上限", "個数制限", "購入可能数")

	switch {
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden ||
		containsAny(upper, "AUTH", "UNAUTHORIZED", "SESSION_EXPIRED", "CSRF", "LOGIN"):
		return errkind.New(errkind.LoginRequired, "session expired")
	case statusCode == http.StatusNotFound || strings.Contains(upper, "NOT_FOUND"):
		return errkind.New(errkind.NotFound, "%s", detail)
	case statusCode == http.StatusTooManyRequests || containsAny(upper, "RATE_LIMIT", "TOO_MANY"):
		return errkind.New(errkind.RateLimited, "too many requests")
	case statusCode == http.StatusConflict || containsAny(upper, "CART_CHANGED", "CONFLICT"):
		return errkind.New(errkind.CartChanged, "cart changed")
	case isQtyLimit:
		return errkind.New(errkind.QuantityLimit, "%s", detail)
	case containsAny(upper, "STOCK", "SOLD_OUT", "SOLDOUT") || containsAny(lower, "out of stock", "在庫"):
		return errkind.New(errkind.OutOfStock, "%s", detail)
	case statusCode == http.StatusBadRequest || containsAny(upper, "INVALID", "VALIDATION"):
		return errkind.New(errkind.InvalidInput, "%s", detail)
	default:
		return errkind.New(errkind.Unknown, "%s", detail)
	}
}

func containsAny(s string, substrs ...string) bool {
	for _, sub := range substrs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
