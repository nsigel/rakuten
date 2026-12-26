package rakuten_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsigel/rakuten"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func httpResp(status int, body string, hdrs ...[2]string) *http.Response {
	h := make(http.Header)
	for _, kv := range hdrs {
		h.Add(kv[0], kv[1])
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func newStubClient(t *testing.T, store rakuten.SessionStore) (*rakuten.Client, *bool) {
	t.Helper()
	var (
		inCart       bool
		require3DS   bool
		seenNonce    bool
		couponActive bool
		oauthState   string
	)
	cartState := func() string {
		if !inCart {
			return `{"checkoutUser":{"isLoggedIn":true},"shopDisplayOrder":{"cart":[]},"shops":{},"shopItems":{},"shopItemSubtotals":{}}`
		}
		return `{"checkoutUser":{"isLoggedIn":true},"shopDisplayOrder":{"cart":["200001"]},"shops":{"200001":{"shopId":200001,"shopName":"Kyoto Tea House"}},"shopItems":{"200001":{"itemDisplayOrder":["line-1"],"items":{"line-1":{"orderLineId":"line-1","shopId":200001,"itemId":100001,"itemName":"Uji Matcha","price":1980,"quantity":1,"variantId":"tin-30g"}}}},"shopItemSubtotals":{"200001":{"itemTotalPrice":1980,"itemTotalCount":1},"SUM":{"itemTotalPrice":1980,"itemTotalCount":1}}}`
	}
	step1State := func() string {
		disc, total := 0, 1980
		if couponActive {
			disc, total = 300, 1680
		}
		return `{"checkoutUser":{"isLoggedIn":true},"shopItemSubtotals":{"200001":{"itemTotalPrice":1980,"paymentAmount":` + itoa(total) + `,"couponDiscount":` + itoa(disc) + `},"SUM":{"itemTotalPrice":1980,"paymentAmount":` + itoa(total) + `,"couponDiscount":` + itoa(disc) + `}},"shippingInfo":{"shippingAddressesDisplayOrder":["addr-1","addr-2"],"shippingAddresses":{"addr-1":{"lastName":"Yamada","firstName":"Taro","postalCode":"150-0001","prefectureId":"13","city":"Shibuya","street":"1-1","defaultAddress":true,"selected":true},"addr-2":{"lastName":"Yamada","firstName":"Taro","postalCode":"530-0001","prefectureId":"27","city":"Osaka","street":"2-2"}}},"paymentInfo":{"userCreditCards":{"creditCardsDisplayOrder":["card-1"],"creditCards":{"card-1":{"brandId":1,"last4digit":"4242","expiry":"12/2029"}}},"shopPayments":{"200001":{"selectedPaymentMethod":{"paymentId":"13"},"payments":{"1":{"paymentName":"Credit Card"},"13":{"paymentName":"7-Eleven"}}}}},"shopShippingMethods":{"200001":{"selectedShippingMethod":{"methodId":1,"carrierId":10},"shippingMethodDetails":[{"methodId":1,"carrierId":10,"methodDisplayName":"Standard","fee":0},{"methodId":2,"carrierId":20,"methodDisplayName":"Express","fee":500}]}},"shopCoupons":{"200001":[{"couponCode":"SAVE300","couponName":"300 yen off","discountPrice":300,"usable":true,"selected":` + btoa(couponActive) + `}]}}`
	}

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host + r.URL.Path {
		case "app-ichiba-gateway.rakuten.co.jp/mobile-bff/dynamic/search/v1":
			return httpResp(200, `{"body":{"dynamicSearchInfo":{"data":{"modules":[{"id":"ichiba_search","data":{"pagination":{"numFound":2,"subset":2},"items":[{"code":"100001","name":"Uji Matcha","price":1980,"url":"https://item.rakuten.co.jp/tea/1/","variantId":"tin-30g","shop":{"id":200001,"name":"Kyoto Tea House"}},{"code":"100002","name":"Uji Matcha","price":1850,"url":"https://item.rakuten.co.jp/osaka/2/","shop":{"id":200002,"name":"Osaka Tea"}}]}}]}}}}`), nil
		case "app-ichiba-gateway.rakuten.co.jp/mobile-bff/itemscreen/get/v16":
			return httpResp(200, `{"body":{"itemInfo":{"data":{"title":"Uji Matcha","itemUrl":"https://item.rakuten.co.jp/tea/1/","inventoryType":2,"variantSelectors":[{"key":"size","label":"Size","values":[{"value":"30g","label":"30g"}]}],"variants":[{"skuId":"tin-30g","taxIncludedStandardPrice":1980,"quantity":5,"selectorValues":[{"key":"size","value":"30g"}],"articleNumber":{"value":"4901234567890"}}]}},"shopInfo":{"data":{"shopId":200001,"shopName":"Kyoto Tea House"}}}}`), nil
		case "app-ichiba-gateway.rakuten.co.jp/mobile-bff/review/list/v3":
			return httpResp(200, `{"body":{"reviewListInfo":{"data":{"summary":{"total":1,"pageCount":1,"evaluationTotals":[{"evaluationNumber":5,"count":1}]},"reviews":[{"nickname":"hanako","theme":"Great","body":"Smooth taste","userEvaluation":5,"regTime":"2026-04-01","buyFlag":1}]}}}}`), nil
		case "login.account.rakuten.com/sso/authorize":
			oauthState = r.URL.Query().Get("state")
			return httpResp(200, `<html></html>`, [2]string{"Set-Cookie", "flow=1; Path=/; Secure"}), nil
		case "login.account.rakuten.com/v2/login":
			return httpResp(200, `{}`), nil
		case "login.account.rakuten.com/util/gc":
			return httpResp(200, `{"token":"ctok","cdata":"{\"status\":200,\"body\":{\"result\":{\"cid\":\"c1\",\"ctype\":0}}}"}`), nil
		case "challenger.api.global.rakuten.com/v1.0/p":
			return httpResp(200, `{}`), nil
		case "login.account.rakuten.com/v2/login/start":
			return httpResp(200, `{"token":"flow1","type":"password"}`), nil
		case "login.account.rakuten.com/v2/login/complete":
			return httpResp(200, `{"redirect_uri":"https://login.account.rakuten.com/sso/callback"}`), nil
		case "login.account.rakuten.com/sso/callback":
			return httpResp(302, "",
				[2]string{"Location", "jp.co.rakuten.android://localhost/oauth-callback?code=authcode1&state=" + oauthState},
				[2]string{"Set-Cookie", "OSSO=osso1; Domain=.rakuten.com; Path=/; Secure"},
			), nil
		case "login.account.rakuten.com/sso/token":
			if !seenNonce {
				seenNonce = true
				return httpResp(400, `{"error":"use_dpop_nonce"}`, [2]string{"DPoP-Nonce", "n1"}), nil
			}
			rawBody, _ := io.ReadAll(r.Body)
			if strings.Contains(string(rawBody), "requested_token_type=urn") {
				return httpResp(200, `{"access_token":"ck-val","expires_in":3600}`), nil
			}
			return httpResp(200, `{"access_token":"at1","refresh_token":"rt1","expires_in":300,"id_token":"e30.eyJzdWIiOiJ1c2VyLTEifQ.sig"}`), nil
		case "login.account.rakuten.com/sso/revoke":
			return httpResp(200, `{}`), nil
		case "mobileapp-gateway.rakuten.co.jp/mobile-bff/memberpointinfo/get/v4/":
			return httpResp(200, `{"body":{"memberPointInfo":{"data":{"basicInfo":{"lastName":"Yamada","firstName":"Taro","email":"buyer@example.jp"},"pointInfo":{"totalPoint":4200,"normalPoint":3000,"timeLimitedPoint":1200}}}}}`), nil
		case "direct.step.rakuten.co.jp/rms/mall/cartAdd/":
			inCart = true
			return httpResp(200, `{"resultCode":"0"}`), nil
		case "sp.cart.step.rakuten.co.jp/cart/":
			if !strings.Contains(r.Header.Get("Cookie"), "Rz=ck-val") {
				return httpResp(401, ""), nil
			}
			return httpResp(200, `<script>window.__CHECKOUT_TOKEN__="csrf1";window.__INITIAL_STATE__=`+cartState()+`;</script>`), nil
		case "ui-api.cart.step.rakuten.co.jp/cart/submit":
			return httpResp(200, `{"navigatePath":"/checkout/"}`), nil
		case "sp.cart.step.rakuten.co.jp/checkout/":
			return httpResp(200, `<script>window.__CHECKOUT_TOKEN__="csrf2";window.__INITIAL_STATE__=`+step1State()+`;</script>`), nil
		case "ui-api.cart.step.rakuten.co.jp/coupon/select":
			couponActive = true
			return httpResp(200, step1State()), nil
		case "ui-api.cart.step.rakuten.co.jp/order/commit":
			if require3DS {
				return httpResp(200, `{"redirectUrl":"https://acs.example.jp/3ds"}`), nil
			}
			inCart = false
			return httpResp(200, `{"navigatePath":"/complete","orderInfoList":[{"orderNumber":"200001-20260401-001"}]}`), nil
		case "ui-api.cart.step.rakuten.co.jp/cart/shops/200001/items/line-1":
			inCart = false
			return httpResp(200, cartState()), nil
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
			return httpResp(404, ""), nil
		}
	})

	c, err := rakuten.New(rakuten.Options{
		HTTPClient:   &http.Client{Transport: rt},
		SessionStore: store,
	})
	if err != nil {
		t.Fatal(err)
	}
	return c, &require3DS
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func btoa(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func TestIntegration(t *testing.T) {
	ctx := context.Background()
	store := rakuten.NewFileStore(filepath.Join(t.TempDir(), "session.json"))
	c, require3DS := newStubClient(t, store)

	sr, err := c.Search(ctx, rakuten.SearchParams{Query: "Matcha"})
	if err != nil || len(sr.Items) != 2 {
		t.Fatalf("Search: %+v, %v", sr, err)
	}
	ref := rakuten.ItemRef{ShopID: 200001, ItemID: 100001}
	item, err := c.Item(ctx, ref)
	if err != nil || len(item.Variants) != 1 || item.Variants[0].ID != "tin-30g" {
		t.Fatalf("Item: %+v, %v", item, err)
	}
	revs, err := c.Reviews(ctx, ref, rakuten.ReviewParams{Sort: rakuten.ReviewSortHelpful})
	if err != nil || len(revs.Reviews) != 1 || revs.Summary.Average != 5 {
		t.Fatalf("Reviews: %+v, %v", revs, err)
	}
	offers, err := c.Offers(ctx, ref, rakuten.OfferParams{})
	if err != nil || len(offers.Offers) != 2 {
		t.Fatalf("Offers: %+v, %v", offers, err)
	}

	if _, err := c.WhoAmI(ctx); !errors.Is(err, rakuten.ErrLoginRequired) {
		t.Fatalf("unauthenticated WhoAmI = %v, want ErrLoginRequired", err)
	}
	if _, err := c.Login(ctx, "buyer@example.jp", "secret"); err != nil {
		t.Fatalf("Login: %v", err)
	}
	acct, err := c.WhoAmI(ctx)
	if err != nil || acct.Points == nil || acct.Points.Total != 4200 {
		t.Fatalf("WhoAmI: %+v, %v", acct, err)
	}

	cart, err := c.AddToCart(ctx, ref, 1)
	if err != nil || cart.TotalQuantity != 1 {
		t.Fatalf("AddToCart: %+v, %v", cart, err)
	}
	co, err := c.NewCheckout(ctx)
	if err != nil || len(co.Preview().Addresses) != 2 {
		t.Fatalf("NewCheckout: %v", err)
	}
	if err := co.ApplyCoupon(ctx, "SAVE300"); err != nil || co.Preview().TotalYen != 1680 {
		t.Fatalf("ApplyCoupon: %+v, %v", co.Preview(), err)
	}
	blob, err := co.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := c.ResumeCheckout(blob)
	if err != nil {
		t.Fatal(err)
	}
	order, err := resumed.Place(ctx)
	if err != nil || order.Status != rakuten.OrderPlaced || len(order.OrderNumbers) != 1 {
		t.Fatalf("Place: %+v, %v", order, err)
	}

	if _, err := c.AddToCart(ctx, ref, 1); err != nil {
		t.Fatal(err)
	}
	co2, err := c.NewCheckout(ctx)
	if err != nil {
		t.Fatal(err)
	}
	*require3DS = true
	pending, err := co2.Place(ctx)
	if err != nil || pending.Status != rakuten.OrderPendingVerification || pending.VerificationURL == "" {
		t.Fatalf("3DS Place: %+v, %v", pending, err)
	}
	if cart, err := c.RemoveFromCart(ctx, ref); err != nil || cart.TotalQuantity != 0 {
		t.Fatalf("RemoveFromCart: %+v, %v", cart, err)
	}
	if err := c.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if ok, _ := c.LoggedIn(ctx); ok {
		t.Fatal("still logged in after Logout")
	}
}

func TestLiveSmoke(t *testing.T) {
	if os.Getenv("RAKUTEN_LIVE") != "1" {
		t.Skip("set RAKUTEN_LIVE=1 to run live smoke tests")
	}
	ctx := context.Background()
	c, err := rakuten.New(rakuten.Options{})
	if err != nil {
		t.Fatal(err)
	}
	sr, err := c.Search(ctx, rakuten.SearchParams{Query: "抹茶", PageSize: 5})
	if err != nil || len(sr.Items) == 0 {
		t.Fatalf("live Search: %v", err)
	}
	if _, err := c.Item(ctx, sr.Items[0].Ref()); err != nil {
		t.Fatalf("live Item: %v", err)
	}
}
