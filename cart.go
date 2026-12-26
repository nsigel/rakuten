package rakuten

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/nsigel/rakuten/internal/auth"
	"github.com/nsigel/rakuten/internal/web"
)

// Cart is a shop-grouped snapshot of the signed-in shopping cart.
type Cart struct {
	Shops         []CartShop `json:"shops"`
	SubtotalYen   int64      `json:"subtotalYen"`
	TotalQuantity int        `json:"totalQuantity"`
}

// ActiveItems returns all active (non-buy-later) cart items in shop display order.
func (c *Cart) ActiveItems() []CartItem {
	if c == nil {
		return nil
	}
	var items []CartItem
	for _, sh := range c.Shops {
		items = append(items, sh.Items...)
	}
	return items
}

func (c *Cart) hash() string {
	return computeCartItemsHash(c.ActiveItems())
}

// CartShop groups cart items belonging to a single Rakuten shop.
type CartShop struct {
	ShopID        int64      `json:"shopId"`
	ShopName      string     `json:"shopName,omitempty"`
	ShopURL       string     `json:"shopUrl,omitempty"`
	Items         []CartItem `json:"items"`
	BuyLaterItems []CartItem `json:"buyLaterItems,omitempty"`
	SubtotalYen   int64      `json:"subtotalYen"`
}

// CartItem is a single line item in the cart.
type CartItem struct {
	LineID          string            `json:"lineId"`
	ShopID          int64             `json:"shopId"`
	ShopName        string            `json:"shopName,omitempty"`
	ShopURL         string            `json:"shopUrl,omitempty"`
	ItemID          int64             `json:"itemId"`
	VariantID       string            `json:"variantId,omitempty"`
	Title           string            `json:"title"`
	URL             string            `json:"url,omitempty"`
	ImageURL        string            `json:"imageUrl,omitempty"`
	PriceYen        int64             `json:"priceYen"`
	Quantity        int               `json:"quantity"`
	QuantityLimit   int               `json:"quantityLimit,omitempty"`
	SelectedVariant map[string]string `json:"selectedVariant,omitempty"`
	BuyLater        bool              `json:"buyLater,omitempty"`
}

func (ci CartItem) Ref() ItemRef {
	return ItemRef{ShopID: ci.ShopID, ItemID: ci.ItemID, VariantID: ci.VariantID}
}

// Cart returns the current shopping cart.
func (c *Client) Cart(ctx context.Context) (*Cart, error) {
	cart, _, err := c.viewCartWithAuth(ctx)
	return cart, err
}

func (c *Client) viewCartWithAuth(ctx context.Context) (*Cart, *auth.Session, error) {
	_, state, sess, err := c.bootstrapCartSession(ctx)
	if err != nil {
		return nil, nil, err
	}
	return mapCartState(state), sess, nil
}

func (c *Client) bootstrapCartSession(ctx context.Context) (*web.Session, *web.CartStatePayload, *auth.Session, error) {
	sess, err := c.auth.EnsureCookies(ctx, false)
	if err != nil {
		return nil, nil, nil, wrapErr(err)
	}
	return c.loadCartStateWithRefresh(ctx, c.auth.NewWebSession(ctx, sess, true), sess)
}

func (c *Client) loadCartStateWithRefresh(ctx context.Context, ws *web.Session, sess *auth.Session) (*web.Session, *web.CartStatePayload, *auth.Session, error) {
	state, err := ws.LoadCartState(ctx)
	if err == nil && state.IsLoggedIn() {
		return ws, state, sess, nil
	}
	if err != nil && !errors.Is(wrapErr(err), ErrLoginRequired) {
		return nil, nil, nil, wrapErr(err)
	}

	sess, err = c.auth.EnsureCookies(ctx, true)
	if err != nil {
		return nil, nil, nil, wrapErr(err)
	}
	ws = c.auth.NewWebSession(ctx, sess, false)
	state, err = ws.LoadCartState(ctx)
	if err != nil {
		return nil, nil, nil, wrapErr(err)
	}
	if !state.IsLoggedIn() {
		return nil, nil, nil, errf(ErrLoginRequired, "session expired")
	}
	return ws, state, sess, nil
}

// AddToCart adds quantity units of ref to the cart and returns the updated cart.
func (c *Client) AddToCart(ctx context.Context, ref ItemRef, quantity int) (*Cart, error) {
	if ref.ShopID <= 0 || ref.ItemID <= 0 {
		return nil, errf(ErrInvalidInput, "valid shop ID and item ID are required")
	}
	if quantity < 1 {
		return nil, errf(ErrInvalidInput, "quantity must be at least 1")
	}
	if ref.VariantID != "" && !isValidVariantID(ref.VariantID) {
		return nil, errf(ErrInvalidInput, "invalid variant ID")
	}

	if _, err := c.auth.LoadAuthenticated(ctx); err != nil {
		return nil, wrapErr(err)
	}

	variantID := ref.VariantID
	if variantID == "" {
		var err error
		if variantID, err = c.resolveDefaultVariantID(ctx, ref); err != nil {
			return nil, err
		}
	}

	sess, err := c.auth.EnsureCookies(ctx, false)
	if err != nil {
		return nil, wrapErr(err)
	}

	ws := c.auth.NewWebSession(ctx, sess, true)
	respData, usedVariantID, err := c.postCartAddWithFallback(ctx, ws, ref, variantID, quantity)
	if err != nil && errors.Is(err, ErrLoginRequired) {
		if sess, err = c.auth.EnsureCookies(ctx, true); err != nil {
			return nil, wrapErr(err)
		}
		ws = c.auth.NewWebSession(ctx, sess, false)
		respData, usedVariantID, err = c.postCartAddWithFallback(ctx, ws, ref, usedVariantID, quantity)
	}
	if err != nil {
		return nil, err
	}
	if err := validateCartAddResult(respData); err != nil {
		return nil, err
	}

	_, cartState, _, err := c.loadCartStateWithRefresh(ctx, ws, sess)
	if err != nil {
		return nil, err
	}
	return mapCartState(cartState), nil
}

// RemoveFromCart removes all active cart lines matching ref. If ref.VariantID
// is empty, all variants of that item are removed. On error during multi-line
// removal, some matching lines may already have been removed; re-read Cart to
// inspect current state.
func (c *Client) RemoveFromCart(ctx context.Context, ref ItemRef) (*Cart, error) {
	if ref.ShopID <= 0 || ref.ItemID <= 0 {
		return nil, errf(ErrInvalidInput, "valid shop ID and item ID are required")
	}
	return c.removeMatchingLines(ctx, func(line activeCartLine) bool {
		return line.shopID == ref.ShopID && line.itemID == ref.ItemID &&
			(ref.VariantID == "" || line.variantID == ref.VariantID)
	}, ref.String())
}

// RemoveLine removes a single active cart line by its LineID.
func (c *Client) RemoveLine(ctx context.Context, lineID string) (*Cart, error) {
	lineID = strings.TrimSpace(lineID)
	if lineID == "" {
		return nil, errf(ErrInvalidInput, "line ID is required")
	}
	return c.removeMatchingLines(ctx, func(line activeCartLine) bool {
		return line.orderLineID == lineID
	}, lineID)
}

// ClearCart removes all active (non-buy-later) items from the cart.
func (c *Client) ClearCart(ctx context.Context) (*Cart, error) {
	ws, state, _, err := c.bootstrapCartSession(ctx)
	if err != nil {
		return nil, err
	}
	lines := orderedCartLines(state, false)
	if len(lines) == 0 {
		return &Cart{Shops: []CartShop{}}, nil
	}
	return c.deleteLinesAndRefresh(ctx, ws, lines, activeShopIDs(lines), true, func(last *web.CartStatePayload) bool {
		return last.HasCartState() && len(orderedCartLines(last, false)) == 0
	})
}

func (c *Client) removeMatchingLines(ctx context.Context, match func(activeCartLine) bool, label string) (*Cart, error) {
	ws, state, _, err := c.bootstrapCartSession(ctx)
	if err != nil {
		return nil, err
	}
	lines := orderedCartLines(state, false)
	matched := make([]activeCartLine, 0, len(lines))
	matchedIDs := make(map[string]struct{})
	for _, line := range lines {
		if match(line) {
			matched = append(matched, line)
			matchedIDs[line.orderLineID] = struct{}{}
		}
	}
	if len(matched) == 0 {
		return nil, errf(ErrNotFound, "item %q not in cart", label)
	}

	allActiveShops := activeShopIDs(lines)
	expectedRemaining := make(map[string]struct{})
	for _, line := range lines {
		if _, removed := matchedIDs[line.orderLineID]; !removed && line.shopIDStr != "" {
			expectedRemaining[line.shopIDStr] = struct{}{}
		}
	}

	return c.deleteLinesAndRefresh(ctx, ws, matched, allActiveShops, false, func(last *web.CartStatePayload) bool {
		return len(matched) == 1 && isCompleteDeleteResponse(last, allActiveShops, expectedRemaining)
	})
}

func (c *Client) postCartAddWithFallback(ctx context.Context, ws *web.Session, ref ItemRef, variantID string, qty int) (*web.DirectCartAddResponse, string, error) {
	respData, err := ws.PostCartAdd(ctx, ref.ShopID, ref.ItemID, variantID, qty)
	if err != nil {
		return nil, variantID, wrapErr(err)
	}
	if strings.TrimSpace(string(respData.ResultCode)) == "P0301" && ref.VariantID != "" && variantID != "" && c.isSingleSKUNormalItem(ctx, ref) {
		respData, err = ws.PostCartAdd(ctx, ref.ShopID, ref.ItemID, "", qty)
		return respData, "", wrapErr(err)
	}
	return respData, variantID, nil
}

func (c *Client) isSingleSKUNormalItem(ctx context.Context, ref ItemRef) bool {
	screen, err := c.fetchItemScreen(ctx, ref.ShopID, ref.ItemID)
	if err != nil {
		return false
	}
	item := screen.Item
	return item.InventoryType == 1 && len(item.VariantSelectors) == 0 && len(item.Variants) == 1 &&
		strings.EqualFold(strings.TrimSpace(item.Variants[0].SkuID), ref.VariantID)
}

func (c *Client) resolveDefaultVariantID(ctx context.Context, ref ItemRef) (string, error) {
	screen, err := c.fetchItemScreen(ctx, ref.ShopID, ref.ItemID)
	if err != nil {
		return "", err
	}
	item := screen.Item
	if _, blocked := itemAvailabilityBlock(item); blocked {
		return "", errf(ErrOutOfStock, "item is out of stock or unavailable")
	}
	if len(item.Variants) == 0 || (item.InventoryType == 1 && len(item.VariantSelectors) == 0 && len(item.Variants) <= 1) {
		return "", nil
	}
	for i := range item.Variants {
		if v := &item.Variants[i]; variantInStock(item.InventoryType, v) {
			return strings.TrimSpace(v.SkuID), nil
		}
	}
	for i := range item.Variants {
		if v := &item.Variants[i]; variantIsAvailable(item, v) {
			return strings.TrimSpace(v.SkuID), nil
		}
	}
	return "", errf(ErrOutOfStock, "no available variants")
}

func validateCartAddResult(resp *web.DirectCartAddResponse) error {
	if resp == nil {
		return errf(nil, "empty response while adding to cart")
	}
	code := strings.TrimSpace(string(resp.ResultCode))
	if code == "0" {
		return nil
	}
	msg := cmp.Or(strings.TrimSpace(resp.ResultMessage), strings.TrimSpace(resp.DialogTitle))
	lower := strings.ToLower(msg)
	lowerCode := strings.ToLower(code)
	detail := cmp.Or(msg, "could not add item to cart")

	switch {
	case containsAny(lower, "quantity", "limit", "maximum", "max ", "上限", "購入可能数", "購入制限", "お一人様", "個数制限", "点数制限", "数量制限", "最大") ||
		containsAny(lowerCode, "quantity", "limit"):
		return errf(ErrQuantityLimit, "%s", detail)
	case containsAny(lower, "stock", "sold out", "soldout", "unavailable", "在庫", "売り切れ", "売切れ", "品切れ", "欠品", "販売終了", "販売期間", "取扱終了") ||
		containsAny(lowerCode, "stock", "soldout"):
		return errf(ErrOutOfStock, "%s", detail)
	case containsAny(lower, "not found", "存在しません", "見つかりません"):
		return errf(ErrNotFound, "%s", detail)
	case containsAny(lower, "unauthorized", "login", "ログイン", "認証", "セッション"):
		return errf(ErrLoginRequired, "session expired")
	default:
		return errf(nil, "%s", detail)
	}
}

func (c *Client) deleteLinesAndRefresh(
	ctx context.Context,
	ws *web.Session,
	targets []activeCartLine,
	allActiveShops []string,
	ignoreNotFound bool,
	canUseLastResp func(*web.CartStatePayload) bool,
) (*Cart, error) {
	var lastResp web.CartStatePayload
	reqBody := web.DeleteCartItemRequest{AggregatedShops: allActiveShops}

	for _, line := range targets {
		lastResp = web.CartStatePayload{}
		path := fmt.Sprintf("/cart/shops/%s/items/%s", url.PathEscape(line.shopIDStr), url.PathEscape(line.orderLineID))
		if err := ws.DoAPI(ctx, http.MethodDelete, path, reqBody, true, &lastResp); err != nil {
			wrapped := wrapErr(err)
			if ignoreNotFound && errors.Is(wrapped, ErrNotFound) {
				lastResp = web.CartStatePayload{}
				continue
			}
			return nil, wrapped
		}
	}

	if canUseLastResp(&lastResp) {
		return mapCartState(&lastResp), nil
	}

	refreshed, err := ws.LoadCartState(ctx)
	if err != nil {
		return nil, wrapErr(err)
	}
	if !refreshed.IsLoggedIn() {
		return nil, errf(ErrLoginRequired, "session expired")
	}
	return mapCartState(refreshed), nil
}

type activeCartLine struct {
	shopIDStr   string
	shopID      int64
	itemID      int64
	variantID   string
	orderLineID string
	shop        web.CartShop
	item        web.CartLineItem
}

func activeShopIDs(lines []activeCartLine) []string {
	seen := make(map[string]struct{})
	var shops []string
	for _, line := range lines {
		if line.shopIDStr == "" {
			continue
		}
		if _, dup := seen[line.shopIDStr]; !dup {
			seen[line.shopIDStr] = struct{}{}
			shops = append(shops, line.shopIDStr)
		}
	}
	return shops
}

func isCompleteDeleteResponse(resp *web.CartStatePayload, initialActiveShops []string, expectedRemaining map[string]struct{}) bool {
	if !resp.HasCartState() {
		return false
	}
	respShops := activeShopIDs(orderedCartLines(resp, false))
	respSet := make(map[string]struct{}, len(respShops))
	for _, sid := range respShops {
		respSet[sid] = struct{}{}
	}
	for sid := range expectedRemaining {
		if _, ok := respSet[sid]; !ok {
			return false
		}
	}
	if len(initialActiveShops) <= 1 {
		return true
	}
	for _, sid := range respShops {
		if _, hasMeta := resp.Shops[sid]; !hasMeta {
			return false
		}
		if _, hasSub := resp.ShopItemSubtotals[sid]; !hasSub {
			return false
		}
	}
	return true
}

func orderedCartLines(state *web.CartStatePayload, includeBuyLater bool) []activeCartLine {
	if state == nil || len(state.ShopItems) == 0 {
		return nil
	}
	var preferredShops []web.FlexString
	if state.ShopDisplayOrder != nil {
		preferredShops = state.ShopDisplayOrder.Cart
	}

	var lines []activeCartLine
	for _, shopIDStr := range web.OrderedMapKeys(state.ShopItems, preferredShops, nil) {
		si := state.ShopItems[shopIDStr]
		shopData := state.Shops[shopIDStr]
		for _, orderLineID := range web.OrderedMapKeys(si.Items, si.ItemDisplayOrder, nil) {
			item := si.Items[orderLineID]
			if !includeBuyLater && item.IsBuyLater {
				continue
			}
			resolvedLineID := cmp.Or(strings.TrimSpace(orderLineID), strings.TrimSpace(item.OrderLineID))
			if resolvedLineID == "" {
				continue
			}
			shopID, _ := parsePositiveInt64(shopIDStr)
			shopID = cmp.Or(shopID, int64(item.ShopID), int64(shopData.ShopID))
			lines = append(lines, activeCartLine{
				shopIDStr:   shopIDStr,
				shopID:      shopID,
				itemID:      int64(item.ItemID),
				variantID:   cmp.Or(extractVariantIDFromURL(item.ItemURL), strings.TrimSpace(string(item.VariantID))),
				orderLineID: resolvedLineID,
				shop:        shopData,
				item:        item,
			})
		}
	}
	return lines
}

func mapCartState(state *web.CartStatePayload) *Cart {
	allLines := orderedCartLines(state, true)
	if len(allLines) == 0 {
		return &Cart{Shops: []CartShop{}}
	}

	shopOrder := make([]string, 0)
	shopIdx := make(map[string]int)
	shops := make([]CartShop, 0)
	shopComputedSubtotal := make(map[string]int64)
	shopActiveQty := make(map[string]int)
	shopHasBuyLater := make(map[string]bool)

	var (
		computedSubtotal int64
		activeQty        int
		hasAnyBuyLater   bool
	)

	for _, line := range allLines {
		idx, exists := shopIdx[line.shopIDStr]
		if !exists {
			idx = len(shops)
			shopIdx[line.shopIDStr] = idx
			shopOrder = append(shopOrder, line.shopIDStr)
			shops = append(shops, CartShop{
				ShopID:   line.shopID,
				ShopName: strings.TrimSpace(line.shop.ShopName),
				ShopURL:  strings.TrimSpace(line.shop.ShopURL),
				Items:    []CartItem{},
			})
		}
		ci := mapCartItem(line)
		if line.item.IsBuyLater {
			hasAnyBuyLater = true
			shopHasBuyLater[line.shopIDStr] = true
			shops[idx].BuyLaterItems = append(shops[idx].BuyLaterItems, ci)
			continue
		}
		shops[idx].Items = append(shops[idx].Items, ci)
		if ci.Quantity > 0 {
			activeQty += ci.Quantity
			shopActiveQty[line.shopIDStr] += ci.Quantity
		}
		if ci.PriceYen > 0 && ci.Quantity > 0 {
			lineTotal := ci.PriceYen * int64(ci.Quantity)
			computedSubtotal += lineTotal
			shopComputedSubtotal[line.shopIDStr] += lineTotal
		}
	}

	for _, sid := range shopOrder {
		idx := shopIdx[sid]
		if state != nil {
			if sub, ok := state.ShopItemSubtotals[sid]; ok && canTrustSubtotal(sub, shopActiveQty[sid], shopComputedSubtotal[sid], shopHasBuyLater[sid]) {
				shops[idx].SubtotalYen = int64(sub.ItemTotalPrice)
				continue
			}
		}
		shops[idx].SubtotalYen = shopComputedSubtotal[sid]
	}

	var subtotal int64
	if activeQty > 0 || computedSubtotal > 0 {
		if state != nil && len(state.ShopItemSubtotals) > 0 {
			if sumSub, ok := state.ShopItemSubtotals["SUM"]; ok && canTrustSubtotal(sumSub, activeQty, computedSubtotal, hasAnyBuyLater) {
				subtotal = int64(sumSub.ItemTotalPrice)
			} else {
				for _, sid := range shopOrder {
					subtotal += shops[shopIdx[sid]].SubtotalYen
				}
			}
		}
		if subtotal == 0 {
			subtotal = computedSubtotal
		}
	}

	return &Cart{
		Shops:         shops,
		SubtotalYen:   subtotal,
		TotalQuantity: activeQty,
	}
}

func mapCartItem(line activeCartLine) CartItem {
	item := line.item
	var selected map[string]string
	if len(item.Skus) > 0 {
		selected = make(map[string]string, len(item.Skus))
		for _, sku := range item.Skus {
			if axis := strings.TrimSpace(sku.AxisName); axis != "" {
				selected[axis] = strings.TrimSpace(sku.AxisChoiceName)
			}
		}
	}
	return CartItem{
		LineID:          line.orderLineID,
		ShopID:          line.shopID,
		ShopName:        strings.TrimSpace(line.shop.ShopName),
		ShopURL:         strings.TrimSpace(line.shop.ShopURL),
		ItemID:          line.itemID,
		VariantID:       line.variantID,
		Title:           strings.TrimSpace(item.ItemName),
		URL:             strings.TrimSpace(item.ItemURL),
		ImageURL:        strings.TrimSpace(item.ImageURL),
		PriceYen:        int64(item.Price),
		Quantity:        int(item.Quantity),
		QuantityLimit:   int(item.QuantityLimit),
		SelectedVariant: selected,
		BuyLater:        item.IsBuyLater,
	}
}

func canTrustSubtotal(sub web.ShopItemSubtotal, expectedQty int, computed int64, hasBuyLater bool) bool {
	if sub.ItemTotalPrice <= 0 || (sub.ItemTotalCount != 0 && int(sub.ItemTotalCount) != expectedQty) {
		return false
	}
	if hasBuyLater {
		return (int(sub.ItemTotalCount) == expectedQty && expectedQty > 0) || int64(sub.ItemTotalPrice) == computed
	}
	return true
}

func extractVariantIDFromURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(u.Query().Get("variantId"))
}

func computeCartItemsHash(items []CartItem) string {
	tuples := make([]string, 0, len(items))
	for _, it := range items {
		tuples = append(tuples, fmt.Sprintf("%d\x00%d\x00%s\x00%d\x00%d",
			it.ShopID, it.ItemID, it.VariantID, it.Quantity, it.PriceYen))
	}
	slices.Sort(tuples)
	sum := sha256.Sum256([]byte(strings.Join(tuples, "\n")))
	return hex.EncodeToString(sum[:])
}

func containsAny(s string, substrs ...string) bool {
	for _, sub := range substrs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
