package web

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

const (
	CheckoutClientWidth       = 390
	CheckoutClientHeight      = 844
	PaymentMethodIDCreditCard = "1"
	maxMessageDepth           = 16
	maxWarningRunes           = 240
)

// --- Cart wire types ---

type CartStatePayload struct {
	CheckoutUser      *CheckoutUser               `json:"checkoutUser,omitempty"`
	User              *CheckoutUser               `json:"user,omitempty"`
	ShopDisplayOrder  *ShopDisplayOrder           `json:"shopDisplayOrder,omitempty"`
	Shops             map[string]CartShop         `json:"shops,omitempty"`
	ShopItems         map[string]CartShopItems    `json:"shopItems,omitempty"`
	ShopItemSubtotals map[string]ShopItemSubtotal `json:"shopItemSubtotals,omitempty"`
}

func (p *CartStatePayload) IsLoggedIn() bool {
	if p == nil {
		return false
	}
	if p.CheckoutUser != nil {
		return p.CheckoutUser.IsLoggedIn
	}
	return p.User != nil && p.User.IsLoggedIn
}

func (p *CartStatePayload) HasCartState() bool {
	return p != nil && p.ShopDisplayOrder != nil && p.ShopItems != nil
}

type CheckoutUser struct {
	IsLoggedIn bool `json:"isLoggedIn"`
}

type ShopDisplayOrder struct {
	Cart []FlexString `json:"cart,omitempty"`
}

type CartShop struct {
	ShopID   FlexInt64 `json:"shopId,omitempty"`
	ShopName string    `json:"shopName,omitempty"`
	ShopURL  string    `json:"shopUrl,omitempty"`
}

type CartShopItems struct {
	ItemDisplayOrder []string                `json:"itemDisplayOrder,omitempty"`
	Items            map[string]CartLineItem `json:"items,omitempty"`
}

type CartLineItem struct {
	OrderLineID     string        `json:"orderLineId,omitempty"`
	ShopID          FlexInt64     `json:"shopId,omitempty"`
	ItemID          FlexInt64     `json:"itemId,omitempty"`
	ItemName        string        `json:"itemName,omitempty"`
	ItemURL         string        `json:"itemUrl,omitempty"`
	ImageURL        string        `json:"imageUrl,omitempty"`
	Price           FlexInt64     `json:"price,omitempty"`
	Quantity        FlexInt       `json:"quantity,omitempty"`
	QuantityLimit   FlexInt       `json:"quantityLimit,omitempty"`
	ShippingFeeType FlexString    `json:"shippingFeeType,omitempty"`
	IsBuyLater      bool          `json:"isBuyLater,omitempty"`
	VariantID       FlexString    `json:"variantId,omitempty"`
	Skus            []CartItemSKU `json:"skus,omitempty"`
}

type CartItemSKU struct {
	AxisName       string `json:"axisName,omitempty"`
	AxisChoiceName string `json:"axisChoiceName,omitempty"`
}

type ShopItemSubtotal struct {
	ItemTotalPrice FlexInt64 `json:"itemTotalPrice,omitempty"`
	ItemTotalCount FlexInt   `json:"itemTotalCount,omitempty"`
}

type DirectCartAddResponse struct {
	ResultCode    FlexString `json:"resultCode"`
	ResultMessage string     `json:"resultMessage,omitempty"`
	DialogTitle   string     `json:"dialogTitle,omitempty"`
}

type DeleteCartItemRequest struct {
	AggregatedShops []string `json:"aggregatedShops"`
}

// --- Checkout wire types ---

type CartSubmitRequest struct {
	SelectedShops  []string `json:"selectedShops"`
	ShopName       string   `json:"shopName"`
	OrderMode      string   `json:"orderMode"`
	CanUseApplePay bool     `json:"canUseApplePay"`
	ClientWidth    int      `json:"clientWidth"`
	ClientHeight   int      `json:"clientHeight"`
}

type Step1MutationResponse struct {
	RedirectURL  string `json:"redirectUrl,omitempty"`
	NavigatePath string `json:"navigatePath,omitempty"`
	Step1StatePayload
}

type Step1StatePayload struct {
	CheckoutUser         *CheckoutUser                `json:"checkoutUser,omitempty"`
	UIControl            *Step1UIControl              `json:"uiControl,omitempty"`
	RequiredUserToDecide Step1Decisions               `json:"requiredUserToDecide,omitempty"`
	ShopItemSubtotals    map[string]Step1ShopSubtotal `json:"shopItemSubtotals,omitempty"`
	ShopShippingMethods  map[string]Step1ShopShipping `json:"shopShippingMethods,omitempty"`
	ShippingInfo         *Step1ShippingInfo           `json:"shippingInfo,omitempty"`
	PaymentInfo          *Step1PaymentInfo            `json:"paymentInfo,omitempty"`
	ShopCoupons          map[string][]Step1Coupon     `json:"shopCoupons,omitempty"`
	PointsUsage          *Step1PointsUsage            `json:"pointsUsage,omitempty"`
	OrdererContactInfo   *Step1OrdererContactInfo     `json:"ordererContactInfo,omitempty"`
	CheckoutMessages     Step1Messages                `json:"checkoutMessages,omitempty"`
}

func (p *Step1StatePayload) HasInlineState() bool {
	return p != nil && (p.ShippingInfo != nil || p.PaymentInfo != nil ||
		len(p.ShopItemSubtotals) > 0 || len(p.ShopShippingMethods) > 0)
}

type Step1OrdererContactInfo struct {
	EmailAddress   string            `json:"emailAddress,omitempty"`
	BillingAddress *Step1OrdererAddr `json:"billingAddress,omitempty"`
}

type Step1OrdererAddr struct {
	LastName  string `json:"lastName,omitempty"`
	FirstName string `json:"firstName,omitempty"`
}

type Step1UIControl struct {
	RequiredUserToDecide Step1Decisions `json:"requiredUserToDecide,omitempty"`
}

type Step1Decisions []string

func (d *Step1Decisions) UnmarshalJSON(data []byte) error {
	b := bytes.TrimSpace(data)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*d = nil
		return nil
	}
	switch b[0] {
	case '[':
		var raw []any
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		if err := dec.Decode(&raw); err != nil {
			return err
		}
		out := make([]string, 0, len(raw))
		for _, item := range raw {
			if item != nil {
				if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
					out = append(out, s)
				}
			}
		}
		*d = out
	case '{':
		var obj map[string]any
		if err := json.Unmarshal(b, &obj); err != nil {
			return err
		}
		keys := make([]string, 0, len(obj))
		for k, v := range obj {
			switch tv := v.(type) {
			case bool:
				if tv {
					keys = append(keys, k)
				}
			case string:
				if s := strings.TrimSpace(tv); s != "" {
					keys = append(keys, s)
				}
			case nil:
			default:
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		*d = keys
	case '"':
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		if s = strings.TrimSpace(s); s != "" {
			*d = []string{s}
		}
	}
	return nil
}

type Step1ShopSubtotal struct {
	ItemTotalPrice FlexInt64 `json:"itemTotalPrice,omitempty"`
	PaymentAmount  FlexInt64 `json:"paymentAmount,omitempty"`
	ShippingFee    FlexInt64 `json:"shippingFee,omitempty"`
	Fee            FlexInt64 `json:"fee,omitempty"`
	PointValue     FlexInt64 `json:"pointValue,omitempty"`
	CouponDiscount FlexInt64 `json:"couponDiscount,omitempty"`
	PointDiscount  FlexInt64 `json:"pointDiscount,omitempty"`
	Tax            FlexInt64 `json:"tax,omitempty"`
}

type Step1ShopShipping struct {
	ShippingMethodDetails  []Step1ShippingDetail  `json:"shippingMethodDetails,omitempty"`
	SelectedShippingMethod *Step1SelectedShipping `json:"selectedShippingMethod,omitempty"`
}

type Step1ShippingDetail struct {
	MethodID          FlexInt   `json:"methodId,omitempty"`
	CarrierID         FlexInt   `json:"carrierId,omitempty"`
	MethodDisplayName string    `json:"methodDisplayName,omitempty"`
	Fee               FlexInt64 `json:"fee,omitempty"`
}

type Step1SelectedShipping struct {
	MethodID  FlexInt `json:"methodId,omitempty"`
	CarrierID FlexInt `json:"carrierId,omitempty"`
}

type Step1ShippingInfo struct {
	ShippingAddressesDisplayOrder []FlexString                    `json:"shippingAddressesDisplayOrder,omitempty"`
	ShippingAddresses             map[string]Step1ShippingAddress `json:"shippingAddresses,omitempty"`
}

type Step1ShippingAddress struct {
	LastName       string     `json:"lastName,omitempty"`
	FirstName      string     `json:"firstName,omitempty"`
	PostalCode     string     `json:"postalCode,omitempty"`
	PrefectureID   FlexString `json:"prefectureId,omitempty"`
	City           string     `json:"city,omitempty"`
	Street         string     `json:"street,omitempty"`
	Building       string     `json:"building,omitempty"`
	CountryCode    string     `json:"countryCode,omitempty"`
	TelFirst       string     `json:"telFirst,omitempty"`
	TelSecond      string     `json:"telSecond,omitempty"`
	TelLast        string     `json:"telLast,omitempty"`
	DefaultAddress bool       `json:"defaultAddress,omitempty"`
	Selected       bool       `json:"selected,omitempty"`
}

type Step1PaymentInfo struct {
	ShopPayments    map[string]Step1ShopPayment `json:"shopPayments,omitempty"`
	UserCreditCards *Step1UserCreditCards       `json:"userCreditCards,omitempty"`
}

type Step1ShopPayment struct {
	SelectedPaymentMethod *Step1SelectedPayment      `json:"selectedPaymentMethod,omitempty"`
	Payments              map[string]Step1PaymentDef `json:"payments,omitempty"`
	PaymentDisplayOrder   []FlexString               `json:"paymentDisplayOrder,omitempty"`
	PaymentCategories     []Step1PaymentCategory     `json:"paymentCategories,omitempty"`
}

type Step1PaymentCategory struct {
	PaymentIDs []FlexString `json:"paymentIds,omitempty"`
}

type Step1SelectedPayment struct {
	PaymentID     FlexString `json:"paymentId,omitempty"`
	CreditCardID  FlexString `json:"creditCardId,omitempty"`
	InstallmentID FlexString `json:"installmentId,omitempty"`
}

type Step1PaymentDef struct {
	PaymentName string `json:"paymentName,omitempty"`
}

type Step1UserCreditCards struct {
	CreditCardsDisplayOrder []FlexString               `json:"creditCardsDisplayOrder,omitempty"`
	CreditCards             map[string]Step1CreditCard `json:"creditCards,omitempty"`
}

type Step1CreditCard struct {
	BrandID    FlexInt    `json:"brandId,omitempty"`
	BrandName  string     `json:"brandName,omitempty"`
	Last4Digit FlexString `json:"last4digit,omitempty"`
	Expiry     string     `json:"expiry,omitempty"`
	Expired    bool       `json:"expired,omitempty"`
}

type Step1Coupon struct {
	CouponCode    string    `json:"couponCode,omitempty"`
	CouponName    string    `json:"couponName,omitempty"`
	DiscountPrice FlexInt64 `json:"discountPrice,omitempty"`
	Selected      bool      `json:"selected,omitempty"`
	Usable        bool      `json:"usable,omitempty"`
	Alerts        []string  `json:"alerts,omitempty"`
}

type Step1PointsUsage struct {
	AvailablePoints FlexInt64 `json:"availablePoints,omitempty"`
	HoldingPoint    FlexInt64 `json:"holdingPoint,omitempty"`
	RemainingPoints FlexInt64 `json:"remainingPoints,omitempty"`
}

type Step1Messages []string

func (m *Step1Messages) UnmarshalJSON(data []byte) error {
	b := bytes.TrimSpace(data)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*m = nil
		return nil
	}
	var out []string
	if err := collectMessageTexts(b, 0, &out); err != nil {
		return err
	}
	*m = out
	return nil
}

func collectMessageTexts(raw json.RawMessage, depth int, out *[]string) error {
	if depth > maxMessageDepth {
		return nil
	}
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return nil
	}
	switch b[0] {
	case '"':
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		if s = sanitizeWarning(s); s != "" {
			*out = append(*out, s)
		}
	case '[':
		var list []json.RawMessage
		if err := json.Unmarshal(b, &list); err != nil {
			return err
		}
		for _, item := range list {
			if err := collectMessageTexts(item, depth+1, out); err != nil {
				return err
			}
		}
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(b, &obj); err != nil {
			return err
		}
		isLeaf := false
		for _, field := range [...]string{"message", "text", "description", "errorMessage"} {
			if trimmed := bytes.TrimSpace(obj[field]); len(trimmed) > 0 && trimmed[0] == '"' {
				isLeaf = true
				var s string
				if json.Unmarshal(trimmed, &s) == nil {
					if s = sanitizeWarning(s); s != "" {
						*out = append(*out, s)
						return nil
					}
				}
			}
		}
		if isLeaf {
			return nil
		}
		if msgs := bytes.TrimSpace(obj["messages"]); len(msgs) > 0 && msgs[0] == '[' {
			return collectMessageTexts(msgs, depth+1, out)
		}
		for _, k := range slices.Sorted(maps.Keys(obj)) {
			if val := bytes.TrimSpace(obj[k]); len(val) > 0 && (val[0] == '[' || val[0] == '{') {
				if err := collectMessageTexts(val, depth+1, out); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func sanitizeWarning(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	if strings.ContainsAny(text, "<&") {
		text = StripHTML(text)
	}
	text = strings.Join(strings.Fields(text), " ")
	if text == "" || strings.HasPrefix(text, "http://") || strings.HasPrefix(text, "https://") {
		return ""
	}
	if runes := []rune(text); len(runes) > maxWarningRunes {
		return strings.TrimSpace(string(runes[:maxWarningRunes-1])) + "…"
	}
	return text
}

type ShippingAddressSelection struct {
	Selected bool `json:"selected"`
	Quantity int  `json:"quantity"`
}

type ShippingAddressSubmitRequest struct {
	SelectedShippingAddresses map[string]ShippingAddressSelection `json:"selectedShippingAddresses"`
}

type ShippingMethodSelection struct {
	MethodID  int `json:"methodId"`
	CarrierID int `json:"carrierId"`
}

type ShippingMethodSubmitRequest struct {
	SelectedShippingMethods map[string]ShippingMethodSelection `json:"selectedShippingMethods"`
}

type PaymentMethodSelection struct {
	PaymentID     string `json:"paymentId"`
	CreditCardID  string `json:"creditCardId,omitempty"`
	InstallmentID string `json:"installmentId,omitempty"`
}

type PaymentSubmitRequest struct {
	SelectedPaymentMethods map[string]PaymentMethodSelection `json:"selectedPaymentMethods"`
}

type CouponSelectRequest struct {
	CouponCode string `json:"couponCode"`
	ShopID     string `json:"shopId"`
	Selected   bool   `json:"selected"`
}

type OrderCommitRequest struct {
	RegisterNewCreditCard bool `json:"registerNewCreditCard"`
}

type OrderCommitResponse struct {
	RedirectURL   string          `json:"redirectUrl,omitempty"`
	NavigatePath  string          `json:"navigatePath,omitempty"`
	OrderInfoList []OrderInfoItem `json:"orderInfoList,omitempty"`
}

type OrderInfoItem struct {
	OrderNumber string `json:"orderNumber,omitempty"`
}

func MergeStep1State(dst, src *Step1StatePayload) {
	if dst == nil || src == nil {
		return
	}
	if src.CheckoutUser != nil {
		dst.CheckoutUser = src.CheckoutUser
	}
	if src.UIControl != nil {
		if dst.UIControl == nil {
			cp := *src.UIControl
			dst.UIControl = &cp
		} else if src.UIControl.RequiredUserToDecide != nil {
			dst.UIControl.RequiredUserToDecide = src.UIControl.RequiredUserToDecide
		}
	}
	if src.RequiredUserToDecide != nil {
		dst.RequiredUserToDecide = src.RequiredUserToDecide
	}
	mergeMap(&dst.ShopItemSubtotals, src.ShopItemSubtotals, nil)
	mergeMap(&dst.ShopShippingMethods, src.ShopShippingMethods, func(prev, cur Step1ShopShipping) Step1ShopShipping {
		if len(cur.ShippingMethodDetails) == 0 {
			cur.ShippingMethodDetails = prev.ShippingMethodDetails
		}
		if cur.SelectedShippingMethod == nil {
			cur.SelectedShippingMethod = prev.SelectedShippingMethod
		}
		return cur
	})
	if src.ShippingInfo != nil {
		if dst.ShippingInfo == nil {
			dst.ShippingInfo = src.ShippingInfo
		} else {
			if len(src.ShippingInfo.ShippingAddressesDisplayOrder) > 0 {
				dst.ShippingInfo.ShippingAddressesDisplayOrder = src.ShippingInfo.ShippingAddressesDisplayOrder
			}
			if len(src.ShippingInfo.ShippingAddresses) > 0 {
				dst.ShippingInfo.ShippingAddresses = src.ShippingInfo.ShippingAddresses
			}
		}
	}
	if src.PaymentInfo != nil {
		if dst.PaymentInfo == nil {
			dst.PaymentInfo = &Step1PaymentInfo{}
		}
		mergeMap(&dst.PaymentInfo.ShopPayments, src.PaymentInfo.ShopPayments, func(prev, cur Step1ShopPayment) Step1ShopPayment {
			if cur.SelectedPaymentMethod == nil {
				cur.SelectedPaymentMethod = prev.SelectedPaymentMethod
			}
			if len(cur.Payments) == 0 {
				cur.Payments = prev.Payments
			}
			if len(cur.PaymentDisplayOrder) == 0 {
				cur.PaymentDisplayOrder = prev.PaymentDisplayOrder
			}
			if len(cur.PaymentCategories) == 0 {
				cur.PaymentCategories = prev.PaymentCategories
			}
			return cur
		})
		if src.PaymentInfo.UserCreditCards != nil {
			dst.PaymentInfo.UserCreditCards = src.PaymentInfo.UserCreditCards
		}
	}
	mergeMap(&dst.ShopCoupons, src.ShopCoupons, nil)
	if src.PointsUsage != nil {
		dst.PointsUsage = src.PointsUsage
	}
	if src.OrdererContactInfo != nil {
		dst.OrdererContactInfo = src.OrdererContactInfo
	}
	if src.CheckoutMessages != nil {
		dst.CheckoutMessages = src.CheckoutMessages
	}
}

func mergeMap[V any](dst *map[string]V, src map[string]V, merge func(prev, cur V) V) {
	if len(src) == 0 {
		return
	}
	if *dst == nil {
		*dst = make(map[string]V, len(src))
	}
	if merge == nil {
		maps.Copy(*dst, src)
		return
	}
	for k, v := range src {
		if prev, ok := (*dst)[k]; ok {
			v = merge(prev, v)
		}
		(*dst)[k] = v
	}
}

type FlexInt64 int64

func (f *FlexInt64) UnmarshalJSON(data []byte) error {
	b := bytes.TrimSpace(data)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = 0
		return nil
	}
	s := string(b)
	if b[0] == '"' {
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		if s = strings.ReplaceAll(strings.TrimSpace(s), ",", ""); s == "" {
			*f = 0
			return nil
		}
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		*f = FlexInt64(n)
		return nil
	}
	fl, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(fl) || math.IsInf(fl, 0) {
		return fmt.Errorf("invalid integer %q", s)
	}
	rounded := math.Round(fl)
	if rounded < -float64(1<<63) || rounded >= float64(1<<63) {
		return fmt.Errorf("integer overflow %q", s)
	}
	*f = FlexInt64(rounded)
	return nil
}

type FlexInt int

func (f *FlexInt) UnmarshalJSON(data []byte) error {
	var v FlexInt64
	if err := v.UnmarshalJSON(data); err != nil {
		return err
	}
	if int64(v) < math.MinInt || int64(v) > math.MaxInt {
		return fmt.Errorf("integer overflow %d", v)
	}
	*f = FlexInt(v)
	return nil
}

type FlexString string

func (f *FlexString) UnmarshalJSON(data []byte) error {
	b := bytes.TrimSpace(data)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = ""
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = FlexString(s)
		return nil
	}
	*f = FlexString(b)
	return nil
}

func OrderedMapKeys[S ~string, V any](m map[string]V, preferred []S, cmpExtra func(a, b string) int) []string {
	seen := make(map[string]struct{}, len(m))
	order := make([]string, 0, len(m))
	for _, raw := range preferred {
		id := strings.TrimSpace(string(raw))
		if id == "" {
			continue
		}
		if _, exists := m[id]; !exists {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		order = append(order, id)
	}
	extra := make([]string, 0, len(m)-len(order))
	for id := range m {
		if _, ok := seen[id]; !ok {
			extra = append(extra, id)
		}
	}
	if cmpExtra != nil {
		slices.SortFunc(extra, cmpExtra)
	} else {
		slices.Sort(extra)
	}
	return append(order, extra...)
}

func CmpNumericKey(a, b string) int {
	if na, ea := strconv.Atoi(a); ea == nil {
		if nb, eb := strconv.Atoi(b); eb == nil {
			return cmp.Compare(na, nb)
		}
	}
	return cmp.Compare(a, b)
}

func NewUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
