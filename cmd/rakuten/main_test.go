package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCLI(t *testing.T) {
	cfgDir := t.TempDir()
	hc := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			var body string
			switch r.URL.Path {
			case "/mobile-bff/dynamic/search/v1":
				body = `{"body":{"dynamicSearchInfo":{"data":{"modules":[{"id":"ichiba_search","data":{"pagination":{"numFound":1,"subset":1},"items":[{"code":"100001","name":"Matcha","price":1980,"shop":{"id":200001,"name":"Kyoto Tea"}}]}}]}}}}`
			case "/mobile-bff/itemscreen/get/v16":
				body = `{"body":{"itemInfo":{"data":{"title":"Matcha","variants":[{"skuId":"tin-30g","taxIncludedStandardPrice":1980}]}},"shopInfo":{"data":{"shopId":200001,"shopName":"Kyoto Tea"}}}}`
			default:
				return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
		}),
	}

	exec := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		full := append([]string{"--config", cfgDir}, args...)
		code := run(context.Background(), full, strings.NewReader(""), &stdout, &stderr, hc)
		return code, stdout.String(), stderr.String()
	}

	// Search JSON output.
	code, out, errOut := exec("search", "Matcha")
	if code != 0 {
		t.Fatalf("search exit %d: %s", code, errOut)
	}
	var sr struct {
		Items []struct{ ShopID, ItemID int64 } `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &sr); err != nil || len(sr.Items) != 1 {
		t.Fatalf("search output: %s (%v)", out, err)
	}

	// Item with variant selector.
	code, out, errOut = exec("item", "200001:100001@tin-30g")
	if code != 0 || !strings.Contains(out, `"selectedVariant"`) {
		t.Fatalf("item exit %d: out=%s err=%s", code, out, errOut)
	}

	// Unauthenticated whoami returns exit 10.
	code, _, errOut = exec("whoami")
	if code != 10 || !strings.Contains(errOut, `"login_required"`) {
		t.Fatalf("whoami exit %d: %s", code, errOut)
	}
}
