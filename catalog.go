package rakuten

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/nsigel/rakuten/internal/mobile"
	"github.com/nsigel/rakuten/internal/web"
)

const (
	defaultSearchPageSize = 30
	maxSearchPageSize     = 60
	maxSearchPage         = 1000
	defaultReviewPageSize = 20
	maxReviewPageSize     = 30
	maxReviewPage         = 100
)

// ItemRef identifies a Rakuten Ichiba item and an optional variant.
type ItemRef struct {
	ShopID    int64  `json:"shopId"`
	ItemID    int64  `json:"itemId"`
	VariantID string `json:"variantId,omitempty"`
}

// String formats ref as "<shopId>:<itemId>" or "<shopId>:<itemId>@<variantId>".
func (r ItemRef) String() string {
	base := strconv.FormatInt(r.ShopID, 10) + ":" + strconv.FormatInt(r.ItemID, 10)
	if r.VariantID == "" {
		return base
	}
	return base + "@" + r.VariantID
}

// ParseItemRef parses "<shopId>:<itemId>" or "<shopId>:<itemId>@<variantId>".
func ParseItemRef(raw string) (ItemRef, error) {
	if raw == "" {
		return ItemRef{}, errf(ErrInvalidInput, "item reference is required")
	}

	base, variantID, hasVariant := strings.Cut(raw, "@")
	if hasVariant && !isValidVariantID(variantID) {
		return ItemRef{}, errf(ErrInvalidInput, "invalid variant ID in %q", raw)
	}

	shopStr, itemStr, hasColon := strings.Cut(base, ":")
	if !hasColon || strings.Contains(itemStr, ":") {
		return ItemRef{}, errf(ErrInvalidInput, "invalid item reference %q", raw)
	}

	shopID, ok := parsePositiveInt64(shopStr)
	if !ok {
		return ItemRef{}, errf(ErrInvalidInput, "invalid shop ID in %q", raw)
	}
	itemID, ok := parsePositiveInt64(itemStr)
	if !ok {
		return ItemRef{}, errf(ErrInvalidInput, "invalid item ID in %q", raw)
	}

	return ItemRef{ShopID: shopID, ItemID: itemID, VariantID: variantID}, nil
}

// AvailabilityStatus reports whether an item or variant can be purchased.
type AvailabilityStatus string

const (
	AvailabilityInStock     AvailabilityStatus = "in_stock"
	AvailabilityOutOfStock  AvailabilityStatus = "out_of_stock"
	AvailabilityPreorder    AvailabilityStatus = "preorder"
	AvailabilityUnavailable AvailabilityStatus = "unavailable"
)

// Shop identifies a merchant on Rakuten Ichiba.
type Shop struct {
	ID       int64  `json:"id"`
	Code     string `json:"code,omitempty"`
	URLCode  string `json:"urlCode,omitempty"`
	Name     string `json:"name,omitempty"`
	URL      string `json:"url,omitempty"`
	Is39Shop bool   `json:"is39Shop,omitempty"`
}

// Rating holds aggregate review statistics.
type Rating struct {
	Average float64 `json:"average"`
	Count   int     `json:"count"`
}

// --- Search ---

// SearchSort orders search results.
type SearchSort string

const (
	SortRelevance         SearchSort = "relevance"
	SortPriceAsc          SearchSort = "price_asc"
	SortPriceDesc         SearchSort = "price_desc"
	SortPricePlusShipping SearchSort = "price_shipping"
	SortRating            SearchSort = "rating"
	SortReviewCount       SearchSort = "reviews"
	SortNewest            SearchSort = "newest"
)

// SearchParams configures a product search. Zero numeric fields are unset.
type SearchParams struct {
	Query           string
	Category        string
	Page            int
	PageSize        int
	Sort            SearchSort
	MinPriceYen     int64
	MaxPriceYen     int64
	MinRating       float64
	FreeShipping    bool
	IncludeSoldOut  bool
	SuperDeal       bool
	ShopID          int64
	ShopCode        string
	Region          string
	Condition       string // "new" or "used"
	ExcludedKeyword string
}

// SearchResult is a page of search matches and available facets.
type SearchResult struct {
	Items          []SearchItem `json:"items"`
	Total          int          `json:"total"`
	EffectiveTotal int          `json:"effectiveTotal"`
	Page           int          `json:"page"`
	HasMore        bool         `json:"hasMore"`
	Facets         []Facet      `json:"facets,omitempty"`
}

// SearchItem is a condensed product record returned in search results.
type SearchItem struct {
	ShopID        int64               `json:"shopId"`
	ItemID        int64               `json:"itemId"`
	VariantID     string              `json:"variantId,omitempty"`
	Title         string              `json:"title"`
	Brand         string              `json:"brand,omitempty"`
	PriceYen      int64               `json:"priceYen"`
	URL           string              `json:"url"`
	ProductURL    string              `json:"productUrl,omitempty"`
	ImageURL      string              `json:"imageUrl,omitempty"`
	Rating        *Rating             `json:"rating,omitempty"`
	Points        int64               `json:"points,omitempty"`
	Shipping      *SearchShippingInfo `json:"shipping,omitempty"`
	Shop          *Shop               `json:"shop,omitempty"`
	Availability  AvailabilityStatus  `json:"availability"`
	Shop39        bool                `json:"shop39,omitempty"`
	SuperDeal     bool                `json:"superDeal,omitempty"`
	Used          bool                `json:"used,omitempty"`
	UsedCondition string              `json:"usedCondition,omitempty"`
	Sponsored     bool                `json:"sponsored,omitempty"`
}

func (i SearchItem) Ref() ItemRef {
	return ItemRef{ShopID: i.ShopID, ItemID: i.ItemID, VariantID: i.VariantID}
}

// SearchShippingInfo holds shipping fee and delivery estimate on a search card.
type SearchShippingInfo struct {
	FeeYen              *int64 `json:"feeYen,omitempty"`
	EstimateDeliveryDay string `json:"estimateDeliveryDay,omitempty"`
}

// Facet is a filterable search facet.
type Facet struct {
	Name    string        `json:"name"`
	Key     string        `json:"key"`
	Options []FacetOption `json:"options"`
}

// FacetOption is a selectable value inside a Facet.
type FacetOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Count int    `json:"count,omitempty"`
}

var resizableImageReplacer = strings.NewReplacer(
	"${width}x${height}", "400x400",
	"${width}", "400",
	"${height}", "400",
)

// Search queries Rakuten Ichiba products.
func (c *Client) Search(ctx context.Context, p SearchParams) (*SearchResult, error) {
	q := strings.TrimSpace(p.Query)
	cat := strings.TrimSpace(p.Category)
	shopCode := strings.TrimSpace(p.ShopCode)
	if q == "" && cat == "" && p.ShopID <= 0 && shopCode == "" {
		return nil, errf(ErrInvalidInput, "search query, category, or shop is required")
	}
	if p.MinPriceYen < 0 || p.MaxPriceYen < 0 {
		return nil, errf(ErrInvalidInput, "price bounds must be non-negative")
	}
	if p.MinPriceYen > 0 && p.MaxPriceYen > 0 && p.MinPriceYen > p.MaxPriceYen {
		return nil, errf(ErrInvalidInput, "minimum price cannot exceed maximum price")
	}
	if math.IsNaN(p.MinRating) || math.IsInf(p.MinRating, 0) || p.MinRating < 0 || p.MinRating > 5 {
		return nil, errf(ErrInvalidInput, "minimum rating must be between 0 and 5")
	}
	if err := validatePagination(p.Page, p.PageSize, maxSearchPage); err != nil {
		return nil, err
	}

	sortWire, err := mapSearchSortWire(p.Sort)
	if err != nil {
		return nil, err
	}

	page := max(p.Page, 1)
	pageSize := clampPageSize(p.PageSize, defaultSearchPageSize, maxSearchPageSize)
	offset := (page - 1) * pageSize

	params := map[string]any{
		"config": mobile.SearchConfig,
		"lang":   "ja",
		"v":      4,
		"offset": offset,
		"items":  pageSize,
		"sort":   sortWire,
	}
	if q != "" {
		params["query"] = q
	}
	if p.MinPriceYen > 0 {
		params["priceMin"] = p.MinPriceYen
	}
	if p.MaxPriceYen > 0 {
		params["priceMax"] = p.MaxPriceYen
	}
	if p.MinRating > 0 {
		params["review"] = strconv.FormatFloat(p.MinRating, 'f', -1, 64)
	}
	if cat != "" {
		params["category"] = cat
	}
	if p.ShopID > 0 {
		params["shopId"] = strconv.FormatInt(p.ShopID, 10)
	}
	if shopCode != "" {
		params["shopCode"] = shopCode
	}
	if v := strings.TrimSpace(p.Region); v != "" {
		params["region"] = v
	}
	if v := strings.TrimSpace(p.Condition); v != "" {
		params["condition"] = v
	}
	if v := strings.TrimSpace(p.ExcludedKeyword); v != "" {
		params["excludedKeyword"] = v
	}

	var tokens []string
	if p.FreeShipping {
		tokens = append(tokens, "free_shipping")
	}
	if p.IncludeSoldOut {
		tokens = append(tokens, "out_of_stock")
	}
	if p.SuperDeal {
		tokens = append(tokens, "super_deal")
	}
	if len(tokens) > 0 {
		params["filters"] = strings.Join(tokens, ",")
	}

	var resp mobile.SearchResponse
	req := mobile.EnvelopeRequest{
		Features: map[string]mobile.FeatureRequest{
			mobile.SearchFeature: {Params: params},
		},
	}
	if err := c.doMobileGuest(ctx, mobile.SearchPath, req, mobile.SearchFeature, &resp); err != nil {
		return nil, err
	}

	searchMod, facets, err := extractSearchModules(resp.Modules)
	if err != nil {
		return nil, err
	}

	var rawItems []mobile.SearchItemWire
	var numFound, effectiveTotal int
	if searchMod != nil {
		rawItems = searchMod.Items
		if searchMod.Pagination != nil {
			numFound = searchMod.Pagination.NumFound
		}
		effectiveTotal = effectiveSearchTotal(searchMod.Pagination)
	}

	items := make([]SearchItem, 0, min(len(rawItems), pageSize))
	for _, item := range rawItems {
		if len(items) >= pageSize {
			break
		}
		if mapped, ok := mapSearchItem(item); ok {
			items = append(items, mapped)
		}
	}

	total := numFound
	if total <= 0 {
		total = len(items)
	}
	consumed := min(countOrganicItems(rawItems), pageSize)
	hasMore := consumed > 0 && offset+consumed < effectiveTotal

	return &SearchResult{
		Items:          items,
		Total:          total,
		EffectiveTotal: effectiveTotal,
		Page:           page,
		HasMore:        hasMore,
		Facets:         facets,
	}, nil
}

func mapSearchSortWire(sort SearchSort) (string, error) {
	switch sort {
	case "", SortRelevance:
		return "relevancy", nil
	case SortPriceAsc:
		return "price_low_to_high", nil
	case SortPriceDesc:
		return "price_high_to_low", nil
	case SortPricePlusShipping:
		return "price_plus_shippingfee_low_to_high_all", nil
	case SortRating:
		return "review_score", nil
	case SortReviewCount:
		return "review_count", nil
	case SortNewest:
		return "newest", nil
	default:
		return "", errf(ErrInvalidInput, "unsupported sort %q", sort)
	}
}

func effectiveSearchTotal(p *mobile.SearchPagination) int {
	if p == nil || p.NumFound <= 0 {
		return 0
	}
	if p.Subset > 0 {
		return min(p.NumFound, p.Subset)
	}
	return p.NumFound
}

func countOrganicItems(items []mobile.SearchItemWire) int {
	n := 0
	for _, item := range items {
		if !isSearchItemSponsored(item.ItemOptions) {
			n++
		}
	}
	return n
}

func hasModuleError(raw json.RawMessage) bool {
	trimmed, ok := mobile.TrimJSONValue(raw)
	if !ok || bytes.Equal(trimmed, []byte(`""`)) || bytes.Equal(trimmed, []byte("{}")) || bytes.Equal(trimmed, []byte("false")) {
		return false
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return strings.TrimSpace(s) != ""
	}
	return true
}

func extractSearchModules(modules []mobile.SearchModule) (*mobile.SearchModuleData, []Facet, error) {
	var searchMod *mobile.SearchModuleData
	var facets []Facet
	addFacet := func(f Facet) {
		if f.Key == "" || len(f.Options) == 0 {
			return
		}
		if slices.ContainsFunc(facets, func(existing Facet) bool { return existing.Key == f.Key }) {
			return
		}
		facets = append(facets, f)
	}

	for _, mod := range modules {
		if mod.ID == "ichiba_search" && hasModuleError(mod.Error) {
			return nil, nil, errf(nil, "search failed")
		}
		if mod.ID == "ichiba_filters_recommended" {
			continue
		}
		trimmed, ok := mobile.TrimJSONValue(mod.Data)
		if !ok {
			continue
		}

		switch {
		case mod.ID == "ichiba_search":
			var data mobile.SearchModuleData
			if err := json.Unmarshal(trimmed, &data); err != nil {
				return nil, nil, errf(nil, "invalid search response")
			}
			if hasModuleError(data.Error) {
				return nil, nil, errf(nil, "search failed")
			}
			searchMod = &data

		case mod.ID == "genre_tree" || mod.Type == "genre_tree":
			var data struct {
				ParentCategory *struct {
					Children []struct {
						ID    int64  `json:"id"`
						Name  string `json:"name"`
						Count int    `json:"count"`
					} `json:"children"`
				} `json:"parentCategory"`
			}
			if json.Unmarshal(trimmed, &data) == nil && data.ParentCategory != nil && len(data.ParentCategory.Children) > 0 {
				opts := make([]FacetOption, 0, len(data.ParentCategory.Children))
				for _, child := range data.ParentCategory.Children {
					if child.ID <= 0 || child.Name == "" {
						continue
					}
					opts = append(opts, FacetOption{Value: strconv.FormatInt(child.ID, 10), Label: child.Name, Count: child.Count})
				}
				addFacet(Facet{Name: "Category", Key: "category", Options: opts})
			}

		case mod.ID == "brand_filter" || mod.Type == "brand_filter":
			var data struct {
				BrandName string            `json:"brandName"`
				BrandTags []string          `json:"brandTags"`
				Labels    map[string]string `json:"labels"`
			}
			if json.Unmarshal(trimmed, &data) == nil && len(data.BrandTags) > 0 {
				name := cmp.Or(strings.TrimSpace(data.Labels["banner.filter.title"]), "Brand")
				label := cmp.Or(strings.TrimSpace(data.BrandName), name)
				addFacet(Facet{
					Name:    name,
					Key:     "brand_tags",
					Options: []FacetOption{{Value: strings.Join(data.BrandTags, ","), Label: label}},
				})
			}

		case mod.Type == "ichiba_filters" || mod.ID == "ichiba_filters":
			var data struct {
				Title   string `json:"title"`
				Filters []struct {
					ID      string `json:"id"`
					Title   string `json:"title"`
					Options []struct {
						Param string `json:"param"`
						Title string `json:"title"`
						Value string `json:"value"`
					} `json:"options"`
				} `json:"filters"`
			}
			if json.Unmarshal(trimmed, &data) != nil {
				continue
			}
			for _, grp := range data.Filters {
				opts := make([]FacetOption, 0, len(grp.Options))
				key := grp.ID
				for _, o := range grp.Options {
					val := strings.TrimSpace(o.Value)
					if val == "" {
						continue
					}
					if o.Param != "" && key == grp.ID {
						key = o.Param
					}
					opts = append(opts, FacetOption{Value: val, Label: cmp.Or(strings.TrimSpace(o.Title), val)})
				}
				if len(opts) > 0 {
					addFacet(Facet{Name: cmp.Or(strings.TrimSpace(grp.Title), strings.TrimSpace(data.Title), key), Key: key, Options: opts})
				}
			}
		}
	}

	return searchMod, facets, nil
}

func extractShopAndItemID(item mobile.SearchItemWire) (shopID, itemID int64, ok bool) {
	if item.Shop != nil {
		shopID = item.Shop.ID
		if shopID <= 0 && item.Shop.Code != "" {
			if parsed, valid := parsePositiveInt64(strings.TrimSpace(item.Shop.Code)); valid {
				shopID = parsed
			}
		}
	}
	if parsed, valid := parsePositiveInt64(strings.TrimSpace(item.Code)); valid {
		itemID = parsed
	}
	return shopID, itemID, shopID > 0 && itemID > 0
}

func mapSearchItem(item mobile.SearchItemWire) (SearchItem, bool) {
	shopID, itemID, ok := extractShopAndItemID(item)
	if !ok {
		return SearchItem{}, false
	}

	var imageURL string
	for _, img := range item.Images {
		if imageURL = cmp.Or(strings.TrimSpace(img.URL), resolveResizableImageURL(img.ResizableURL)); imageURL != "" {
			break
		}
	}

	var rating *Rating
	if item.Review != nil && (item.Review.NumReviews > 0 || item.Review.Score > 0) {
		rating = &Rating{Average: item.Review.Score, Count: item.Review.NumReviews}
	}

	var points int64
	if item.Point != nil && item.Point.Count > 0 {
		points = item.Point.Count
	}

	var shipping *SearchShippingInfo
	if item.Shipping != nil {
		desc := strings.TrimSpace(item.Shipping.EstimateDeliveryDay)
		if item.Shipping.Price != nil || desc != "" {
			var fee *int64
			if item.Shipping.Price != nil {
				v := *item.Shipping.Price
				fee = &v
			}
			shipping = &SearchShippingInfo{FeeYen: fee, EstimateDeliveryDay: desc}
		}
	}

	sponsored := isSearchItemSponsored(item.ItemOptions)

	var shop *Shop
	if item.Shop != nil {
		shopURL := strings.TrimSpace(item.Shop.URL)
		urlCode := strings.Trim(strings.TrimSpace(item.Shop.URLCode), "/")
		if urlCode != "" && (shopURL == "" || sponsored) {
			shopURL = "https://www.rakuten.co.jp/" + urlCode + "/"
		}
		shop = &Shop{
			ID:       shopID,
			Code:     strings.TrimSpace(item.Shop.Code),
			URLCode:  urlCode,
			Name:     strings.TrimSpace(item.Shop.Name),
			URL:      shopURL,
			Is39Shop: item.ItemOptions != nil && item.ItemOptions.Shop39,
		}
	}

	avail := AvailabilityInStock
	if item.IsSoldOut {
		avail = AvailabilityOutOfStock
	} else if item.ItemOptions != nil && item.ItemOptions.PreOrder {
		avail = AvailabilityPreorder
	}

	out := SearchItem{
		ShopID:       shopID,
		ItemID:       itemID,
		VariantID:    strings.TrimSpace(item.VariantID),
		Title:        strings.TrimSpace(item.Name),
		Brand:        extractSearchBrand(item.Brand),
		PriceYen:     item.Price,
		URL:          cmp.Or(strings.TrimSpace(item.OriginalItemURL), strings.TrimSpace(item.URL)),
		ProductURL:   strings.TrimSpace(item.ProductURL),
		ImageURL:     imageURL,
		Rating:       rating,
		Points:       points,
		Shipping:     shipping,
		Shop:         shop,
		Availability: avail,
		Sponsored:    sponsored,
	}
	if item.ItemOptions != nil {
		out.Shop39 = item.ItemOptions.Shop39
		out.SuperDeal = item.ItemOptions.SuperDeal
		out.Used = item.ItemOptions.Used
		out.UsedCondition = strings.TrimSpace(item.ItemOptions.UsedCondition)
	}
	return out, true
}

func resolveResizableImageURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return ""
	}
	return resizableImageReplacer.Replace(u)
}

func isSearchItemSponsored(opts *mobile.SearchItemOptions) bool {
	if opts == nil {
		return false
	}
	_, ok := mobile.TrimJSONValue(opts.CPC)
	return ok
}

func extractSearchBrand(raw json.RawMessage) string {
	trimmed, ok := mobile.TrimJSONValue(raw)
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return strings.TrimSpace(s)
	}
	var obj struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(trimmed, &obj) == nil {
		return strings.TrimSpace(obj.Name)
	}
	return ""
}

// --- Item ---

// Item is the full record for a Rakuten Ichiba product, including shop info,
// shipping info, and variants.
type Item struct {
	ShopID               int64              `json:"shopId"`
	ItemID               int64              `json:"itemId"`
	ItemCode             string             `json:"itemCode,omitempty"`
	ManageNumber         string             `json:"manageNumber,omitempty"`
	Title                string             `json:"title"`
	URL                  string             `json:"url"`
	CategoryID           string             `json:"categoryId,omitempty"`
	Description          string             `json:"description,omitempty"`
	DescriptionHTML      string             `json:"descriptionHtml,omitempty"`
	SalesDescription     string             `json:"salesDescription,omitempty"`
	SalesDescriptionHTML string             `json:"salesDescriptionHtml,omitempty"`
	Availability         AvailabilityStatus `json:"availability"`
	Images               []string           `json:"images,omitempty"`
	MinPriceYen          int64              `json:"minPriceYen,omitempty"`
	Points               int64              `json:"points,omitempty"`
	FreeShipping         bool               `json:"freeShipping"`
	ShippingFeeYen       *int64             `json:"shippingFeeYen,omitempty"`
	DeliveryCaption      string             `json:"deliveryCaption,omitempty"`
	Rating               *Rating            `json:"rating,omitempty"`
	Shop                 *Shop              `json:"shop,omitempty"`
	VariantSelectors     []VariantSelector  `json:"variantSelectors,omitempty"`
	Variants             []Variant          `json:"variants,omitempty"`
}

func (it *Item) Ref() ItemRef {
	return ItemRef{ShopID: it.ShopID, ItemID: it.ItemID}
}

// VariantSelector describes a single variation axis (such as Color or Size).
type VariantSelector struct {
	Key    string                 `json:"key"`
	Label  string                 `json:"label"`
	Values []VariantSelectorValue `json:"values"`
}

// VariantSelectorValue is one selectable option on a VariantSelector axis.
type VariantSelectorValue struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// Variant is a single purchasable SKU belonging to an Item.
type Variant struct {
	ID              string             `json:"id"`
	PriceYen        int64              `json:"priceYen,omitempty"`
	Quantity        *int               `json:"quantity,omitempty"`
	Availability    AvailabilityStatus `json:"availability"`
	Images          []string           `json:"images,omitempty"`
	SelectorValues  map[string]string  `json:"selectorValues,omitempty"`
	JAN             string             `json:"jan,omitempty"`
	Brand           string             `json:"brand,omitempty"`
	Attributes      []ItemAttribute    `json:"attributes,omitempty"`
	FreeShipping    bool               `json:"freeShipping"`
	ShippingFeeYen  *int64             `json:"shippingFeeYen,omitempty"`
	DeliveryCaption string             `json:"deliveryCaption,omitempty"`
}

// Available reports whether this variant can currently be ordered.
func (v Variant) Available() bool {
	return v.Availability == AvailabilityInStock || v.Availability == AvailabilityPreorder
}

// ItemAttribute is a structured product specification on a variant.
type ItemAttribute struct {
	Name   string   `json:"name"`
	Values []string `json:"values"`
	Unit   string   `json:"unit,omitempty"`
}

// SelectVariant returns the variant matching id, or DefaultVariant when id is
// empty. Returns ErrNotFound if id does not match any variant.
func (it *Item) SelectVariant(id string) (*Variant, error) {
	if it == nil {
		return nil, nil
	}
	if id != "" {
		for i := range it.Variants {
			if it.Variants[i].ID == id {
				return &it.Variants[i], nil
			}
		}
		return nil, errf(ErrNotFound, "variant %q not found", id)
	}
	return it.DefaultVariant(), nil
}

// DefaultVariant returns the first available variant, falling back to the
// first variant if all are sold out.
func (it *Item) DefaultVariant() *Variant {
	if it == nil || len(it.Variants) == 0 {
		return nil
	}
	for i := range it.Variants {
		if it.Variants[i].Available() {
			return &it.Variants[i]
		}
	}
	return &it.Variants[0]
}

// Item fetches full product details and variants for ref.
func (c *Client) Item(ctx context.Context, ref ItemRef) (*Item, error) {
	if ref.ShopID <= 0 || ref.ItemID <= 0 {
		return nil, errf(ErrInvalidInput, "valid shop ID and item ID are required")
	}
	screen, err := c.fetchItemScreen(ctx, ref.ShopID, ref.ItemID)
	if err != nil {
		return nil, err
	}
	return mapItemScreen(ref.ShopID, ref.ItemID, screen), nil
}

func (c *Client) fetchItemScreen(ctx context.Context, shopID, itemID int64) (*mobile.ItemScreenData, error) {
	req := mobile.EnvelopeRequest{
		Common: mobile.Common{
			Params: map[string]any{
				"shopId":     shopID,
				"itemId":     itemID,
				"locale":     "ja-JP",
				"deviceType": "sp",
			},
		},
		Features: map[string]mobile.FeatureRequest{
			"itemInfo":     {},
			"shopInfo":     {},
			"shippingInfo": {},
		},
	}

	env, err := c.doMobileGuestEnvelope(ctx, mobile.ItemScreenPath, req)
	if err != nil {
		return nil, err
	}

	var out mobile.ItemScreenData
	if err := wrapErr(mobile.DecodeFeature(env, "itemInfo", false, &out.Item)); err != nil {
		return nil, err
	}

	var shopInfo mobile.ShopInfoWire
	if mobile.DecodeFeature(env, "shopInfo", false, &shopInfo) == nil {
		out.Shop = &shopInfo
	}
	var shipInfo mobile.ShippingInfoWire
	if mobile.DecodeFeature(env, "shippingInfo", false, &shipInfo) == nil {
		out.Shipping = &shipInfo
	}
	return &out, nil
}

func mapItemScreen(shopID, itemID int64, screen *mobile.ItemScreenData) *Item {
	raw := screen.Item
	lookup := newSelectorLookup(raw.VariantSelectors)

	selectors := make([]VariantSelector, len(raw.VariantSelectors))
	for i, sel := range raw.VariantSelectors {
		vals := make([]VariantSelectorValue, len(sel.Values))
		for j, sv := range sel.Values {
			vals[j] = VariantSelectorValue{Key: sv.Value, Label: selectorValueDisplayName(sv)}
		}
		selectors[i] = VariantSelector{Key: sel.Key, Label: selectorDisplayName(sel), Values: vals}
	}

	variants := make([]Variant, len(raw.Variants))
	for i := range raw.Variants {
		vw := &raw.Variants[i]
		yen, _ := variantPriceYen(vw, raw)
		brand, attrs := extractVariantBrandAndAttrs(vw)

		var shipFee *int64
		if fee, ok := itemShippingFeeYen(raw, vw, screen.Shipping); ok {
			shipFee = &fee
		}

		variants[i] = Variant{
			ID:              strings.TrimSpace(vw.SkuID),
			PriceYen:        yen,
			Quantity:        vw.Quantity,
			Availability:    mapVariantAvailability(raw, vw),
			Images:          cleanStrings(vw.Images),
			SelectorValues:  lookup.mapValues(vw.SelectorValues),
			JAN:             variantJAN(vw),
			Brand:           brand,
			Attributes:      attrs,
			FreeShipping:    isItemFreeShipping(raw, vw, screen.Shipping),
			ShippingFeeYen:  shipFee,
			DeliveryCaption: itemDeliveryCaption(vw, screen.Shipping),
		}
	}

	var rating *Rating
	if raw.Review != nil && (raw.Review.Count > 0 || raw.Review.Average > 0) {
		rating = &Rating{Average: raw.Review.Average, Count: raw.Review.Count}
	}

	var shop *Shop
	if screen.Shop != nil {
		sid := screen.Shop.ShopID
		if sid <= 0 {
			sid = shopID
		}
		shop = &Shop{
			ID:       sid,
			Name:     strings.TrimSpace(screen.Shop.ShopName),
			URL:      strings.TrimSpace(screen.Shop.ShopURL),
			Is39Shop: screen.Shop.Is39Shop,
		}
	}

	var minPrice int64
	if raw.DisplayPrice != nil && raw.DisplayPrice.Standard != nil && raw.DisplayPrice.Standard.MinimumPrice != nil &&
		isValidPositiveFloat(*raw.DisplayPrice.Standard.MinimumPrice) {
		minPrice = int64(math.Round(*raw.DisplayPrice.Standard.MinimumPrice))
	} else if len(variants) > 0 {
		minPrice = variants[0].PriceYen
	}

	var topShipFee *int64
	if fee, ok := itemShippingFeeYen(raw, nil, screen.Shipping); ok {
		topShipFee = &fee
	}

	out := &Item{
		ShopID:               shopID,
		ItemID:               itemID,
		ItemCode:             strings.TrimSpace(raw.ItemCode),
		ManageNumber:         strings.TrimSpace(raw.ManageNumber),
		Title:                strings.TrimSpace(raw.Title),
		URL:                  strings.TrimSpace(raw.ItemURL),
		CategoryID:           strings.TrimSpace(raw.RCategoryID),
		Description:          web.StripHTML(raw.ProductDescription),
		DescriptionHTML:      raw.ProductDescription,
		SalesDescription:     web.StripHTML(raw.SalesDescription),
		SalesDescriptionHTML: raw.SalesDescription,
		Images:               cleanStrings(raw.Images),
		MinPriceYen:          minPrice,
		Points:               itemPoints(raw),
		FreeShipping:         isItemFreeShipping(raw, nil, screen.Shipping),
		ShippingFeeYen:       topShipFee,
		DeliveryCaption:      itemDeliveryCaption(nil, screen.Shipping),
		Rating:               rating,
		Shop:                 shop,
		VariantSelectors:     selectors,
		Variants:             variants,
	}

	if def := out.DefaultVariant(); def != nil {
		out.Availability = def.Availability
	} else {
		out.Availability = mapVariantAvailability(raw, nil)
	}
	return out
}

func itemAvailabilityBlock(item mobile.ItemInfoWire) (AvailabilityStatus, bool) {
	if item.Availability == nil {
		return "", false
	}
	switch *item.Availability {
	case 0:
		return AvailabilityUnavailable, true
	case 2, 3:
		return AvailabilityOutOfStock, true
	default:
		return "", false
	}
}

func variantInStock(inventoryType int, v *mobile.ItemVariantWire) bool {
	return v != nil && (inventoryType == 0 || v.Quantity == nil || *v.Quantity > 0)
}

func variantIsAvailable(item mobile.ItemInfoWire, v *mobile.ItemVariantWire) bool {
	if _, blocked := itemAvailabilityBlock(item); blocked || v == nil {
		return false
	}
	return variantInStock(item.InventoryType, v) || v.BackOrderFlag
}

func mapVariantAvailability(item mobile.ItemInfoWire, v *mobile.ItemVariantWire) AvailabilityStatus {
	if status, blocked := itemAvailabilityBlock(item); blocked {
		return status
	}
	if v == nil || variantInStock(item.InventoryType, v) {
		return AvailabilityInStock
	}
	if v.BackOrderFlag {
		return AvailabilityPreorder
	}
	return AvailabilityOutOfStock
}

func isValidPositiveFloat(f float64) bool {
	return !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0 && f < 9e18
}

func parsePositiveYen(raw string) (int64, bool) {
	s := strings.ReplaceAll(strings.TrimSpace(raw), ",", "")
	if s == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || !isValidPositiveFloat(f) {
		return 0, false
	}
	return int64(math.Round(f)), true
}

func variantPriceYen(v *mobile.ItemVariantWire, item mobile.ItemInfoWire) (int64, bool) {
	if v != nil {
		if v.TaxIncludedStandardPrice != nil && isValidPositiveFloat(*v.TaxIncludedStandardPrice) {
			return int64(math.Round(*v.TaxIncludedStandardPrice)), true
		}
		if yen, ok := parsePositiveYen(v.StandardPrice); ok {
			return yen, true
		}
	}
	if item.DisplayPrice != nil && item.DisplayPrice.Standard != nil && item.DisplayPrice.Standard.MinimumPrice != nil &&
		isValidPositiveFloat(*item.DisplayPrice.Standard.MinimumPrice) {
		return int64(math.Round(*item.DisplayPrice.Standard.MinimumPrice)), true
	}
	return 0, false
}

func itemPoints(item mobile.ItemInfoWire) int64 {
	if item.DisplayPoint == nil || item.DisplayPoint.Standard == nil || item.DisplayPoint.Standard.MinimumPointsCalculation == nil {
		return 0
	}
	val := item.DisplayPoint.Standard.MinimumPointsCalculation.Value
	if !isValidPositiveFloat(val) {
		return 0
	}
	return int64(math.Round(val))
}

func shippingEntries(ship *mobile.ShippingInfoWire) [3]*mobile.ShippingInfoEntry {
	if ship == nil {
		return [3]*mobile.ShippingInfoEntry{}
	}
	return [3]*mobile.ShippingInfoEntry{ship.Standard, ship.Base, ship.First}
}

func isItemFreeShipping(item mobile.ItemInfoWire, v *mobile.ItemVariantWire, ship *mobile.ShippingInfoWire) bool {
	if v != nil && v.Shipping != nil && v.Shipping.PostageIncluded != nil && *v.Shipping.PostageIncluded {
		return true
	}
	if item.DefaultShipping != nil && item.DefaultShipping.Standard != nil && item.DefaultShipping.Standard.IsFreeShipping {
		return true
	}
	for _, entry := range shippingEntries(ship) {
		if entry != nil && entry.PostageIncluded != nil && *entry.PostageIncluded {
			return true
		}
	}
	return false
}

func itemShippingFeeYen(item mobile.ItemInfoWire, v *mobile.ItemVariantWire, ship *mobile.ShippingInfoWire) (int64, bool) {
	if v != nil && v.Shipping != nil {
		if fee, ok := parsePositiveYen(v.Shipping.Fee); ok {
			return fee, true
		}
	}
	for _, entry := range shippingEntries(ship) {
		if entry != nil {
			if fee, ok := parsePositiveYen(entry.Fee); ok {
				return fee, true
			}
		}
	}
	if item.DefaultShipping != nil && item.DefaultShipping.Standard != nil {
		if fee, ok := parsePositiveYen(item.DefaultShipping.Standard.Fee); ok {
			return fee, true
		}
	}
	return 0, false
}

func itemDeliveryCaption(v *mobile.ItemVariantWire, ship *mobile.ShippingInfoWire) string {
	if v != nil {
		if caption := strings.TrimSpace(v.DeliveryCaption); caption != "" {
			return caption
		}
	}
	for _, entry := range shippingEntries(ship) {
		if entry != nil {
			if caption := strings.TrimSpace(entry.DeliveryCaption); caption != "" {
				return caption
			}
		}
	}
	return ""
}

func variantJAN(v *mobile.ItemVariantWire) string {
	if v == nil || v.ArticleNumber == nil {
		return ""
	}
	return strings.TrimSpace(v.ArticleNumber.Value)
}

func extractVariantBrandAndAttrs(v *mobile.ItemVariantWire) (brand string, attrs []ItemAttribute) {
	if v == nil {
		return "", nil
	}
	var fallbackBrand string
	for _, raw := range v.Attributes {
		name := strings.TrimSpace(raw.Name)
		if name == "" {
			continue
		}
		vals := cleanStrings(raw.Values)
		if len(vals) == 0 {
			continue
		}
		attrs = append(attrs, ItemAttribute{Name: name, Values: vals, Unit: strings.TrimSpace(raw.Unit)})
		switch name {
		case "ブランド名":
			brand = cmp.Or(brand, vals[0])
		case "メーカー名":
			fallbackBrand = cmp.Or(fallbackBrand, vals[0])
		}
	}
	return cmp.Or(brand, fallbackBrand), attrs
}

func cleanStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		if s := strings.TrimSpace(raw); s != "" {
			out = append(out, s)
		}
	}
	return out
}

type selectorLookup struct {
	keyToLabel map[string]string
	valToLabel map[string]map[string]string
}

func newSelectorLookup(selectors []mobile.VariantSelectorWire) selectorLookup {
	l := selectorLookup{
		keyToLabel: make(map[string]string, len(selectors)),
		valToLabel: make(map[string]map[string]string, len(selectors)),
	}
	for _, sel := range selectors {
		l.keyToLabel[sel.Key] = selectorDisplayName(sel)
		vm := make(map[string]string, len(sel.Values))
		for _, sv := range sel.Values {
			vm[sv.Value] = selectorValueDisplayName(sv)
		}
		l.valToLabel[sel.Key] = vm
	}
	return l
}

func (l selectorLookup) mapValues(vals []mobile.VariantSelectorValRef) map[string]string {
	if len(vals) == 0 {
		return nil
	}
	out := make(map[string]string, len(vals))
	for _, sv := range vals {
		if dimName := cmp.Or(l.keyToLabel[sv.Key], sv.Key); dimName != "" {
			out[dimName] = cmp.Or(l.valToLabel[sv.Key][sv.Value], sv.Value)
		}
	}
	return out
}

func selectorDisplayName(sel mobile.VariantSelectorWire) string {
	return cmp.Or(strings.TrimSpace(sel.Label), strings.TrimSpace(sel.Key))
}

func selectorValueDisplayName(sv mobile.VariantSelectorValueWire) string {
	return cmp.Or(strings.TrimSpace(sv.Label), strings.TrimSpace(sv.Value))
}

// --- Reviews ---

// ReviewSort orders product reviews.
type ReviewSort string

const (
	ReviewSortRecent  ReviewSort = "recent"
	ReviewSortHelpful ReviewSort = "helpful"
	ReviewSortRating  ReviewSort = "rating"
)

// ReviewParams configures a product review query. Zero Rating returns all stars.
type ReviewParams struct {
	Page       int
	PageSize   int
	Sort       ReviewSort
	Rating     int
	ImagesOnly bool
}

// Reviews holds aggregate review statistics and one page of reviews.
type Reviews struct {
	Summary ReviewSummary `json:"summary"`
	Reviews []Review      `json:"reviews"`
	Page    int           `json:"page"`
	HasMore bool          `json:"hasMore"`
}

// ReviewSummary holds aggregate rating totals and star counts.
type ReviewSummary struct {
	Total      int64         `json:"total"`
	PageCount  int64         `json:"pageCount,omitempty"`
	Average    float64       `json:"average"`
	StarCounts map[int]int64 `json:"starCounts,omitempty"`
}

// Review is a single customer review.
type Review struct {
	Author      string        `json:"author"`
	Title       string        `json:"title,omitempty"`
	Body        string        `json:"body"`
	Rating      int           `json:"rating"`
	Date        time.Time     `json:"date,omitempty"`
	Verified    bool          `json:"verified"`
	Helpful     int           `json:"helpful,omitempty"`
	Images      []ReviewImage `json:"images,omitempty"`
	VariantInfo string        `json:"variantInfo,omitempty"`
	ShopReply   string        `json:"shopReply,omitempty"`
	AgeDisplay  string        `json:"ageDisplay,omitempty"`
}

// ReviewImage is an image attached to a customer review.
type ReviewImage struct {
	URL          string `json:"url"`
	ThumbnailURL string `json:"thumbnailUrl,omitempty"`
	Title        string `json:"title,omitempty"`
}

// Reviews fetches customer reviews for ref.
func (c *Client) Reviews(ctx context.Context, ref ItemRef, p ReviewParams) (*Reviews, error) {
	if ref.ShopID <= 0 || ref.ItemID <= 0 {
		return nil, errf(ErrInvalidInput, "valid shop ID and item ID are required")
	}
	if p.Rating < 0 || p.Rating > 5 {
		return nil, errf(ErrInvalidInput, "review rating filter must be between 1 and 5")
	}
	if err := validatePagination(p.Page, p.PageSize, maxReviewPage); err != nil {
		return nil, err
	}

	sortWire, err := mapReviewSortWire(p.Sort)
	if err != nil {
		return nil, err
	}

	page := max(p.Page, 1)
	hits := clampPageSize(p.PageSize, defaultReviewPageSize, maxReviewPageSize)

	commonParams := map[string]any{
		"shopId":                ref.ShopID,
		"itemId":                ref.ItemID,
		"sort":                  sortWire,
		"checkDisplayCondition": true,
	}
	if p.Rating > 0 {
		commonParams["minEvaluation"] = p.Rating
		commonParams["maxEvaluation"] = p.Rating
	}

	imageFlag := 0
	if p.ImagesOnly {
		imageFlag = 1
	}

	req := mobile.EnvelopeRequest{
		Common: mobile.Common{Params: commonParams},
		Features: map[string]mobile.FeatureRequest{
			mobile.ReviewListFeature: {
				Params: map[string]any{
					"page":      page,
					"hits":      hits,
					"imageFlag": imageFlag,
				},
			},
		},
	}

	var data mobile.ReviewListData
	if err := c.doMobileGuest(ctx, mobile.ReviewListPath, req, mobile.ReviewListFeature, &data); err != nil {
		return nil, err
	}

	reviews := make([]Review, 0, len(data.Reviews))
	for _, r := range data.Reviews {
		var imgs []ReviewImage
		for _, img := range r.Images {
			if u := cmp.Or(strings.TrimSpace(img.URL), strings.TrimSpace(img.ThumbnailURL)); u != "" {
				imgs = append(imgs, ReviewImage{
					URL:          u,
					ThumbnailURL: strings.TrimSpace(img.ThumbnailURL),
					Title:        strings.TrimSpace(img.Title),
				})
			}
		}
		reviews = append(reviews, Review{
			Author:      strings.TrimSpace(r.Nickname),
			Title:       strings.TrimSpace(r.Theme),
			Body:        strings.TrimSpace(r.Body),
			Rating:      parseUserEvaluation(r.UserEvaluation),
			Date:        parseReviewDate(r.RegTime),
			Verified:    r.BuyFlag > 0,
			Helpful:     int(r.JudgementOkCount),
			Images:      imgs,
			VariantInfo: strings.TrimSpace(r.VariantInfo),
			ShopReply:   strings.TrimSpace(r.ShopReply),
			AgeDisplay:  strings.TrimSpace(r.AgeDisplay),
		})
	}

	var hasMore bool
	if len(reviews) > 0 {
		if data.Summary.PageCount > 0 {
			hasMore = int64(page) < data.Summary.PageCount
		} else {
			hasMore = int64((page-1)*hits+len(reviews)) < data.Summary.Total
		}
	}

	return &Reviews{
		Summary: buildReviewSummary(data.Summary),
		Reviews: reviews,
		Page:    page,
		HasMore: hasMore,
	}, nil
}

func mapReviewSortWire(sort ReviewSort) (string, error) {
	switch sort {
	case "", ReviewSortRecent:
		return "-regtime", nil
	case ReviewSortHelpful:
		return "-judgment", nil
	case ReviewSortRating:
		return "-evaluation", nil
	default:
		return "", errf(ErrInvalidInput, "unsupported review sort %q", sort)
	}
}

func buildReviewSummary(raw mobile.ReviewListSummary) ReviewSummary {
	summary := ReviewSummary{Total: raw.Total, PageCount: raw.PageCount}
	var counts [6]int64
	var evalTotal, weighted int64
	for _, et := range raw.EvaluationTotals {
		if et.EvaluationNumber < 1 || et.EvaluationNumber > 5 || et.Count <= 0 {
			continue
		}
		counts[et.EvaluationNumber] += et.Count
		evalTotal += et.Count
		weighted += int64(et.EvaluationNumber) * et.Count
	}
	if evalTotal > 0 {
		if summary.Total <= 0 {
			summary.Total = evalTotal
		}
		summary.Average = math.Round((float64(weighted)/float64(evalTotal))*100) / 100
		summary.StarCounts = map[int]int64{
			5: counts[5], 4: counts[4], 3: counts[3], 2: counts[2], 1: counts[1],
		}
	}
	return summary
}

func parseUserEvaluation(raw json.RawMessage) int {
	trimmed, ok := mobile.TrimJSONValue(raw)
	if !ok {
		return 0
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		trimmed = []byte(strings.TrimSpace(s))
	}
	f, err := strconv.ParseFloat(string(trimmed), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return int(math.Round(min(max(f, 0), 5)))
}

func parseReviewDate(raw string) time.Time {
	s := strings.TrimSpace(raw)
	for _, layout := range []string{
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006/01/02 15:04:05",
		"2006-01-02",
		"2006/01/02",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// --- Offers (competing shops by JAN barcode) ---

// OfferParams configures competing shop offer lookup.
type OfferParams struct {
	Condition string // "", "new", "used"
	Page      int
	PageSize  int
}

// Offers holds competing shop offers for a product.
type Offers struct {
	Offers  []Offer `json:"offers"`
	Page    int     `json:"page"`
	HasMore bool    `json:"hasMore"`
}

// Offer represents one shop's listing for a product.
type Offer struct {
	Ref             ItemRef            `json:"ref"`
	Shop            Shop               `json:"shop"`
	Used            bool               `json:"used,omitempty"`
	UsedCondition   string             `json:"usedCondition,omitempty"`
	PriceYen        int64              `json:"priceYen"`
	ShippingFeeYen  *int64             `json:"shippingFeeYen,omitempty"`
	DeliveryCaption string             `json:"deliveryCaption,omitempty"`
	Availability    AvailabilityStatus `json:"availability"`
	Points          int64              `json:"points,omitempty"`
	JAN             string             `json:"jan,omitempty"`
	URL             string             `json:"url,omitempty"`
	Primary         bool               `json:"primary,omitempty"`
}

// Offers returns competing shop offers for ref sorted by total price plus
// shipping, falling back to the item's own shop when no JAN barcode is present.
func (c *Client) Offers(ctx context.Context, ref ItemRef, p OfferParams) (*Offers, error) {
	item, err := c.Item(ctx, ref)
	if err != nil {
		return nil, err
	}
	selected, err := item.SelectVariant(ref.VariantID)
	if err != nil {
		return nil, err
	}

	page := max(p.Page, 1)
	var jan string
	if selected != nil {
		jan = selected.JAN
	}

	if jan != "" {
		sr, err := c.Search(ctx, SearchParams{
			Query:     jan,
			Page:      p.Page,
			PageSize:  p.PageSize,
			Sort:      SortPricePlusShipping,
			Condition: p.Condition,
		})
		if err != nil {
			return nil, err
		}
		if len(sr.Items) > 0 {
			type offerKey struct {
				shopID    int64
				itemID    int64
				variantID string
			}
			type seenOffer struct {
				idx       int
				sponsored bool
			}

			targetVariant := ref.VariantID
			if targetVariant == "" && selected != nil {
				targetVariant = selected.ID
			}

			offers := make([]Offer, 0, len(sr.Items))
			seen := make(map[offerKey]seenOffer, len(sr.Items))
			primaryIdx := -1
			exactFound := false

			for _, si := range sr.Items {
				if si.PriceYen <= 0 {
					continue
				}
				shop := Shop{ID: si.ShopID, Is39Shop: si.Shop39}
				if si.Shop != nil {
					shop = *si.Shop
				}
				var shipFee *int64
				var caption string
				if si.Shipping != nil {
					shipFee = si.Shipping.FeeYen
					caption = si.Shipping.EstimateDeliveryDay
				}
				offer := Offer{
					Ref:             si.Ref(),
					Shop:            shop,
					Used:            si.Used,
					UsedCondition:   si.UsedCondition,
					PriceYen:        si.PriceYen,
					ShippingFeeYen:  shipFee,
					DeliveryCaption: caption,
					Availability:    si.Availability,
					Points:          si.Points,
					JAN:             jan,
					URL:             si.URL,
				}
				key := offerKey{shopID: si.ShopID, itemID: si.ItemID, variantID: si.VariantID}
				if prev, exists := seen[key]; exists {
					if prev.sponsored && !si.Sponsored {
						offers[prev.idx] = offer
						seen[key] = seenOffer{idx: prev.idx}
					}
					continue
				}
				idx := len(offers)
				seen[key] = seenOffer{idx: idx, sponsored: si.Sponsored}
				offers = append(offers, offer)

				if !exactFound && si.ShopID == ref.ShopID && si.ItemID == ref.ItemID {
					if targetVariant != "" && si.VariantID == targetVariant {
						primaryIdx = idx
						exactFound = true
					} else if primaryIdx < 0 {
						primaryIdx = idx
					}
				}
			}
			if primaryIdx >= 0 {
				offers[primaryIdx].Primary = true
			}
			return &Offers{Offers: offers, Page: sr.Page, HasMore: sr.HasMore}, nil
		}
	}

	var offers []Offer
	if page == 1 && (p.Condition == "" || p.Condition == "new") {
		offers = []Offer{primaryOfferFromItem(ref, item, selected, jan)}
	}
	return &Offers{Offers: offers, Page: page, HasMore: false}, nil
}

func primaryOfferFromItem(ref ItemRef, item *Item, selected *Variant, jan string) Offer {
	variantID := ref.VariantID
	if variantID == "" && selected != nil {
		variantID = selected.ID
	}
	shop := Shop{ID: ref.ShopID}
	if item.Shop != nil {
		shop = *item.Shop
	}
	price := item.MinPriceYen
	freeShip := item.FreeShipping
	shipFee := item.ShippingFeeYen
	caption := item.DeliveryCaption
	avail := item.Availability
	if selected != nil {
		if selected.PriceYen > 0 {
			price = selected.PriceYen
		}
		if selected.FreeShipping {
			freeShip = true
		}
		if selected.ShippingFeeYen != nil {
			shipFee = selected.ShippingFeeYen
		}
		caption = cmp.Or(selected.DeliveryCaption, caption)
		avail = selected.Availability
	}
	if freeShip {
		zero := int64(0)
		shipFee = &zero
	}
	return Offer{
		Ref:             ItemRef{ShopID: ref.ShopID, ItemID: ref.ItemID, VariantID: variantID},
		Shop:            shop,
		PriceYen:        price,
		ShippingFeeYen:  shipFee,
		DeliveryCaption: caption,
		Availability:    avail,
		Points:          item.Points,
		JAN:             jan,
		URL:             item.URL,
		Primary:         true,
	}
}

// --- Shared small helpers ---

func validatePagination(page, pageSize, maxPage int) error {
	if page < 0 {
		return errf(ErrInvalidInput, "page must be non-negative")
	}
	if page > maxPage {
		return errf(ErrInvalidInput, "page must not exceed %d", maxPage)
	}
	if pageSize < 0 {
		return errf(ErrInvalidInput, "page size must be non-negative")
	}
	return nil
}

func clampPageSize(requested, def, maxSize int) int {
	if requested <= 0 {
		return def
	}
	return min(requested, maxSize)
}

func parsePositiveInt64(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

func isValidVariantID(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) < 0
}
