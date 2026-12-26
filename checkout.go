package rakuten

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nsigel/rakuten/internal/auth"
	"github.com/nsigel/rakuten/internal/web"
)

var (
	cardBrands = [...]string{
		1: "Visa",
		2: "Mastercard",
		3: "JCB",
		4: "Diners Club",
		5: "American Express",
	}
	paymentMethodMeta = map[string][2]string{
		"1":  {"credit_card", "Credit Card"},
		"2":  {"cash_on_delivery", "Cash on Delivery"},
		"3":  {"pay_after_delivery", "Pay After Delivery"},
		"7":  {"invoice", "Invoice Payment"},
		"9":  {"bank_transfer", "Bank Transfer"},
		"10": {"bank_debit", "Rakuten Bank Direct Debit"},
		"11": {"e_money", "Rakuten Edy"},
		"12": {"apple_pay", "Apple Pay"},
		"13": {"convenience_store", "7-Eleven"},
		"14": {"convenience_store", "Lawson / Japan Post ATM"},
		"17": {"paypal", "PayPal"},
		"19": {"pay_easy", "Pay-easy"},
		"21": {"pay_after_delivery", "Pay After Delivery"},
	}
)

type jpPrefectureEntry struct{ en, ja string }

var jpPrefectures = [48]jpPrefectureEntry{
	1: {"Hokkaido", "北海道"}, 2: {"Aomori", "青森県"}, 3: {"Iwate", "岩手県"},
	4: {"Miyagi", "宮城県"}, 5: {"Akita", "秋田県"}, 6: {"Yamagata", "山形県"},
	7: {"Fukushima", "福島県"}, 8: {"Ibaraki", "茨城県"}, 9: {"Tochigi", "栃木県"},
	10: {"Gunma", "群馬県"}, 11: {"Saitama", "埼玉県"}, 12: {"Chiba", "千葉県"},
	13: {"Tokyo", "東京都"}, 14: {"Kanagawa", "神奈川県"}, 15: {"Niigata", "新潟県"},
	16: {"Toyama", "富山県"}, 17: {"Ishikawa", "石川県"}, 18: {"Fukui", "福井県"},
	19: {"Yamanashi", "山梨県"}, 20: {"Nagano", "長野県"}, 21: {"Gifu", "岐阜県"},
	22: {"Shizuoka", "静岡県"}, 23: {"Aichi", "愛知県"}, 24: {"Mie", "三重県"},
	25: {"Shiga", "滋賀県"}, 26: {"Kyoto", "京都府"}, 27: {"Osaka", "大阪府"},
	28: {"Hyogo", "兵庫県"}, 29: {"Nara", "奈良県"}, 30: {"Wakayama", "和歌山県"},
	31: {"Tottori", "鳥取県"}, 32: {"Shimane", "島根県"}, 33: {"Okayama", "岡山県"},
	34: {"Hiroshima", "広島県"}, 35: {"Yamaguchi", "山口県"}, 36: {"Tokushima", "徳島県"},
	37: {"Kagawa", "香川県"}, 38: {"Ehime", "愛媛県"}, 39: {"Kochi", "高知県"},
	40: {"Fukuoka", "福岡県"}, 41: {"Saga", "佐賀県"}, 42: {"Nagasaki", "長崎県"},
	43: {"Kumamoto", "熊本県"}, 44: {"Oita", "大分県"}, 45: {"Miyazaki", "宮崎県"},
	46: {"Kagoshima", "鹿児島県"}, 47: {"Okinawa", "沖縄県"},
}

// Prefecture holds a Japanese prefecture's JIS code and English/Japanese names.
type Prefecture struct {
	Code int    `json:"code,omitempty"`
	Name string `json:"name"`
	JA   string `json:"ja,omitempty"`
}

func lookupPrefecture(raw string) Prefecture {
	id := strings.TrimSpace(raw)
	if n, err := strconv.Atoi(id); err == nil && n >= 1 && n < len(jpPrefectures) {
		e := jpPrefectures[n]
		return Prefecture{Code: n, Name: e.en, JA: e.ja}
	}
	return Prefecture{Name: id}
}

// CheckoutPreview describes the current checkout totals, items, addresses,
// payment options, shipping options, and coupons.
type CheckoutPreview struct {
	CheckoutID        string         `json:"checkoutId"`
	Shops             []ShopCheckout `json:"shops"`
	Items             []CartItem     `json:"items"`
	SubtotalYen       int64          `json:"subtotalYen"`
	ShippingYen       int64          `json:"shippingYen"`
	TaxYen            int64          `json:"taxYen"`
	CouponDiscountYen int64          `json:"couponDiscountYen"`
	PointDiscountYen  int64          `json:"pointDiscountYen"`
	TotalYen          int64          `json:"totalYen"`
	PointsEarned      int64          `json:"pointsEarned,omitempty"`
	PointsUsage       *PointsUsage   `json:"pointsUsage,omitempty"`
	Addresses         []Address      `json:"addresses,omitempty"`
	SelectedAddress   *Address       `json:"selectedAddress,omitempty"`
	Warnings          []string       `json:"warnings,omitempty"`
	RequiredDecisions []string       `json:"requiredDecisions,omitempty"`
}

// ShopCheckout holds per-shop options and subtotals within a checkout.
type ShopCheckout struct {
	ShopID           int64            `json:"shopId"`
	ShopName         string           `json:"shopName,omitempty"`
	SubtotalYen      int64            `json:"subtotalYen"`
	ShippingYen      int64            `json:"shippingYen"`
	TaxYen           int64            `json:"taxYen,omitempty"`
	CouponDiscount   int64            `json:"couponDiscount,omitempty"`
	PointDiscount    int64            `json:"pointDiscount,omitempty"`
	TotalYen         int64            `json:"totalYen"`
	PointsEarned     int64            `json:"pointsEarned,omitempty"`
	ShippingOptions  []ShippingOption `json:"shippingOptions,omitempty"`
	SelectedShipping *ShippingOption  `json:"selectedShipping,omitempty"`
	PaymentOptions   []PaymentOption  `json:"paymentOptions,omitempty"`
	SelectedPayment  *PaymentOption   `json:"selectedPayment,omitempty"`
	Coupons          []Coupon         `json:"coupons,omitempty"`
}

// Address is a saved shipping address.
type Address struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	LastName   string     `json:"lastName,omitempty"`
	FirstName  string     `json:"firstName,omitempty"`
	PostalCode string     `json:"postalCode"`
	Prefecture Prefecture `json:"prefecture"`
	City       string     `json:"city"`
	Street     string     `json:"street"`
	Building   string     `json:"building,omitempty"`
	Country    string     `json:"country"`
	Phone      string     `json:"phone,omitempty"`
	IsDefault  bool       `json:"isDefault"`
	Selected   bool       `json:"selected"`
}

// PaymentOption is a selectable payment option. Pass ID directly to Checkout.SetPayment.
type PaymentOption struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Label    string `json:"label"`
	Last4    string `json:"last4,omitempty"`
	ExpMonth int    `json:"expMonth,omitempty"`
	ExpYear  int    `json:"expYear,omitempty"`
	Expired  bool   `json:"expired,omitempty"`
	Selected bool   `json:"selected"`
}

// ShippingOption is a selectable shipping method. Pass ID directly to Checkout.SetShipping.
type ShippingOption struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	FeeYen   int64  `json:"feeYen"`
	Selected bool   `json:"selected"`
}

// Coupon is a shop coupon available during checkout.
type Coupon struct {
	ShopID      int64    `json:"shopId"`
	Code        string   `json:"code"`
	Name        string   `json:"name,omitempty"`
	DiscountYen int64    `json:"discountYen"`
	Selected    bool     `json:"selected"`
	Usable      bool     `json:"usable"`
	Alerts      []string `json:"alerts,omitempty"`
}

// PointsUsage summarizes Rakuten Points available during checkout.
type PointsUsage struct {
	Available int64 `json:"available,omitempty"`
	Holding   int64 `json:"holding,omitempty"`
	Remaining int64 `json:"remaining,omitempty"`
}

// OrderStatus describes the outcome of Checkout.Place.
type OrderStatus string

const (
	OrderPlaced              OrderStatus = "placed"
	OrderPendingVerification OrderStatus = "pending_verification"
)

// Order is returned by Checkout.Place. When Status is OrderPendingVerification,
// open VerificationURL to finish card verification; call Checkout.MarshalBinary
// if you need to save the updated checkout state across processes.
type Order struct {
	Status          OrderStatus      `json:"status"`
	OrderNumbers    []string         `json:"orderNumbers,omitempty"`
	VerificationURL string           `json:"verificationUrl,omitempty"`
	PlacedAt        time.Time        `json:"placedAt,omitempty"`
	Preview         *CheckoutPreview `json:"preview,omitempty"`
}

// Checkout represents an in-progress checkout session. It is not safe for
// concurrent use.
type Checkout struct {
	client       *Client
	ws           *web.Session
	sess         *auth.Session
	checkoutID   string
	accountID    string
	sessionID    string
	cartHash     string
	cart         *Cart
	shopIDs      []int64
	shopNames    map[int64]string
	step1        *web.Step1StatePayload
	savedPreview *CheckoutPreview
	createdAt    time.Time
	placeMu      sync.Mutex
}

type checkoutBlob struct {
	CheckoutID  string             `json:"checkoutId"`
	AccountID   string             `json:"accountId,omitempty"`
	SessionID   string             `json:"sessionId,omitempty"`
	CartHash    string             `json:"cartHash"`
	ShopIDs     []int64            `json:"shopIds,omitempty"`
	CSRFToken   string             `json:"csrfToken,omitempty"`
	TabID       string             `json:"tabId,omitempty"`
	LastPageURL string             `json:"lastPageUrl,omitempty"`
	Cookies     []web.StoredCookie `json:"cookies,omitempty"`
	Preview     *CheckoutPreview   `json:"preview,omitempty"`
	CreatedAt   time.Time          `json:"createdAt"`
}

// NewCheckout starts a checkout preview for the current cart. Pass specific
// shopIDs to check out only those shops, or omit to include all active shops.
func (c *Client) NewCheckout(ctx context.Context, shopIDs ...int64) (*Checkout, error) {
	ws, cartState, authSess, err := c.bootstrapCartSession(ctx)
	if err != nil {
		return nil, err
	}

	lines := orderedCartLines(cartState, false)
	allShopStrs := activeShopIDs(lines)
	if len(lines) == 0 || len(allShopStrs) == 0 {
		return nil, errf(ErrCartEmpty, "cart is empty")
	}

	var selectedShopIDs []int64
	var selectedShopStrs []string
	if len(shopIDs) > 0 {
		for _, sid := range shopIDs {
			s := strconv.FormatInt(sid, 10)
			if !slices.Contains(allShopStrs, s) {
				return nil, errf(ErrNotFound, "shop %d has no items in cart", sid)
			}
			if !slices.Contains(selectedShopIDs, sid) {
				selectedShopIDs = append(selectedShopIDs, sid)
				selectedShopStrs = append(selectedShopStrs, s)
			}
		}
	} else {
		for _, s := range allShopStrs {
			if id, ok := parsePositiveInt64(s); ok {
				selectedShopIDs = append(selectedShopIDs, id)
				selectedShopStrs = append(selectedShopStrs, s)
			}
		}
	}
	if len(selectedShopStrs) == 0 {
		return nil, errf(ErrCartEmpty, "cart is empty")
	}

	orderMode := "single"
	if len(selectedShopStrs) > 1 {
		orderMode = "multiple"
	}

	reqBody := web.CartSubmitRequest{
		SelectedShops:  selectedShopStrs,
		ShopName:       strings.TrimSpace(cartState.Shops[selectedShopStrs[0]].ShopName),
		OrderMode:      orderMode,
		CanUseApplePay: false,
		ClientWidth:    web.CheckoutClientWidth,
		ClientHeight:   web.CheckoutClientHeight,
	}

	var submitResp web.Step1MutationResponse
	if err := ws.DoAPI(ctx, http.MethodPost, "/cart/submit", reqBody, true, &submitResp); err != nil {
		return nil, wrapErr(err)
	}
	if strings.TrimSpace(submitResp.RedirectURL) == "" && strings.TrimSpace(submitResp.NavigatePath) == "" && !submitResp.HasInlineState() {
		return nil, errf(nil, "checkout could not be started")
	}

	cart := filterCartByShops(mapCartState(cartState), selectedShopIDs)
	cartHash := cart.hash()
	shopNames := make(map[int64]string, len(selectedShopIDs))
	for i, sid := range selectedShopIDs {
		shopNames[sid] = strings.TrimSpace(cartState.Shops[selectedShopStrs[i]].ShopName)
	}

	var accountID, sessionID string
	if authSess != nil {
		accountID = strings.TrimSpace(authSess.IDTokenSub)
		sessionID = strings.TrimSpace(authSess.SessionID)
	}

	co := &Checkout{
		client:     c,
		ws:         ws,
		sess:       authSess,
		checkoutID: generateCheckoutID(cartHash),
		accountID:  accountID,
		sessionID:  sessionID,
		cartHash:   cartHash,
		cart:       cart,
		shopIDs:    selectedShopIDs,
		shopNames:  shopNames,
		step1:      &web.Step1StatePayload{},
		createdAt:  time.Now().UTC(),
	}

	if _, err := co.applyMutationResponse(ctx, &submitResp); err != nil {
		return nil, err
	}
	if co.step1.CheckoutUser != nil && !co.step1.CheckoutUser.IsLoggedIn {
		return nil, errf(ErrLoginRequired, "session expired")
	}
	if co.sess != nil {
		c.persistProfileBestEffort(ctx, co.sess.SessionID, co.step1.OrdererContactInfo)
	}
	return co, nil
}

// ResumeCheckout reconstructs a Checkout from bytes produced by MarshalBinary
// so Place can be called in a later process.
func (c *Client) ResumeCheckout(data []byte) (*Checkout, error) {
	var blob checkoutBlob
	if err := json.Unmarshal(data, &blob); err != nil {
		return nil, errf(ErrInvalidInput, "invalid checkout data")
	}
	if strings.TrimSpace(blob.CheckoutID) == "" {
		return nil, errf(ErrInvalidInput, "missing checkout ID")
	}
	ws := web.NewSession(c.httpClient, blob.TabID, nil)
	ws.CSRFToken = blob.CSRFToken
	ws.LastPageURL = blob.LastPageURL
	now := time.Now()
	for _, ck := range blob.Cookies {
		if !web.IsStoredCookieExpired(ck.Expires, now) {
			ws.Jar.AddStored(ck)
		}
	}
	return &Checkout{
		client:       c,
		ws:           ws,
		checkoutID:   strings.TrimSpace(blob.CheckoutID),
		accountID:    strings.TrimSpace(blob.AccountID),
		sessionID:    strings.TrimSpace(blob.SessionID),
		cartHash:     strings.TrimSpace(blob.CartHash),
		shopIDs:      slices.Clone(blob.ShopIDs),
		savedPreview: blob.Preview,
		createdAt:    blob.CreatedAt,
	}, nil
}

// MarshalBinary encodes checkout state into opaque bytes for ResumeCheckout.
func (co *Checkout) MarshalBinary() ([]byte, error) {
	return json.Marshal(checkoutBlob{
		CheckoutID:  co.checkoutID,
		AccountID:   co.accountID,
		SessionID:   co.sessionID,
		CartHash:    co.cartHash,
		ShopIDs:     slices.Clone(co.shopIDs),
		CSRFToken:   co.ws.CSRFToken,
		TabID:       co.ws.TabID,
		LastPageURL: co.ws.LastPageURL,
		Cookies:     co.ws.Jar.Export(),
		Preview:     co.Preview(),
		CreatedAt:   co.createdAt,
	})
}

// Preview returns the current checkout summary and selectable options.
func (co *Checkout) Preview() *CheckoutPreview {
	if co.step1 == nil {
		return co.savedPreview
	}
	return buildCheckoutPreview(co)
}

// SetAddress selects a saved shipping address by ID from Preview().Addresses.
func (co *Checkout) SetAddress(ctx context.Context, addressID string) error {
	addressID = strings.TrimSpace(addressID)
	if addressID == "" {
		return errf(ErrInvalidInput, "address ID is required")
	}
	if co.step1 == nil {
		return errf(ErrInvalidInput, "start a new checkout to change options")
	}
	if co.step1.ShippingInfo != nil && len(co.step1.ShippingInfo.ShippingAddresses) > 0 {
		if _, exists := co.step1.ShippingInfo.ShippingAddresses[addressID]; !exists {
			return errf(ErrNotFound, "address %q not found", addressID)
		}
	}

	reqBody := web.ShippingAddressSubmitRequest{
		SelectedShippingAddresses: map[string]web.ShippingAddressSelection{addressID: {Selected: true, Quantity: 1}},
	}
	resp, navState, err := co.submitMutation(ctx, http.MethodPut, "/shipping-address/submit", reqBody)
	if err != nil {
		return err
	}

	hadUpdate := (resp.ShippingInfo != nil && len(resp.ShippingInfo.ShippingAddresses) > 0) ||
		(navState != nil && navState.ShippingInfo != nil && len(navState.ShippingInfo.ShippingAddresses) > 0)
	if !hadUpdate && co.step1.ShippingInfo != nil {
		for id, addr := range co.step1.ShippingInfo.ShippingAddresses {
			addr.Selected = (id == addressID)
			co.step1.ShippingInfo.ShippingAddresses[id] = addr
		}
	}
	return nil
}

// SetShipping selects a shipping option by its ID from Preview().Shops[i].ShippingOptions.
func (co *Checkout) SetShipping(ctx context.Context, optionID string) error {
	if co.step1 == nil {
		return errf(ErrInvalidInput, "start a new checkout to change options")
	}
	shopID, methodID, carrierID, err := parseShippingOptionID(strings.TrimSpace(optionID), co.shopIDs)
	if err != nil {
		return err
	}

	shopStr := strconv.FormatInt(shopID, 10)
	sm := co.step1.ShopShippingMethods[shopStr]
	if len(sm.ShippingMethodDetails) > 0 {
		found := false
		for _, d := range sm.ShippingMethodDetails {
			if int(d.MethodID) == methodID && (carrierID == 0 || int(d.CarrierID) == carrierID) {
				methodID, carrierID = int(d.MethodID), int(d.CarrierID)
				found = true
				break
			}
		}
		if !found {
			return errf(ErrNotFound, "shipping option %q not found", optionID)
		}
	}

	reqBody := web.ShippingMethodSubmitRequest{
		SelectedShippingMethods: map[string]web.ShippingMethodSelection{
			shopStr: {MethodID: methodID, CarrierID: carrierID},
		},
	}
	resp, navState, err := co.submitMutation(ctx, http.MethodPost, "/shipping-method/submit", reqBody)
	if err != nil {
		return err
	}

	hasSel := func(st *web.Step1StatePayload) bool {
		return st != nil && st.ShopShippingMethods[shopStr].SelectedShippingMethod != nil
	}
	if !hasSel(&resp.Step1StatePayload) && !hasSel(navState) {
		if co.step1.ShopShippingMethods == nil {
			co.step1.ShopShippingMethods = make(map[string]web.Step1ShopShipping)
		}
		cur := co.step1.ShopShippingMethods[shopStr]
		cur.SelectedShippingMethod = &web.Step1SelectedShipping{
			MethodID:  web.FlexInt(methodID),
			CarrierID: web.FlexInt(carrierID),
		}
		co.step1.ShopShippingMethods[shopStr] = cur
	}
	return nil
}

func parseShippingOptionID(raw string, shopIDs []int64) (shopID int64, methodID, carrierID int, err error) {
	parts := strings.Split(raw, ":")
	if len(parts) != 3 {
		return 0, 0, 0, errf(ErrInvalidInput, "invalid shipping option ID %q", raw)
	}
	sid, ok := parsePositiveInt64(strings.TrimSpace(parts[0]))
	if !ok {
		return 0, 0, 0, errf(ErrInvalidInput, "invalid shipping option ID %q", raw)
	}
	if len(shopIDs) > 0 && !slices.Contains(shopIDs, sid) {
		return 0, 0, 0, errf(ErrNotFound, "shipping option %q not in checkout", raw)
	}
	m, mErr := strconv.Atoi(strings.TrimSpace(parts[1]))
	c, cErr := strconv.Atoi(strings.TrimSpace(parts[2]))
	if mErr != nil || cErr != nil || m <= 0 || c < 0 {
		return 0, 0, 0, errf(ErrInvalidInput, "invalid shipping option ID %q", raw)
	}
	return sid, m, c, nil
}

// SetPayment selects a payment option across the checkout's shops using an ID
// returned in Preview().Shops[i].PaymentOptions.
func (co *Checkout) SetPayment(ctx context.Context, optionID string) error {
	if co.step1 == nil {
		return errf(ErrInvalidInput, "start a new checkout to change options")
	}
	optionID = strings.TrimSpace(optionID)
	if optionID == "" {
		return errf(ErrInvalidInput, "payment option ID is required")
	}

	selected := make(map[string]web.PaymentMethodSelection, len(co.shopIDs))
	for _, sid := range co.shopIDs {
		shopStr := strconv.FormatInt(sid, 10)
		wireSel, err := resolvePaymentOptionID(co.step1.PaymentInfo, shopStr, optionID)
		if err != nil {
			return err
		}
		selected[shopStr] = wireSel
	}

	resp, navState, err := co.submitMutation(ctx, http.MethodPut, "/payment/submit", web.PaymentSubmitRequest{
		SelectedPaymentMethods: selected,
	})
	if err != nil {
		return err
	}

	hasSel := func(st *web.Step1StatePayload) bool {
		if st == nil || st.PaymentInfo == nil || len(co.shopIDs) == 0 {
			return false
		}
		for _, sid := range co.shopIDs {
			if st.PaymentInfo.ShopPayments[strconv.FormatInt(sid, 10)].SelectedPaymentMethod == nil {
				return false
			}
		}
		return true
	}
	if !hasSel(&resp.Step1StatePayload) && !hasSel(navState) {
		if co.step1.PaymentInfo == nil {
			co.step1.PaymentInfo = &web.Step1PaymentInfo{}
		}
		if co.step1.PaymentInfo.ShopPayments == nil {
			co.step1.PaymentInfo.ShopPayments = make(map[string]web.Step1ShopPayment, len(selected))
		}
		for shopStr, sel := range selected {
			sp := co.step1.PaymentInfo.ShopPayments[shopStr]
			sp.SelectedPaymentMethod = &web.Step1SelectedPayment{
				PaymentID:     web.FlexString(sel.PaymentID),
				CreditCardID:  web.FlexString(sel.CreditCardID),
				InstallmentID: web.FlexString(sel.InstallmentID),
			}
			co.step1.PaymentInfo.ShopPayments[shopStr] = sp
		}
	}
	return nil
}

func resolvePaymentOptionID(info *web.Step1PaymentInfo, shopStr, optionID string) (web.PaymentMethodSelection, error) {
	var cards map[string]web.Step1CreditCard
	var payments map[string]web.Step1PaymentDef
	if info != nil {
		if info.UserCreditCards != nil {
			cards = info.UserCreditCards.CreditCards
		}
		payments = info.ShopPayments[shopStr].Payments
	}

	if cardID, ok := strings.CutPrefix(optionID, "card:"); ok {
		cardID = strings.TrimSpace(cardID)
		if cardID == "" {
			return web.PaymentMethodSelection{}, errf(ErrInvalidInput, "invalid payment option ID %q", optionID)
		}
		if len(cards) > 0 {
			card, exists := cards[cardID]
			if !exists {
				return web.PaymentMethodSelection{}, errf(ErrNotFound, "payment option %q not found", optionID)
			}
			if card.Expired {
				return web.PaymentMethodSelection{}, errf(ErrInvalidInput, "credit card is expired")
			}
		}
		if len(payments) > 0 {
			if _, ok := payments[web.PaymentMethodIDCreditCard]; !ok {
				return web.PaymentMethodSelection{}, errf(ErrNotFound, "credit card payment not supported for shop")
			}
		}
		return web.PaymentMethodSelection{
			PaymentID:     web.PaymentMethodIDCreditCard,
			CreditCardID:  cardID,
			InstallmentID: "1",
		}, nil
	}

	if payID, ok := strings.CutPrefix(optionID, "method:"); ok {
		payID = strings.TrimSpace(payID)
		if payID == "" {
			return web.PaymentMethodSelection{}, errf(ErrInvalidInput, "invalid payment option ID %q", optionID)
		}
		if len(payments) > 0 {
			if _, exists := payments[payID]; !exists {
				return web.PaymentMethodSelection{}, errf(ErrNotFound, "payment option %q not found", optionID)
			}
		}
		return web.PaymentMethodSelection{PaymentID: payID}, nil
	}

	return web.PaymentMethodSelection{}, errf(ErrInvalidInput, "invalid payment option ID %q", optionID)
}

// ApplyCoupon applies a coupon code from Preview().Shops[i].Coupons.
func (co *Checkout) ApplyCoupon(ctx context.Context, code string) error {
	return co.setCoupon(ctx, code, true)
}

// RemoveCoupon removes a previously applied coupon code.
func (co *Checkout) RemoveCoupon(ctx context.Context, code string) error {
	return co.setCoupon(ctx, code, false)
}

func (co *Checkout) setCoupon(ctx context.Context, code string, selected bool) error {
	if co.step1 == nil {
		return errf(ErrInvalidInput, "start a new checkout to change options")
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return errf(ErrInvalidInput, "coupon code is required")
	}

	var shopStr string
	if len(co.shopIDs) > 0 {
		shopStr = strconv.FormatInt(co.shopIDs[0], 10)
	}
	if len(co.step1.ShopCoupons) > 0 {
	search:
		for _, sid := range co.shopIDs {
			s := strconv.FormatInt(sid, 10)
			for _, c := range co.step1.ShopCoupons[s] {
				if strings.TrimSpace(c.CouponCode) == code {
					shopStr = s
					break search
				}
			}
		}
	}

	_, _, err := co.submitMutation(ctx, http.MethodPost, "/coupon/select", web.CouponSelectRequest{
		CouponCode: code,
		ShopID:     shopStr,
		Selected:   selected,
	})
	return err
}

// Place verifies that the cart has not changed and places the order.
func (co *Checkout) Place(ctx context.Context) (*Order, error) {
	co.placeMu.Lock()
	defer co.placeMu.Unlock()

	cart, freshAuth, err := co.client.viewCartWithAuth(ctx)
	if err != nil {
		return nil, err
	}

	savedAcct, curAcct := strings.TrimSpace(co.accountID), strings.TrimSpace(freshAuth.IDTokenSub)
	if (savedAcct != "" || curAcct != "") && savedAcct != curAcct {
		return nil, errf(ErrLoginRequired, "checkout belongs to a different account")
	}
	savedSess, curSess := strings.TrimSpace(co.sessionID), strings.TrimSpace(freshAuth.SessionID)
	if (savedSess != "" || curSess != "") && savedSess != curSess {
		return nil, errf(ErrLoginRequired, "checkout belongs to a previous sign-in")
	}

	scopedCart := filterCartByShops(cart, co.shopIDs)
	if scopedCart == nil || len(scopedCart.ActiveItems()) == 0 {
		return nil, errf(ErrCartEmpty, "cart is empty")
	}
	if co.cartHash != "" && scopedCart.hash() != co.cartHash {
		return nil, errf(ErrCartChanged, "cart changed since checkout preview")
	}

	co.ws.Jar.ReconcileAuthCookies(freshAuth.AuthCookieEntries())

	var commitResp web.OrderCommitResponse
	if err := co.ws.DoAPI(ctx, http.MethodPost, "/order/commit", web.OrderCommitRequest{
		RegisterNewCreditCard: false,
	}, false, &commitResp); err != nil {
		return nil, wrapErr(err)
	}

	redirectURL := strings.TrimSpace(commitResp.RedirectURL)
	navPath := strings.TrimSpace(commitResp.NavigatePath)

	cartOrigin, _ := url.Parse(web.CartBaseURL)
	var (
		parsedRedirect  *url.URL
		isCompleteRedir bool
	)
	if redirectURL != "" {
		parsedRedirect, _ = cartOrigin.Parse(redirectURL)
		isCompleteRedir = parsedRedirect != nil && web.IsCompletePath(parsedRedirect.Path) &&
			(parsedRedirect.Host == "" || web.IsAllowedCheckoutURL(parsedRedirect))
	}

	if redirectURL != "" && !isCompleteRedir {
		if parsedRedirect != nil && web.IsAuthRedirect(parsedRedirect) {
			return nil, &StepUpError{URL: redirectURL}
		}
		if web.IsCheckoutErrorRedirect(parsedRedirect) {
			return nil, errf(nil, "checkout error (%s)", redirectURL)
		}
		return &Order{
			Status:          OrderPendingVerification,
			VerificationURL: redirectURL,
			Preview:         co.Preview(),
		}, nil
	}

	orderNumbers := make([]string, 0, len(commitResp.OrderInfoList))
	for _, oi := range commitResp.OrderInfoList {
		if num := strings.TrimSpace(oi.OrderNumber); num != "" {
			orderNumbers = append(orderNumbers, num)
		}
	}
	if len(orderNumbers) == 0 && !web.IsCompletePath(navPath) && !isCompleteRedir {
		return nil, errf(nil, "order confirmation missing")
	}

	return &Order{
		Status:       OrderPlaced,
		OrderNumbers: orderNumbers,
		PlacedAt:     time.Now().UTC(),
		Preview:      co.Preview(),
	}, nil
}

// --- Internal helpers ---

func (co *Checkout) submitMutation(ctx context.Context, method, path string, reqBody any) (*web.Step1MutationResponse, *web.Step1StatePayload, error) {
	var resp web.Step1MutationResponse
	if err := co.ws.DoAPI(ctx, method, path, reqBody, false, &resp); err != nil {
		return nil, nil, wrapErr(err)
	}
	navState, err := co.applyMutationResponse(ctx, &resp)
	if err != nil {
		return nil, nil, err
	}
	return &resp, navState, nil
}

func (co *Checkout) applyMutationResponse(ctx context.Context, resp *web.Step1MutationResponse) (*web.Step1StatePayload, error) {
	if resp == nil {
		return nil, nil
	}
	web.MergeStep1State(co.step1, &resp.Step1StatePayload)

	target := cmp.Or(strings.TrimSpace(resp.RedirectURL), strings.TrimSpace(resp.NavigatePath))
	if target == "" {
		return nil, nil
	}
	nextURL, err := co.resolveNavigationURL(ctx, target)
	if err != nil {
		return nil, err
	}

	var navState web.Step1StatePayload
	if err := co.ws.LoadPageState(ctx, nextURL, &navState); err != nil {
		return nil, wrapErr(err)
	}
	if navState.CheckoutUser != nil && !navState.CheckoutUser.IsLoggedIn {
		return nil, errf(ErrLoginRequired, "session expired")
	}
	web.MergeStep1State(co.step1, &navState)
	return &navState, nil
}

func (co *Checkout) resolveNavigationURL(ctx context.Context, rawTarget string) (string, error) {
	cartOrigin, _ := url.Parse(web.CartBaseURL)
	targetURL, err := cartOrigin.Parse(strings.TrimSpace(rawTarget))
	if err != nil || !strings.EqualFold(targetURL.Scheme, "https") || targetURL.Host == "" {
		return "", errf(nil, "invalid checkout redirect")
	}
	if web.IsAuthRedirect(targetURL) {
		if co.ws.SilentSSO != nil {
			cb, ssoErr := co.ws.SilentSSO(ctx, targetURL, co.ws.Jar)
			if ssoErr == nil {
				return cb, nil
			}
			if !errors.Is(ssoErr, web.ErrSilentSSOInteractive) {
				return "", wrapErr(ssoErr)
			}
		}
		return "", &StepUpError{URL: targetURL.String()}
	}
	if !web.IsAllowedCheckoutURL(targetURL) {
		return "", errf(nil, "unexpected checkout redirect host")
	}
	return targetURL.String(), nil
}

func (c *Client) persistProfileBestEffort(ctx context.Context, expectedSessionID string, info *web.Step1OrdererContactInfo) {
	if info == nil {
		return
	}
	email := strings.TrimSpace(info.EmailAddress)
	var name string
	if info.BillingAddress != nil {
		name = joinNonEmpty(" ", info.BillingAddress.LastName, info.BillingAddress.FirstName)
	}
	if email == "" && name == "" {
		return
	}
	c.auth.UpdateIfSessionMatches(ctx, expectedSessionID, func(latest *auth.Session) bool {
		changed := false
		if latest.Email == "" && email != "" {
			latest.Email = email
			changed = true
		}
		if latest.AccountName == "" && name != "" {
			latest.AccountName = name
			changed = true
		}
		return changed
	})
}

func filterCartByShops(cart *Cart, shopIDs []int64) *Cart {
	if cart == nil || len(shopIDs) == 0 {
		return cart
	}
	out := &Cart{Shops: make([]CartShop, 0, len(shopIDs))}
	for _, sh := range cart.Shops {
		if slices.Contains(shopIDs, sh.ShopID) {
			out.Shops = append(out.Shops, sh)
			out.SubtotalYen += sh.SubtotalYen
			for _, it := range sh.Items {
				out.TotalQuantity += it.Quantity
			}
		}
	}
	return out
}

func generateCheckoutID(cartHash string) string {
	var salt [16]byte
	_, _ = rand.Read(salt[:])
	h := sha256.New()
	_, _ = h.Write([]byte(cartHash))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(salt[:])
	return "rk_" + hex.EncodeToString(h.Sum(nil)[:12])
}

func joinNonEmpty(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}

func mapStep1Addresses(info *web.Step1ShippingInfo) []Address {
	if info == nil || len(info.ShippingAddresses) == 0 {
		return nil
	}
	order := web.OrderedMapKeys(info.ShippingAddresses, info.ShippingAddressesDisplayOrder, nil)
	out := make([]Address, len(order))
	for i, id := range order {
		a := info.ShippingAddresses[id]
		out[i] = Address{
			ID:         id,
			Name:       joinNonEmpty(" ", a.LastName, a.FirstName),
			LastName:   strings.TrimSpace(a.LastName),
			FirstName:  strings.TrimSpace(a.FirstName),
			PostalCode: strings.TrimSpace(a.PostalCode),
			Prefecture: lookupPrefecture(string(a.PrefectureID)),
			City:       strings.TrimSpace(a.City),
			Street:     strings.TrimSpace(a.Street),
			Building:   strings.TrimSpace(a.Building),
			Country:    cmp.Or(strings.TrimSpace(a.CountryCode), "JP"),
			Phone:      joinNonEmpty("-", a.TelFirst, a.TelSecond, a.TelLast),
			IsDefault:  a.DefaultAddress,
			Selected:   a.Selected,
		}
	}
	return out
}

func selectStep1Address(addrs []Address) *Address {
	if len(addrs) == 0 {
		return nil
	}
	for i := range addrs {
		if addrs[i].Selected {
			cp := addrs[i]
			return &cp
		}
	}
	for i := range addrs {
		if addrs[i].IsDefault {
			cp := addrs[i]
			return &cp
		}
	}
	cp := addrs[0]
	return &cp
}

func mapShopPayments(info *web.Step1PaymentInfo, shopStr string) ([]PaymentOption, *PaymentOption) {
	if info == nil {
		return nil, nil
	}
	sp, hasSP := info.ShopPayments[shopStr]
	var selectedPayID, selectedCardID string
	if hasSP && sp.SelectedPaymentMethod != nil {
		selectedPayID = strings.TrimSpace(string(sp.SelectedPaymentMethod.PaymentID))
		selectedCardID = strings.TrimSpace(string(sp.SelectedPaymentMethod.CreditCardID))
	}

	var opts []PaymentOption
	var selected *PaymentOption

	if info.UserCreditCards != nil && len(info.UserCreditCards.CreditCards) > 0 {
		for _, cardID := range web.OrderedMapKeys(info.UserCreditCards.CreditCards, info.UserCreditCards.CreditCardsDisplayOrder, nil) {
			card := info.UserCreditCards.CreditCards[cardID]
			isSel := selectedPayID == web.PaymentMethodIDCreditCard && selectedCardID == cardID
			po := mapCreditCardOption(cardID, card, isSel)
			opts = append(opts, po)
			if isSel {
				cp := po
				selected = &cp
			}
		}
	}

	if hasSP && len(sp.Payments) > 0 {
		displayOrder := sp.PaymentDisplayOrder
		if len(displayOrder) == 0 {
			for _, cat := range sp.PaymentCategories {
				displayOrder = append(displayOrder, cat.PaymentIDs...)
			}
		}
		for _, payID := range web.OrderedMapKeys(sp.Payments, displayOrder, web.CmpNumericKey) {
			if payID == web.PaymentMethodIDCreditCard {
				continue
			}
			isSel := selectedPayID == payID
			po := mapShopPaymentOption(payID, sp.Payments[payID], isSel)
			opts = append(opts, po)
			if isSel {
				cp := po
				selected = &cp
			}
		}
	}

	if selected == nil && selectedPayID != "" {
		if selectedPayID == web.PaymentMethodIDCreditCard {
			id := "method:" + web.PaymentMethodIDCreditCard
			if selectedCardID != "" {
				id = "card:" + selectedCardID
			}
			selected = &PaymentOption{ID: id, Type: "credit_card", Label: "Credit Card", Selected: true}
		} else {
			po := mapShopPaymentOption(selectedPayID, sp.Payments[selectedPayID], true)
			selected = &po
		}
	}
	return opts, selected
}

func mapCreditCardOption(cardID string, card web.Step1CreditCard, selected bool) PaymentOption {
	brand := creditCardBrand(int(card.BrandID), card.BrandName)
	last4 := strings.TrimSpace(string(card.Last4Digit))
	label := brand
	if last4 != "" {
		label = fmt.Sprintf("%s ending in %s", brand, last4)
	}
	if card.Expired {
		label += " (expired)"
	}
	expMonth, expYear := parseCardExpiry(card.Expiry)
	return PaymentOption{
		ID:       "card:" + cardID,
		Type:     "credit_card",
		Label:    label,
		Last4:    last4,
		ExpMonth: expMonth,
		ExpYear:  expYear,
		Expired:  card.Expired,
		Selected: selected,
	}
}

func mapShopPaymentOption(payID string, def web.Step1PaymentDef, selected bool) PaymentOption {
	pmType, fallbackLabel := "other", "Payment Method "+payID
	if meta, ok := paymentMethodMeta[payID]; ok {
		pmType, fallbackLabel = meta[0], meta[1]
	}
	return PaymentOption{
		ID:       "method:" + payID,
		Type:     pmType,
		Label:    cmp.Or(strings.TrimSpace(def.PaymentName), fallbackLabel),
		Selected: selected,
	}
}

func creditCardBrand(brandID int, brandName string) string {
	if s := strings.TrimSpace(brandName); s != "" {
		return s
	}
	if brandID >= 1 && brandID < len(cardBrands) {
		return cardBrands[brandID]
	}
	return "Card"
}

func parseCardExpiry(raw string) (month, year int) {
	s := strings.TrimSpace(raw)
	var p1, p2 string
	switch {
	case strings.Contains(s, "/"):
		p1, p2, _ = strings.Cut(s, "/")
	case strings.Contains(s, "-"):
		p1, p2, _ = strings.Cut(s, "-")
	case len(s) == 6:
		p1, p2 = s[:4], s[4:]
	case len(s) == 4:
		p1, p2 = s[:2], s[2:]
	default:
		return 0, 0
	}
	p1, p2 = strings.TrimSpace(p1), strings.TrimSpace(p2)
	n1, err1 := strconv.Atoi(p1)
	n2, err2 := strconv.Atoi(p2)
	if err1 != nil || err2 != nil {
		return 0, 0
	}
	m, y := n1, n2
	if len(p1) == 4 {
		y, m = n1, n2
	} else if y >= 0 && y < 100 {
		y += 2000
	}
	if m < 1 || m > 12 || y < 2000 || y > 2200 {
		return 0, 0
	}
	return m, y
}

func mapShopShippingOptions(shopID int64, sm web.Step1ShopShipping) ([]ShippingOption, *ShippingOption) {
	if len(sm.ShippingMethodDetails) == 0 {
		return nil, nil
	}
	opts := make([]ShippingOption, len(sm.ShippingMethodDetails))
	var selected *ShippingOption
	for i, d := range sm.ShippingMethodDetails {
		isSel := sm.SelectedShippingMethod != nil &&
			sm.SelectedShippingMethod.MethodID == d.MethodID &&
			sm.SelectedShippingMethod.CarrierID == d.CarrierID
		opts[i] = ShippingOption{
			ID:       fmt.Sprintf("%d:%d:%d", shopID, int(d.MethodID), int(d.CarrierID)),
			Label:    cmp.Or(strings.TrimSpace(d.MethodDisplayName), fmt.Sprintf("Method %d", int(d.MethodID))),
			FeeYen:   int64(d.Fee),
			Selected: isSel,
		}
		if isSel {
			cp := opts[i]
			selected = &cp
		}
	}
	return opts, selected
}

func buildCheckoutPreview(co *Checkout) *CheckoutPreview {
	step1 := co.step1
	addrs := mapStep1Addresses(step1.ShippingInfo)
	selectedAddr := selectStep1Address(addrs)

	shops := make([]ShopCheckout, 0, len(co.shopIDs))
	for _, sid := range co.shopIDs {
		shopStr := strconv.FormatInt(sid, 10)
		shipOpts, selectedShip := mapShopShippingOptions(sid, step1.ShopShippingMethods[shopStr])
		payOpts, selectedPay := mapShopPayments(step1.PaymentInfo, shopStr)

		var coupons []Coupon
		for _, c := range step1.ShopCoupons[shopStr] {
			coupons = append(coupons, Coupon{
				ShopID:      sid,
				Code:        strings.TrimSpace(c.CouponCode),
				Name:        strings.TrimSpace(c.CouponName),
				DiscountYen: int64(c.DiscountPrice),
				Selected:    c.Selected,
				Usable:      c.Usable,
				Alerts:      slices.Clone(c.Alerts),
			})
		}

		sub := step1.ShopItemSubtotals[shopStr]
		shops = append(shops, ShopCheckout{
			ShopID:           sid,
			ShopName:         co.shopNames[sid],
			SubtotalYen:      int64(sub.ItemTotalPrice),
			ShippingYen:      cmp.Or(int64(sub.ShippingFee), int64(sub.Fee)),
			TaxYen:           int64(sub.Tax),
			CouponDiscount:   int64(sub.CouponDiscount),
			PointDiscount:    int64(sub.PointDiscount),
			TotalYen:         int64(sub.PaymentAmount),
			PointsEarned:     int64(sub.PointValue),
			ShippingOptions:  shipOpts,
			SelectedShipping: selectedShip,
			PaymentOptions:   payOpts,
			SelectedPayment:  selectedPay,
			Coupons:          coupons,
		})
	}

	var subtotalYen, shippingYen, taxYen, couponDiscYen, pointDiscYen, totalYen, pointsEarned int64
	hasSubtotals := false
	addSub := func(sub web.Step1ShopSubtotal) {
		hasSubtotals = true
		subtotalYen += int64(sub.ItemTotalPrice)
		shippingYen += cmp.Or(int64(sub.ShippingFee), int64(sub.Fee))
		taxYen += int64(sub.Tax)
		couponDiscYen += int64(sub.CouponDiscount)
		pointDiscYen += int64(sub.PointDiscount)
		totalYen += int64(sub.PaymentAmount)
		pointsEarned += int64(sub.PointValue)
	}
	if sumSub, ok := step1.ShopItemSubtotals["SUM"]; ok {
		addSub(sumSub)
	} else {
		for _, sid := range co.shopIDs {
			if sub, ok := step1.ShopItemSubtotals[strconv.FormatInt(sid, 10)]; ok {
				addSub(sub)
			}
		}
	}

	if subtotalYen == 0 && co.cart != nil {
		subtotalYen = co.cart.SubtotalYen
	}
	if !hasSubtotals && shippingYen == 0 && len(shops) > 0 && shops[0].SelectedShipping != nil && shops[0].SelectedShipping.FeeYen > 0 {
		shippingYen = shops[0].SelectedShipping.FeeYen
	}
	if totalYen == 0 {
		totalYen = max(subtotalYen+shippingYen-couponDiscYen-pointDiscYen, 0)
	}

	var ptsUsage *PointsUsage
	if step1.PointsUsage != nil {
		ptsUsage = &PointsUsage{
			Available: int64(step1.PointsUsage.AvailablePoints),
			Holding:   int64(step1.PointsUsage.HoldingPoint),
			Remaining: int64(step1.PointsUsage.RemainingPoints),
		}
	}

	var items []CartItem
	if co.cart != nil {
		items = co.cart.ActiveItems()
	}

	warnings, decisions := collectWarningsAndDecisions(step1, co.shopIDs)

	return &CheckoutPreview{
		CheckoutID:        co.checkoutID,
		Shops:             shops,
		Items:             items,
		SubtotalYen:       subtotalYen,
		ShippingYen:       shippingYen,
		TaxYen:            taxYen,
		CouponDiscountYen: couponDiscYen,
		PointDiscountYen:  pointDiscYen,
		TotalYen:          totalYen,
		PointsEarned:      pointsEarned,
		PointsUsage:       ptsUsage,
		Addresses:         addrs,
		SelectedAddress:   selectedAddr,
		Warnings:          warnings,
		RequiredDecisions: decisions,
	}
}

func collectWarningsAndDecisions(step1 *web.Step1StatePayload, shopIDs []int64) (warnings, decisions []string) {
	if step1 == nil {
		return nil, nil
	}
	seenW := make(map[string]struct{})
	addW := func(msg string) {
		if msg = strings.TrimSpace(msg); msg != "" {
			if _, dup := seenW[msg]; !dup {
				seenW[msg] = struct{}{}
				warnings = append(warnings, msg)
			}
		}
	}
	seenD := make(map[string]struct{})
	addD := func(dec string) {
		if dec = strings.TrimSpace(dec); dec != "" {
			if _, dup := seenD[dec]; !dup {
				seenD[dec] = struct{}{}
				decisions = append(decisions, dec)
			}
		}
	}

	for _, msg := range step1.CheckoutMessages {
		addW(msg)
	}
	for _, dec := range step1.RequiredUserToDecide {
		addD(dec)
	}
	if step1.UIControl != nil {
		for _, dec := range step1.UIControl.RequiredUserToDecide {
			addD(dec)
		}
	}
	for _, sid := range shopIDs {
		for _, c := range step1.ShopCoupons[strconv.FormatInt(sid, 10)] {
			if c.Selected {
				for _, alert := range c.Alerts {
					addW(alert)
				}
			}
		}
	}
	return warnings, decisions
}
