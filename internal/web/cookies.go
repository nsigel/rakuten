// Package web implements Rakuten's web cart and checkout session transport,
// cookie jar, HTML state extraction, and wire types.
package web

import (
	"cmp"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const CanonicalDomain = "rakuten.co.jp"

// StoredCookie is a serializable HTTP cookie preserving quoted values.
type StoredCookie struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Domain   string `json:"domain,omitempty"`
	Path     string `json:"path,omitempty"`
	Expires  string `json:"expires,omitempty"`
	Secure   bool   `json:"secure,omitempty"`
	HttpOnly bool   `json:"httpOnly,omitempty"`
}

// AuthCookieEntry describes one minted auth cookie (Rz, Ra, or Rb).
type AuthCookieEntry struct {
	Name   string
	Value  string
	Expiry string
}

// CookieKey uniquely identifies a cookie slot in CookieJar.
type CookieKey struct {
	Name   string
	Domain string
	Path   string
}

type sessionCookie struct {
	cookie   StoredCookie
	hostOnly bool
}

// CookieJar is a quote-preserving RFC 6265 cookie jar scoped to a single web
// session. Secure cookies are only sent over HTTPS.
type CookieJar struct {
	cookies    map[CookieKey]sessionCookie
	cartOrigin *url.URL
	apiOrigin  *url.URL
}

func NewCookieJar(cartOrigin, apiOrigin *url.URL) *CookieJar {
	return &CookieJar{
		cookies:    make(map[CookieKey]sessionCookie),
		cartOrigin: cartOrigin,
		apiOrigin:  apiOrigin,
	}
}

func (j *CookieJar) AddStored(c StoredCookie) {
	name := strings.TrimSpace(c.Name)
	val := strings.TrimSpace(c.Value)
	if !ValidStoredCookie(name, val) {
		return
	}
	path := NormalizeCookiePath(c.Path)
	rawDom := strings.TrimSpace(c.Domain)
	keyDom := NormalizeCookieDomain(rawDom)
	hostOnly := rawDom != "" && !strings.HasPrefix(rawDom, ".")
	storedDom := rawDom
	if keyDom != "" && !hostOnly {
		storedDom = "." + keyDom
	}
	j.cookies[CookieKey{Name: name, Domain: keyDom, Path: path}] = sessionCookie{
		cookie: StoredCookie{
			Name: name, Value: val, Domain: storedDom, Path: path,
			Expires: c.Expires, Secure: c.Secure, HttpOnly: c.HttpOnly,
		},
		hostOnly: hostOnly,
	}
}

func (j *CookieJar) LookupDomainRoot(name string) (StoredCookie, bool) {
	sc, ok := j.cookies[CookieKey{Name: name, Domain: CanonicalDomain, Path: "/"}]
	if !ok || sc.hostOnly {
		return StoredCookie{}, false
	}
	return sc.cookie, true
}

func (j *CookieJar) ReconcileAuthCookies(entries []AuthCookieEntry) []CookieKey {
	if len(entries) == 0 {
		return nil
	}
	now := time.Now()
	var baseReplaced []CookieKey

	for _, e := range entries {
		val := strings.TrimSpace(e.Value)
		if val == "" || !ValidStoredCookie(e.Name, val) {
			continue
		}

		hasFresherCovering := false
		for k, sc := range j.cookies {
			if k.Name != e.Name {
				continue
			}
			var existingExp time.Time
			if parsed, ok := ParseCookieExpiry(sc.cookie.Expires); ok {
				if !parsed.After(now) {
					delete(j.cookies, k)
					continue
				}
				existingExp = parsed
			}
			if isCheckoutAuthCookieFresher(existingExp, val, e.Expiry) {
				if j.coversCheckoutBases(sc) {
					hasFresherCovering = true
				}
				continue
			}
			delete(j.cookies, k)
		}

		if !hasFresherCovering {
			baseKey := CookieKey{Name: e.Name, Domain: CanonicalDomain, Path: "/"}
			j.cookies[baseKey] = sessionCookie{
				cookie: StoredCookie{
					Name:    e.Name,
					Value:   val,
					Domain:  "." + CanonicalDomain,
					Path:    "/",
					Expires: e.Expiry,
					Secure:  true,
				},
			}
			baseReplaced = append(baseReplaced, baseKey)
		}
	}

	return baseReplaced
}

func isCheckoutAuthCookieFresher(cookieExp time.Time, riamVal, riamExpiry string) bool {
	if strings.TrimSpace(riamVal) == "" {
		return true
	}
	if cookieExp.IsZero() {
		return false
	}
	if riamExp, err := time.Parse(time.RFC3339, riamExpiry); err == nil {
		return cookieExp.After(riamExp)
	}
	return true
}

func (j *CookieJar) coversCheckoutBases(sc sessionCookie) bool {
	if sc.hostOnly || NormalizeCookieDomain(sc.cookie.Domain) == "" || NormalizeCookiePath(sc.cookie.Path) != "/" {
		return false
	}
	if j.cartOrigin == nil || j.apiOrigin == nil || j.cartOrigin.Host == "" || j.apiOrigin.Host == "" {
		return false
	}
	cartRoot := &url.URL{Scheme: j.cartOrigin.Scheme, Host: j.cartOrigin.Host, Path: "/"}
	apiRoot := &url.URL{Scheme: j.apiOrigin.Scheme, Host: j.apiOrigin.Host, Path: "/"}
	return j.cookieMatchesURL(sc, cartRoot) && j.cookieMatchesURL(sc, apiRoot)
}

func (j *CookieJar) AbsorbSetCookies(reqURL *url.URL, headers []string) (setKeys, deletedKeys []CookieKey) {
	now := time.Now()
	for _, raw := range headers {
		parsed, err := http.ParseSetCookie(raw)
		if err != nil {
			continue
		}

		val := parsed.Value
		if parsed.Quoted {
			val = `"` + val + `"`
		}

		path := parsed.Path
		if !strings.HasPrefix(path, "/") {
			path = defaultCookiePath(reqURL)
		}

		var keyDomain, storedDomain string
		var hostOnly bool
		if norm := NormalizeCookieDomain(parsed.Domain); norm != "" {
			if reqURL != nil && !DomainMatchesHost(norm, NormalizeHost(reqURL.Hostname())) {
				continue
			}
			keyDomain, storedDomain = norm, "."+norm
		} else if reqURL != nil && reqURL.Hostname() != "" {
			host := NormalizeHost(reqURL.Hostname())
			keyDomain, storedDomain, hostOnly = host, host, true
		}

		key := CookieKey{Name: parsed.Name, Domain: keyDomain, Path: path}

		var expiresStr string
		switch {
		case parsed.MaxAge < 0:
			delete(j.cookies, key)
			deletedKeys = append(deletedKeys, key)
			continue
		case parsed.MaxAge > 0:
			const maxSeconds = 10 * 365 * 24 * 3600
			expiresStr = now.Add(time.Duration(min(parsed.MaxAge, maxSeconds)) * time.Second).UTC().Format(time.RFC3339)
		default:
			expTime := parsed.Expires
			if expTime.IsZero() && parsed.RawExpires != "" {
				expTime = parseFallbackSetCookieExpires(parsed.RawExpires)
			}
			if !expTime.IsZero() {
				if !expTime.After(now) {
					delete(j.cookies, key)
					deletedKeys = append(deletedKeys, key)
					continue
				}
				expiresStr = expTime.UTC().Format(time.RFC3339)
			}
		}

		j.cookies[key] = sessionCookie{
			cookie: StoredCookie{
				Name: parsed.Name, Value: val, Domain: storedDomain, Path: path,
				Expires: expiresStr, Secure: parsed.Secure, HttpOnly: parsed.HttpOnly,
			},
			hostOnly: hostOnly,
		}
		setKeys = append(setKeys, key)
	}
	return setKeys, deletedKeys
}

func parseFallbackSetCookieExpires(raw string) time.Time {
	for _, layout := range []string{"Mon, 2-Jan-2006 15:04:05 MST", "Mon, 2 Jan 2006 15:04:05 MST", time.RFC850, time.ANSIC} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func (j *CookieJar) Export() []StoredCookie { return j.ExportKeys(nil) }

func (j *CookieJar) ExportKeys(allowed map[CookieKey]bool) []StoredCookie {
	if len(j.cookies) == 0 {
		return nil
	}
	now := time.Now()
	out := make([]StoredCookie, 0, len(j.cookies))
	for k, sc := range j.cookies {
		if (allowed != nil && !allowed[k]) || !ValidStoredCookie(sc.cookie.Name, sc.cookie.Value) || IsStoredCookieExpired(sc.cookie.Expires, now) {
			continue
		}
		out = append(out, sc.cookie)
	}
	if len(out) == 0 {
		return nil
	}
	slices.SortFunc(out, func(a, b StoredCookie) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Domain, b.Domain), cmp.Compare(a.Path, b.Path))
	})
	return out
}

func (j *CookieJar) HeaderForURL(targetURL *url.URL) string {
	if len(j.cookies) == 0 {
		return ""
	}
	now := time.Now()
	matched := make([]StoredCookie, 0, len(j.cookies))
	for _, sc := range j.cookies {
		if !ValidStoredCookie(sc.cookie.Name, sc.cookie.Value) || IsStoredCookieExpired(sc.cookie.Expires, now) || !j.cookieMatchesURL(sc, targetURL) {
			continue
		}
		matched = append(matched, sc.cookie)
	}
	if len(matched) == 0 {
		return ""
	}
	slices.SortFunc(matched, func(a, b StoredCookie) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(len(b.Path), len(a.Path)), cmp.Compare(len(b.Domain), len(a.Domain)), cmp.Compare(a.Domain, b.Domain))
	})
	parts := make([]string, len(matched))
	for i, c := range matched {
		parts[i] = c.Name + "=" + c.Value
	}
	return strings.Join(parts, "; ")
}

func (j *CookieJar) cookieMatchesURL(sc sessionCookie, targetURL *url.URL) bool {
	if targetURL == nil {
		return true
	}
	reqHost := NormalizeHost(targetURL.Hostname())
	if sc.cookie.Secure && !strings.EqualFold(targetURL.Scheme, "https") {
		return false
	}
	if !cookiePathMatches(NormalizeCookiePath(sc.cookie.Path), targetURL.Path) {
		return false
	}
	cDom := NormalizeCookieDomain(sc.cookie.Domain)
	if cDom == "" {
		return true
	}
	if sc.hostOnly {
		return reqHost == cDom
	}
	return DomainMatchesHost(cDom, reqHost)
}

func ValidStoredCookie(name, val string) bool {
	if name == "" || strings.ContainsAny(val, ";\r\n") {
		return false
	}
	_, err := http.ParseSetCookie(name + "=" + val)
	return err == nil
}

func ParseCookieExpiry(expires string) (time.Time, bool) {
	if expires == "" {
		return time.Time{}, false
	}
	exp, err := time.Parse(time.RFC3339, expires)
	return exp, err == nil
}

func IsStoredCookieExpired(expires string, now time.Time) bool {
	exp, ok := ParseCookieExpiry(expires)
	return ok && !exp.After(now)
}

func NormalizeHost(raw string) string {
	return strings.ToLower(strings.TrimSuffix(raw, "."))
}

func NormalizeCookieDomain(raw string) string {
	d := strings.Trim(strings.ToLower(strings.TrimSpace(raw)), ".")
	for i := range len(d) {
		if d[i] <= 0x20 || d[i] >= 0x7f {
			return ""
		}
	}
	return d
}

func NormalizeCookiePath(raw string) string {
	if p := strings.TrimSpace(raw); strings.HasPrefix(p, "/") {
		return p
	}
	return "/"
}

func defaultCookiePath(reqURL *url.URL) string {
	if reqURL != nil && strings.HasPrefix(reqURL.Path, "/") {
		if idx := strings.LastIndexByte(reqURL.Path, '/'); idx > 0 {
			return reqURL.Path[:idx]
		}
	}
	return "/"
}

func DomainMatchesHost(domain, host string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}

func cookiePathMatches(cookiePath, reqPath string) bool {
	reqPath = cmp.Or(reqPath, "/")
	return reqPath == cookiePath ||
		(strings.HasPrefix(reqPath, cookiePath) && (strings.HasSuffix(cookiePath, "/") || reqPath[len(cookiePath)] == '/'))
}
