// Package mobile implements Rakuten Ichiba's mobile gateway requests and wire types.
package mobile

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/nsigel/rakuten/internal/errkind"
)

const (
	GuestBaseURL  = "https://app-ichiba-gateway.rakuten.co.jp/mobile-bff/"
	AuthedBaseURL = "https://mobileapp-gateway.rakuten.co.jp/mobile-bff/"
	ClientID      = "ichiba_android_long"
	UserAgent     = "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/136.0.0.0 Mobile Safari/537.36 IchibaApp-jp.co.rakuten.android/15.2.0"

	maxResponseSize = 16 << 20
)

type Common struct {
	Include []string       `json:"include,omitempty"`
	Params  map[string]any `json:"params,omitzero"`
}

type FeatureRequest struct {
	Params any `json:"params,omitempty"`
}

type EnvelopeRequest struct {
	Common   Common                    `json:"common,omitzero"`
	Features map[string]FeatureRequest `json:"features,omitempty"`
}

type EnvelopeResponse struct {
	Body map[string]FeatureResponse `json:"body"`
}

type FeatureResponse struct {
	Data  json.RawMessage `json:"data,omitempty"`
	Error *FeatureError   `json:"error,omitempty"`
}

type FeatureError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Detail  string `json:"detail,omitempty"`
}

func DoEnvelope(ctx context.Context, client *http.Client, baseURL, path, bearerToken string, reqBody any) (*EnvelopeResponse, error) {
	payload := []byte("{}")
	if reqBody != nil {
		var err error
		if payload, err = json.Marshal(reqBody); err != nil {
			return nil, err
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, JoinURL(baseURL, path), bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-clientid", ClientID)
	req.Header.Set("Accept-Language", "ja-JP")
	req.Header.Set("User-Agent", UserAgent)
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := ReadBody(resp)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusMultiStatus {
		return nil, MapHTTPStatus(resp.StatusCode, bearerToken != "")
	}

	var env EnvelopeResponse
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, errkind.New(errkind.Unknown, "invalid response from server")
	}
	return &env, nil
}

func DecodeFeature(env *EnvelopeResponse, featureKey string, authed bool, dest any) error {
	if env == nil {
		return errkind.New(errkind.Unknown, "empty response from server")
	}
	feature, ok := env.Body[featureKey]
	if !ok {
		return errkind.New(errkind.Unknown, "missing expected response data")
	}
	if feature.Error != nil {
		return MapHTTPStatus(feature.Error.Code, authed)
	}
	if dest != nil {
		trimmed, ok := TrimJSONValue(feature.Data)
		if !ok {
			return errkind.New(errkind.Unknown, "empty response data")
		}
		if err := json.Unmarshal(trimmed, dest); err != nil {
			return errkind.New(errkind.Unknown, "invalid response format")
		}
	}
	return nil
}

func MapHTTPStatus(status int, authed bool) error {
	switch {
	case status == http.StatusUnauthorized:
		if authed {
			return errkind.New(errkind.LoginRequired, "session expired")
		}
		return errkind.New(errkind.LoginRequired, "not signed in")
	case status == http.StatusForbidden:
		if authed {
			return errkind.New(errkind.LoginRequired, "session expired")
		}
		return errkind.New(errkind.Unknown, "request rejected")
	case status == http.StatusNotFound:
		return errkind.New(errkind.NotFound, "not found")
	case status == http.StatusConflict:
		return errkind.New(errkind.CartChanged, "cart changed")
	case status == http.StatusTooManyRequests:
		return errkind.New(errkind.RateLimited, "too many requests")
	case status == http.StatusBadRequest:
		return errkind.New(errkind.InvalidInput, "invalid request")
	default:
		return errkind.New(errkind.Unknown, "server error (%d)", status)
	}
}

func ReadBody(resp *http.Response) ([]byte, error) {
	var reader io.Reader = resp.Body
	switch strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding"))) {
	case "", "identity":
	case "gzip":
		gz, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, err
		}
		defer func() { _ = gz.Close() }()
		reader = gz
	default:
		return nil, errkind.New(errkind.Unknown, "unsupported response encoding")
	}
	body, err := io.ReadAll(io.LimitReader(reader, maxResponseSize+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxResponseSize {
		return nil, errkind.New(errkind.Unknown, "response exceeds size limit")
	}
	return body, nil
}

func TrimJSONValue(raw json.RawMessage) ([]byte, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false
	}
	return trimmed, true
}

func JoinURL(base, path string) string {
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(path, "/")
}
