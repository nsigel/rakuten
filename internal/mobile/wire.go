package mobile

import "encoding/json"

const (
	SearchPath        = "dynamic/search/v1"
	SearchFeature     = "dynamicSearchInfo"
	SearchConfig      = "ichiba_search_android"
	ItemScreenPath    = "itemscreen/get/v16"
	ReviewListPath    = "review/list/v3"
	ReviewListFeature = "reviewListInfo"
	MemberPointsPath  = "memberpointinfo/get/v4/"
	MemberPointsFeat  = "memberPointInfo"
)

// --- Search wire types ---

type SearchResponse struct {
	Modules []SearchModule `json:"modules"`
}

type SearchModule struct {
	ID    string          `json:"id"`
	Type  string          `json:"type"`
	Data  json.RawMessage `json:"data"`
	Error json.RawMessage `json:"error,omitempty"`
}

type SearchModuleData struct {
	Pagination *SearchPagination `json:"pagination"`
	Items      []SearchItemWire  `json:"items"`
	Error      json.RawMessage   `json:"error,omitempty"`
}

type SearchPagination struct {
	NumFound int `json:"numFound"`
	Subset   int `json:"subset"`
}

type SearchItemWire struct {
	Code            string             `json:"code"`
	Name            string             `json:"name"`
	Price           int64              `json:"price"`
	OriginalItemURL string             `json:"originalItemUrl"`
	URL             string             `json:"url"`
	ProductURL      string             `json:"productUrl"`
	VariantID       string             `json:"variantId"`
	Brand           json.RawMessage    `json:"brand"`
	IsSoldOut       bool               `json:"isSoldOut"`
	Images          []SearchImage      `json:"images"`
	Review          *SearchReview      `json:"review"`
	Point           *SearchPoint       `json:"point"`
	Shipping        *SearchShipping    `json:"shipping"`
	Shop            *SearchShop        `json:"shop"`
	ItemOptions     *SearchItemOptions `json:"itemOptions"`
}

type SearchImage struct {
	URL          string `json:"url"`
	ResizableURL string `json:"resizableUrl"`
}

type SearchReview struct {
	Score      float64 `json:"score"`
	NumReviews int     `json:"numReviews"`
}

type SearchPoint struct {
	Count int64 `json:"count"`
}

type SearchShipping struct {
	Price               *int64 `json:"price"`
	EstimateDeliveryDay string `json:"estimateDeliveryDay"`
}

type SearchShop struct {
	ID      int64  `json:"id"`
	Code    string `json:"code"`
	URLCode string `json:"urlCode"`
	Name    string `json:"name"`
	URL     string `json:"url"`
}

type SearchItemOptions struct {
	Shop39        bool            `json:"shop39"`
	Used          bool            `json:"used"`
	UsedCondition string          `json:"usedCondition"`
	SuperDeal     bool            `json:"superDeal"`
	PreOrder      bool            `json:"preOrder"`
	CPC           json.RawMessage `json:"cpc"`
}

// --- ItemScreen wire types ---

type ItemScreenData struct {
	Item     ItemInfoWire
	Shop     *ShopInfoWire
	Shipping *ShippingInfoWire
}

type ItemInfoWire struct {
	ItemCode           string   `json:"itemCode"`
	ManageNumber       string   `json:"manageNumber"`
	Title              string   `json:"title"`
	ItemURL            string   `json:"itemUrl"`
	ProductDescription string   `json:"productDescription"`
	SalesDescription   string   `json:"salesDescription"`
	Availability       *int     `json:"availability,omitempty"`
	InventoryType      int      `json:"inventoryType"`
	RCategoryID        string   `json:"rCategoryId"`
	Images             []string `json:"images"`
	DisplayPrice       *struct {
		Standard *struct {
			MinimumPrice *float64 `json:"minimumPrice,omitempty"`
		} `json:"standard,omitempty"`
	} `json:"displayPrice,omitempty"`
	DisplayPoint *struct {
		Standard *struct {
			MinimumPointsCalculation *struct {
				Value float64 `json:"value"`
			} `json:"minimumPointsCalculation,omitempty"`
		} `json:"standard,omitempty"`
	} `json:"displayPoint,omitempty"`
	DefaultShipping *struct {
		Standard *struct {
			IsFreeShipping bool   `json:"isFreeShipping"`
			Fee            string `json:"fee,omitempty"`
		} `json:"standard,omitempty"`
	} `json:"defaultShipping,omitempty"`
	Review *struct {
		Average float64 `json:"average"`
		Count   int     `json:"count"`
	} `json:"review,omitempty"`
	VariantSelectors []VariantSelectorWire `json:"variantSelectors,omitempty"`
	Variants         []ItemVariantWire     `json:"variants,omitempty"`
}

type VariantSelectorWire struct {
	Key    string                     `json:"key"`
	Label  string                     `json:"label"`
	Values []VariantSelectorValueWire `json:"values"`
}

type VariantSelectorValueWire struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type ItemVariantWire struct {
	SkuID                    string                  `json:"skuId"`
	StandardPrice            string                  `json:"standardPrice"`
	TaxIncludedStandardPrice *float64                `json:"taxIncludedStandardPrice,omitempty"`
	Quantity                 *int                    `json:"quantity,omitempty"`
	BackOrderFlag            bool                    `json:"backOrderFlag"`
	Images                   []string                `json:"images"`
	SelectorValues           []VariantSelectorValRef `json:"selectorValues"`
	ArticleNumber            *struct {
		Value string `json:"value"`
	} `json:"articleNumber,omitempty"`
	Attributes      []ItemAttributeWire  `json:"attributes"`
	Shipping        *ItemVariantShipping `json:"shipping,omitempty"`
	DeliveryCaption string               `json:"deliveryCaption"`
}

type VariantSelectorValRef struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type ItemAttributeWire struct {
	Name   string   `json:"name"`
	Values []string `json:"values"`
	Unit   string   `json:"unit,omitempty"`
}

type ItemVariantShipping struct {
	PostageIncluded *bool  `json:"postageIncluded,omitempty"`
	Fee             string `json:"fee,omitempty"`
}

type ShopInfoWire struct {
	ShopID   int64  `json:"shopId"`
	ShopName string `json:"shopName"`
	ShopURL  string `json:"shopURL"`
	Is39Shop bool   `json:"is39Shop"`
}

type ShippingInfoWire struct {
	Standard *ShippingInfoEntry `json:"standard,omitempty"`
	Base     *ShippingInfoEntry `json:"base,omitempty"`
	First    *ShippingInfoEntry `json:"first,omitempty"`
}

type ShippingInfoEntry struct {
	PostageIncluded *bool  `json:"postageIncluded,omitempty"`
	Fee             string `json:"fee,omitempty"`
	DeliveryCaption string `json:"deliveryCaption,omitempty"`
}

// --- Review wire types ---

type ReviewListData struct {
	Summary ReviewListSummary `json:"summary"`
	Reviews []ReviewWire      `json:"reviews"`
}

type ReviewListSummary struct {
	Total            int64                   `json:"total"`
	PageCount        int64                   `json:"pageCount"`
	EvaluationTotals []ReviewEvaluationTotal `json:"evaluationTotals"`
}

type ReviewEvaluationTotal struct {
	EvaluationNumber int   `json:"evaluationNumber"`
	Count            int64 `json:"count"`
}

type ReviewWire struct {
	Nickname         string            `json:"nickname"`
	Theme            string            `json:"theme"`
	Body             string            `json:"body"`
	UserEvaluation   json.RawMessage   `json:"userEvaluation"`
	RegTime          string            `json:"regTime"`
	BuyFlag          int64             `json:"buyFlag"`
	JudgementOkCount int64             `json:"judgementOkCount"`
	Images           []ReviewImageWire `json:"images"`
	VariantInfo      string            `json:"variantInfo"`
	ShopReply        string            `json:"shopReply"`
	AgeDisplay       string            `json:"ageDisplay"`
}

type ReviewImageWire struct {
	URL          string `json:"url"`
	ThumbnailURL string `json:"thumbnailUrl"`
	Title        string `json:"title"`
}

// --- Member point info wire types ---

type MemberPointInfoData struct {
	BasicInfo *MemberBasicInfo `json:"basicInfo,omitempty"`
	PointInfo *MemberPointRaw  `json:"pointInfo,omitempty"`
	RankInfo  *MemberRankRaw   `json:"rankInfo,omitempty"`
}

type MemberBasicInfo struct {
	LastName  string `json:"lastName,omitempty"`
	FirstName string `json:"firstName,omitempty"`
	NickName  string `json:"nickName,omitempty"`
	Email     string `json:"email,omitempty"`
}

type MemberPointRaw struct {
	TotalPoint       int64 `json:"totalPoint,omitempty"`
	NormalPoint      int64 `json:"normalPoint,omitempty"`
	TimeLimitedPoint int64 `json:"timeLimitedPoint,omitempty"`
}

type MemberRankRaw struct {
	RankName string `json:"rankName,omitempty"`
	RankCode int    `json:"rankCode,omitempty"`
}
