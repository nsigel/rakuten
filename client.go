// Package rakuten provides a Go client for Rakuten Ichiba (rakuten.co.jp):
// catalog search, item details and variants, customer reviews, competing shop
// offers, account sign-in, cart management, and checkout.
package rakuten

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/saucesteals/mimic"
	"github.com/saucesteals/mimic/chromium"

	"github.com/nsigel/rakuten/internal/auth"
	"github.com/nsigel/rakuten/internal/mobile"
)

const (
	defaultHTTPTimeout = 30 * time.Second
	chromeVersion      = "136.0.0.0"
)

// Options configures a Client. All fields are optional.
type Options struct {
	// HTTPClient overrides the HTTP client used for requests. It is
	// shallow-copied and never mutated.
	HTTPClient *http.Client

	// SessionStore persists sign-in state across calls or processes.
	// When nil, sessions live only in memory.
	SessionStore SessionStore
}

// SessionStore persists opaque session data across calls or processes.
// Load returns (nil, nil) when no session is stored.
type SessionStore interface {
	Load(ctx context.Context) ([]byte, error)
	Save(ctx context.Context, data []byte) error
	Delete(ctx context.Context) error
}

type fileStore struct{ path string }

// NewFileStore returns a SessionStore backed by a 0600 file at path.
func NewFileStore(path string) SessionStore { return &fileStore{path: path} }

func (f *fileStore) Load(_ context.Context) ([]byte, error) {
	data, err := os.ReadFile(f.path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read session: %w", err)
	}
	return data, nil
}

func (f *fileStore) Save(_ context.Context, data []byte) error {
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create session directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".session-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp session file: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write session: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close session: %w", err)
	}
	if err := os.Rename(tmpPath, f.path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replace session: %w", err)
	}
	return nil
}

func (f *fileStore) Delete(_ context.Context) error {
	if err := os.Remove(f.path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Client is a Rakuten Ichiba client. It is safe for concurrent use.
type Client struct {
	httpClient *http.Client
	auth       *auth.Manager
}

var defaultTransport = sync.OnceValues(func() (mimic.Transport, error) {
	profile, err := chromium.New(chromium.Config{
		Brand:    chromium.Chrome,
		Version:  chromeVersion,
		Platform: chromium.Android,
	})
	if err != nil {
		return nil, err
	}
	var base *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok && dt != nil {
		base = dt.Clone()
	} else {
		base = &http.Transport{Proxy: http.ProxyFromEnvironment}
	}
	return mimic.NewTransport(mimic.Config{Profile: profile, HTTP: base})
})

// New creates a Client with the given options.
func New(opts Options) (*Client, error) {
	hc := opts.HTTPClient
	if hc == nil {
		tr, err := defaultTransport()
		if err != nil {
			return nil, wrapErr(err)
		}
		hc = &http.Client{Transport: tr, Timeout: defaultHTTPTimeout}
	} else {
		copied := *hc
		hc = &copied
		if hc.Timeout == 0 {
			hc.Timeout = defaultHTTPTimeout
		}
	}
	hc.Jar = nil
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	return &Client{
		httpClient: hc,
		auth:       auth.NewManager(hc, opts.SessionStore),
	}, nil
}

// Account holds profile and point information for the signed-in account.
type Account struct {
	ID        string        `json:"id,omitempty"`
	Name      string        `json:"name,omitempty"`
	Email     string        `json:"email,omitempty"`
	ExpiresAt time.Time     `json:"expiresAt,omitempty"`
	Points    *MemberPoints `json:"points,omitempty"`
}

// MemberPoints holds the account's Rakuten Point balance and membership rank.
type MemberPoints struct {
	Total    int64  `json:"total,omitempty"`
	Regular  int64  `json:"regular,omitempty"`
	Limited  int64  `json:"limited,omitempty"`
	Rank     string `json:"rank,omitempty"`
	RankCode int    `json:"rankCode,omitempty"`
	NickName string `json:"nickName,omitempty"`
}

// Login signs in with email and password.
func (c *Client) Login(ctx context.Context, email, password string) (*Account, error) {
	email = strings.TrimSpace(email)
	if email == "" {
		return nil, errf(ErrInvalidInput, "email is required")
	}
	if password == "" {
		return nil, errf(ErrInvalidInput, "password is required")
	}
	sess, err := c.auth.Login(ctx, email, password)
	if err != nil {
		return nil, wrapErr(err)
	}
	return accountFromSession(sess), nil
}

// CompleteStepUp finishes an additional sign-in step using the callback URL
// captured after opening StepUpError.URL.
func (c *Client) CompleteStepUp(ctx context.Context, callbackURL string) (*Account, error) {
	sess, err := c.auth.CompleteStepUp(ctx, callbackURL)
	if err != nil {
		return nil, wrapErr(err)
	}
	return accountFromSession(sess), nil
}

// Logout clears the stored session and revokes it server-side when possible.
func (c *Client) Logout(ctx context.Context) error {
	return wrapErr(c.auth.Logout(ctx))
}

// LoggedIn reports whether a session is currently stored without making a
// network request.
func (c *Client) LoggedIn(ctx context.Context) (bool, error) {
	ok, err := c.auth.LoggedIn(ctx)
	if err != nil {
		return false, wrapErr(err)
	}
	return ok, nil
}

// WhoAmI returns the signed-in account and its point balance.
func (c *Client) WhoAmI(ctx context.Context) (*Account, error) {
	sess, err := c.auth.LoadAuthenticated(ctx)
	if err != nil {
		return nil, wrapErr(err)
	}
	acct := accountFromSession(sess)

	var memberInfo mobile.MemberPointInfoData
	reqBody := mobile.EnvelopeRequest{
		Common: mobile.Common{Include: []string{mobile.MemberPointsFeat}},
	}
	if err := c.doMobileAuthed(ctx, mobile.MemberPointsPath, reqBody, mobile.MemberPointsFeat, &memberInfo); err == nil {
		if memberInfo.BasicInfo != nil {
			if name := cmp.Or(
				strings.TrimSpace(strings.TrimSpace(memberInfo.BasicInfo.LastName)+" "+strings.TrimSpace(memberInfo.BasicInfo.FirstName)),
				strings.TrimSpace(memberInfo.BasicInfo.NickName),
			); name != "" {
				acct.Name = name
			}
			if acct.Email == "" {
				acct.Email = strings.TrimSpace(memberInfo.BasicInfo.Email)
			}
		}
		if pts := extractMemberPoints(&memberInfo); pts != nil {
			acct.Points = pts
		}
		if refreshed, loadErr := c.auth.Load(ctx); loadErr == nil && refreshed.Authenticated() {
			if exp := refreshed.PreferredExpiry(); !exp.IsZero() {
				acct.ExpiresAt = exp
			}
		}
	}
	return acct, nil
}

func accountFromSession(s *auth.Session) *Account {
	if s == nil {
		return &Account{}
	}
	return &Account{
		ID:        s.IDTokenSub,
		Name:      s.AccountName,
		Email:     s.Email,
		ExpiresAt: s.PreferredExpiry(),
	}
}

func extractMemberPoints(d *mobile.MemberPointInfoData) *MemberPoints {
	if d == nil {
		return nil
	}
	var mp MemberPoints
	hasAny := false
	if d.PointInfo != nil {
		mp.Total = d.PointInfo.TotalPoint
		mp.Regular = d.PointInfo.NormalPoint
		mp.Limited = d.PointInfo.TimeLimitedPoint
		hasAny = mp.Total != 0 || mp.Regular != 0 || mp.Limited != 0
	}
	if d.RankInfo != nil {
		mp.Rank = strings.TrimSpace(d.RankInfo.RankName)
		mp.RankCode = d.RankInfo.RankCode
		hasAny = hasAny || mp.Rank != "" || mp.RankCode != 0
	}
	if d.BasicInfo != nil && strings.TrimSpace(d.BasicInfo.NickName) != "" {
		mp.NickName = strings.TrimSpace(d.BasicInfo.NickName)
		hasAny = true
	}
	if !hasAny {
		return nil
	}
	return &mp
}

func (c *Client) doMobileGuestEnvelope(ctx context.Context, path string, reqBody any) (*mobile.EnvelopeResponse, error) {
	env, err := mobile.DoEnvelope(ctx, c.httpClient, mobile.GuestBaseURL, path, "", reqBody)
	if err != nil {
		return nil, wrapErr(err)
	}
	return env, nil
}

func (c *Client) doMobileGuest(ctx context.Context, path string, reqBody any, featureKey string, dest any) error {
	env, err := c.doMobileGuestEnvelope(ctx, path, reqBody)
	if err != nil {
		return err
	}
	return wrapErr(mobile.DecodeFeature(env, featureKey, false, dest))
}

func (c *Client) doMobileAuthed(ctx context.Context, path string, reqBody any, featureKey string, dest any) error {
	token, err := c.auth.EnsureAccessToken(ctx, "")
	if err != nil {
		return wrapErr(err)
	}
	env, err := mobile.DoEnvelope(ctx, c.httpClient, mobile.AuthedBaseURL, path, token, reqBody)
	if err == nil {
		err = mobile.DecodeFeature(env, featureKey, true, dest)
	}
	err = wrapErr(err)
	if !errors.Is(err, ErrLoginRequired) {
		return err
	}

	token, refreshErr := c.auth.EnsureAccessToken(ctx, token)
	if refreshErr != nil {
		return wrapErr(refreshErr)
	}
	env, err = mobile.DoEnvelope(ctx, c.httpClient, mobile.AuthedBaseURL, path, token, reqBody)
	if err == nil {
		err = mobile.DecodeFeature(env, featureKey, true, dest)
	}
	return wrapErr(err)
}
