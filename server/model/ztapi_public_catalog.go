package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// ZTAPIPublicCatalogItem is the only model metadata shape exposed to users.
// Source model IDs, channel IDs, evidence IDs and upstream price source IDs are
// intentionally absent.
type ZTAPIPublicCatalogItem struct {
	ImageCapabilities      *ZTAPIPublicImageCapabilities `json:"image_capabilities,omitempty"`
	SupportsVision         bool                          `json:"supports_vision"`
	Modality               string                        `json:"modality"`
	ModelName              string                        `json:"model_name"`
	ProviderFamily         string                        `json:"provider_family"`
	ProviderName           string                        `json:"provider_name"`
	Protocol               string                        `json:"protocol"`
	EnableGroups           []string                      `json:"enable_groups"`
	SupportedEndpointTypes []constant.EndpointType       `json:"supported_endpoint_types"`
	InputPricePerMillion   string                        `json:"input_price_per_million"`
	OutputPricePerMillion  string                        `json:"output_price_per_million"`
	BillingDimensions      []string                      `json:"billing_dimensions"`
	SaleUSD                map[string]string             `json:"sale_usd"`
	OfficialUSD            map[string]string             `json:"official_usd,omitempty"`
	OfficialReference      *ZTAPIPublicOfficialReference `json:"official_reference,omitempty"`
	TokenPriceRules        []ZTAPIPublicTokenPriceRule   `json:"token_price_rules,omitempty"`
	OrderRounding          string                        `json:"order_rounding,omitempty"`
	BillingRule            string                        `json:"billing_rule"`
	PricingVersion         string                        `json:"pricing_version"`
	SupportedOptions       *ZTAPIPublicSupportedOptions  `json:"supported_options,omitempty"`
	PricingRules           []ZTAPIPublicPricingRule      `json:"pricing_rules,omitempty"`
	BillingUnit            string                        `json:"billing_unit,omitempty"`
	ImageSale              *types.ZTAPIImageSaleContract `json:"image_sale,omitempty"`
}

type ZTAPIPublicImageCapabilities struct {
	MaxInputBytes      int64                                `json:"max_input_bytes,omitempty"`
	MaxTotalInputBytes int64                                `json:"max_total_input_bytes,omitempty"`
	AllowedMimeTypes   []string                             `json:"allowed_mime_types,omitempty"`
	AllowedRequests    []types.ZTAPIImageSaleAllowedRequest `json:"allowed_requests,omitempty"`
	Sizes              []string                             `json:"sizes"`
	RenderOptions      []ZTAPIPublicImageRenderOption       `json:"render_options"`
	Qualities          []string                             `json:"qualities"`
	ResponseFormats    []string                             `json:"response_formats"`
	MinCount           int                                  `json:"min_count"`
	MaxCount           int                                  `json:"max_count"`
	SupportsEdits      bool                                 `json:"supports_edits"`
	MaxInputFiles      int                                  `json:"max_input_files"`
	EditInput          *ZTAPIPublicImageEditInput           `json:"edit_input,omitempty"`
	SupportsMask       bool                                 `json:"supports_mask"`
}

func (item ZTAPIPublicCatalogItem) MarshalJSON() ([]byte, error) {
	type catalogItem ZTAPIPublicCatalogItem
	if item.ImageSale == nil {
		return json.Marshal(catalogItem(item))
	}
	// Keep the legacy wire shape, but do not advertise Token retail on flat images.
	return json.Marshal(struct {
		catalogItem
		InputPricePerMillion  *string `json:"input_price_per_million,omitempty"`
		OutputPricePerMillion *string `json:"output_price_per_million,omitempty"`
	}{catalogItem: catalogItem(item)})
}

type ZTAPIPublicSupportedOptions struct {
	MaxInputFiles      int                                  `json:"max_input_files,omitempty"`
	MaxInputBytes      int64                                `json:"max_input_bytes,omitempty"`
	MaxTotalInputBytes int64                                `json:"max_total_input_bytes,omitempty"`
	AllowedMimeTypes   []string                             `json:"allowed_mime_types,omitempty"`
	AllowedRequests    []types.ZTAPIImageSaleAllowedRequest `json:"allowed_requests,omitempty"`
	Sizes              []string                             `json:"sizes,omitempty"`
	Qualities          []string                             `json:"qualities,omitempty"`
	RenderOptions      []ZTAPIPublicImageRenderOption       `json:"render_options,omitempty"`
	ResponseFormats    []string                             `json:"response_formats,omitempty"`
	MinCount           int                                  `json:"min_count,omitempty"`
	MaxCount           int                                  `json:"max_count,omitempty"`
	SupportsEdits      bool                                 `json:"supports_edits,omitempty"`
	EditInput          *ZTAPIPublicImageEditInput           `json:"edit_input,omitempty"`
	Resolutions        []string                             `json:"resolutions,omitempty"`
	DurationSeconds    []int                                `json:"duration_seconds,omitempty"`
	SupportsVideoInput *bool                                `json:"supports_video_input,omitempty"`
}

type ZTAPIPublicImageRenderOption struct {
	AspectRatio string `json:"aspect_ratio"`
	Resolution  string `json:"resolution"`
	Size        string `json:"size"`
	Quality     string `json:"quality"`
}

func ztapiPublicImageRenderOptions(capabilities types.ZTAPIImageCapabilities) []ZTAPIPublicImageRenderOption {
	if len(capabilities.RenderOptions) > 0 {
		options := make([]ZTAPIPublicImageRenderOption, 0, len(capabilities.RenderOptions))
		for _, option := range capabilities.RenderOptions {
			options = append(options, ZTAPIPublicImageRenderOption{
				AspectRatio: option.AspectRatio,
				Resolution:  option.Resolution,
				Size:        option.Size,
				Quality:     option.Quality,
			})
		}
		return options
	}
	options := make([]ZTAPIPublicImageRenderOption, 0, len(capabilities.Sizes)*len(capabilities.Qualities))
	seenPresentation := make(map[string]struct{}, len(capabilities.Sizes)*len(capabilities.Qualities))
	for _, size := range capabilities.Sizes {
		for _, quality := range capabilities.Qualities {
			aspectRatio, resolution := ztapiPublicImagePresentation(size, quality)
			presentationKey := aspectRatio + "\x00" + resolution
			if _, exists := seenPresentation[presentationKey]; exists {
				continue
			}
			seenPresentation[presentationKey] = struct{}{}
			options = append(options, ZTAPIPublicImageRenderOption{
				AspectRatio: aspectRatio,
				Resolution:  resolution,
				Size:        size,
				Quality:     quality,
			})
		}
	}
	return options
}

func ztapiPublicImagePresentation(size, quality string) (string, string) {
	if resolution := ztapiPublicImageResolutionFromQuality(quality); resolution != "" {
		aspectRatio, _ := ztapiPublicImagePresentationFromSize(size)
		return aspectRatio, resolution
	}
	return ztapiPublicImagePresentationFromSize(size)
}

func ztapiPublicImagePresentationFromSize(size string) (string, string) {
	if size == "auto" {
		return "auto", "auto"
	}
	parts := strings.Split(size, "x")
	if len(parts) != 2 {
		return size, "custom"
	}
	width, widthErr := strconv.Atoi(parts[0])
	height, heightErr := strconv.Atoi(parts[1])
	if widthErr != nil || heightErr != nil || width <= 0 || height <= 0 {
		return size, "custom"
	}
	common := ztapiPublicImageGCD(width, height)
	maxDimension := width
	if height > maxDimension {
		maxDimension = height
	}
	resolution := (maxDimension + 1023) / 1024
	return fmt.Sprintf("%d:%d", width/common, height/common), fmt.Sprintf("%dK", resolution)
}

func ztapiPublicImageResolutionFromQuality(quality string) string {
	switch strings.ToLower(quality) {
	case "1k", "2k", "4k":
		return strings.ToUpper(quality)
	default:
		return ""
	}
}

func ztapiPublicImageGCD(left, right int) int {
	for right != 0 {
		left, right = right, left%right
	}
	if left < 0 {
		return -left
	}
	return left
}

type ZTAPIPublicImageEditInput struct {
	MaxFiles      int      `json:"max_files"`
	MaxBytes      int64    `json:"max_bytes"`
	MaxTotalBytes int64    `json:"max_total_bytes"`
	MimeTypes     []string `json:"mime_types"`
}

type ZTAPIPublicPricingRule struct {
	ID          string            `json:"id"`
	Conditions  map[string]string `json:"conditions"`
	BillingUnit string            `json:"billing_unit"`
	SaleUSD     map[string]string `json:"sale_usd"`
	OfficialUSD map[string]string `json:"official_usd,omitempty"`
}

type ZTAPIPublicTokenPriceRule struct {
	Conditions  []string          `json:"conditions"`
	SaleUSD     map[string]string `json:"sale_usd"`
	OfficialUSD map[string]string `json:"official_usd,omitempty"`
}

func cloneZTAPIPublicTokenPriceRules(rules []ZTAPIPublicTokenPriceRule) []ZTAPIPublicTokenPriceRule {
	cloned := make([]ZTAPIPublicTokenPriceRule, len(rules))
	for index := range rules {
		cloned[index] = ZTAPIPublicTokenPriceRule{
			Conditions:  append([]string{}, rules[index].Conditions...),
			SaleUSD:     copyZTAPIStringMap(rules[index].SaleUSD),
			OfficialUSD: copyZTAPIStringMap(rules[index].OfficialUSD),
		}
	}
	return cloned
}

func copyZTAPINestedStringMap(source map[string]map[string]string) map[string]map[string]string {
	if len(source) == 0 {
		return nil
	}
	cloned := make(map[string]map[string]string, len(source))
	for key, values := range source {
		cloned[key] = copyZTAPIStringMap(values)
	}
	return cloned
}

func ztapiPublicOfficialPriceEvidence(source *ZTAPIModelPriceSource) (map[string]string, []ZTAPIPublicTokenPriceRule, map[string]map[string]string) {
	if source == nil || strings.TrimSpace(source.QuotationCell) == "" {
		return nil, nil, nil
	}
	quote, err := ZTAPIQuotationABEntries()
	if err != nil || source.SourceDocumentChecksum != quote.WorkbookSHA256 {
		return nil, nil, nil
	}
	var row *ZTAPIABQuotationEntry
	for index := range quote.Entries {
		if quote.Entries[index].QuotationCell == source.QuotationCell {
			row = &quote.Entries[index]
			break
		}
	}
	if row == nil || row.ModelCode != source.QuotationModelCode || !row.PricingBasis {
		return nil, nil, nil
	}
	fraction, err := decimal.NewFromString(row.QuotedFraction)
	if err != nil || !fraction.IsPositive() || fraction.GreaterThan(decimal.NewFromInt(1)) {
		return nil, nil, nil
	}
	if source.MediaPriceContractJSON != "" {
		contract, parseErr := types.ParseZTAPIMediaPriceContract(source.MediaPriceContractJSON)
		if parseErr != nil {
			return nil, nil, nil
		}
		media := make(map[string]map[string]string, len(contract.Rules))
		for _, rule := range contract.Rules {
			prices := make(map[string]string, len(rule.CostUSD))
			for dimension, rawCost := range rule.CostUSD {
				cost, priceErr := decimal.NewFromString(rawCost)
				if priceErr != nil || !cost.IsPositive() {
					return nil, nil, nil
				}
				prices[dimension] = cost.Div(fraction).Round(10).String()
			}
			media[rule.ID] = prices
		}
		return nil, nil, media
	}
	if len(row.TokenPriceRules) > 0 {
		rules := make([]ZTAPIPublicTokenPriceRule, 0, len(row.TokenPriceRules))
		for _, quotedRule := range row.TokenPriceRules {
			prices := make(map[string]string, len(quotedRule.Cost))
			for dimension, rawCost := range quotedRule.Cost {
				official, priceErr := ztapiPublicOfficialUSD(rawCost, quotedRule.Currency, fraction, source)
				if priceErr != nil {
					return nil, nil, nil
				}
				prices[dimension] = official.StringFixed(10)
			}
			rules = append(rules, ZTAPIPublicTokenPriceRule{
				Conditions: append([]string(nil), quotedRule.Conditions...), OfficialUSD: prices,
			})
		}
		return nil, rules, nil
	}
	preview, err := BuildZTAPIModelPricePreview(source)
	if err != nil {
		return nil, nil, nil
	}
	official := make(map[string]string, len(preview.CostUSD))
	for dimension, rawCost := range preview.CostUSD {
		cost, priceErr := decimal.NewFromString(rawCost)
		if priceErr != nil || !cost.IsPositive() {
			continue
		}
		official[dimension] = cost.Div(fraction).Round(10).StringFixed(10)
	}
	return official, nil, nil
}

func ztapiPublicOfficialUSD(rawCost, currency string, fraction decimal.Decimal, source *ZTAPIModelPriceSource) (decimal.Decimal, error) {
	cost, err := decimal.NewFromString(rawCost)
	if err != nil || !cost.IsPositive() {
		return decimal.Zero, errors.New("quotation cost is invalid")
	}
	official := cost.Div(fraction)
	if source.FXMode == ZTAPIFXModePlatformV1 {
		platform, platformErr := decimal.NewFromString(source.PlatformCNYPerUnit)
		if platformErr != nil || !platform.IsPositive() {
			return decimal.Zero, errors.New("platform FX rate is invalid")
		}
		switch currency {
		case "CNY":
			return official.Div(platform).Round(10), nil
		case "USD":
			upstream, upstreamErr := decimal.NewFromString(source.UpstreamCNYPerUSD)
			if upstreamErr != nil || !upstream.IsPositive() {
				return decimal.Zero, errors.New("upstream USD rate is invalid")
			}
			return official.Mul(upstream).Div(platform).Round(10), nil
		default:
			return decimal.Zero, errors.New("quotation currency is unsupported")
		}
	}
	if currency == "USD" {
		return official.Round(10), nil
	}
	if currency == "CNY" {
		rate, rateErr := decimal.NewFromString(source.CNYPerUSD)
		if rateErr != nil {
			return decimal.Zero, rateErr
		}
		return ConvertZTAPICNYCostToUSD(official, rate)
	}
	return decimal.Zero, errors.New("quotation currency is unsupported")
}

func ztapiPublicTokenPriceRules(raw string, dimensions []string) ([]ZTAPIPublicTokenPriceRule, error) {
	return ztapiPublicTokenPriceRulesWithFreeGLMCache(raw, dimensions, false)
}

func ztapiPublicTokenPriceRulesWithFreeGLMCache(raw string, dimensions []string, freeGLMCache bool) ([]ZTAPIPublicTokenPriceRule, error) {
	var frozen []struct {
		Conditions []string          `json:"conditions"`
		Sale       map[string]string `json:"sale"`
	}
	if err := json.Unmarshal([]byte(raw), &frozen); err != nil || len(frozen) == 0 {
		return nil, errors.New("frozen token pricing rules are invalid")
	}
	rules := make([]ZTAPIPublicTokenPriceRule, 0, len(frozen))
	for _, rule := range frozen {
		for _, dimension := range dimensions {
			price, err := decimal.NewFromString(rule.Sale[dimension])
			free := freeGLMCache && len(frozen) == 1 && dimension == ZTAPIBillingDimensionCacheWrite5m && price.IsZero()
			if err != nil || (!price.IsPositive() && !free) {
				return nil, fmt.Errorf("frozen token pricing rule lacks %s", dimension)
			}
		}
		rules = append(rules, ZTAPIPublicTokenPriceRule{
			Conditions: append([]string{}, rule.Conditions...), SaleUSD: copyZTAPIStringMap(rule.Sale),
		})
	}
	return rules, nil
}

func ztapiPublicVerifiedOfficialTokenPrices(sourceModel string, rules []ZTAPIPublicTokenPriceRule) []ZTAPIPublicTokenPriceRule {
	verified, found := ztapiOfficialTextPrices20260929[sourceModel]
	if !found || len(rules) == 0 || len(verified.Tiers) != len(rules) {
		return nil
	}
	result := cloneZTAPIPublicTokenPriceRules(rules)
	for index := range result {
		if len(result[index].SaleUSD) == 0 {
			return nil
		}
		result[index].OfficialUSD = make(map[string]string, len(result[index].SaleUSD))
		for dimension := range result[index].SaleUSD {
			raw, ok := verified.Tiers[index][dimension]
			if !ok {
				return nil
			}
			price, err := decimal.NewFromString(raw)
			if err != nil || !price.IsPositive() {
				return nil
			}
			result[index].OfficialUSD[dimension] = price.String()
		}
	}
	return result
}

func ztapiDiscountTokenPriceRules(raw string, multiplier decimal.Decimal) (string, error) {
	if strings.TrimSpace(raw) == "" || multiplier.Equal(decimal.NewFromInt(1)) {
		return raw, nil
	}
	var rules []struct {
		Conditions []string          `json:"conditions"`
		Sale       map[string]string `json:"sale"`
	}
	if err := common.UnmarshalJsonStr(raw, &rules); err != nil || len(rules) == 0 {
		return "", errors.New("frozen token pricing rules are invalid")
	}
	for index := range rules {
		if len(rules[index].Sale) == 0 {
			return "", errors.New("frozen token pricing rule has no sale prices")
		}
		for dimension, rawPrice := range rules[index].Sale {
			price, err := decimal.NewFromString(rawPrice)
			if err != nil || price.IsNegative() {
				return "", fmt.Errorf("frozen token pricing rule has invalid %s", dimension)
			}
			rules[index].Sale[dimension] = price.Mul(multiplier).Round(10).String()
		}
	}
	encoded, err := common.Marshal(rules)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

type ZTAPIRuntimePublication struct {
	PricePolicy            string
	Modality               string
	ModelConfigID          int
	SnapshotID             int64
	PriceSourceID          int64
	QianxingCostSourceID   int64
	XcloudCostSourceID     int64
	PriceSourceVersion     uint64
	SaleMultiplier         string
	Version                uint64
	SourceModel            string
	PublicName             string
	ProviderFamily         string
	Protocol               string
	Groups                 []string
	AllowedChannelIDs      []int
	InputPricePerMillion   float64
	OutputPricePerMillion  float64
	CacheReadRatio         float64
	CacheCreationRatio     float64
	CacheCreation5mRatio   float64
	CacheCreation1hRatio   float64
	ImageRatio             float64
	AudioRatio             float64
	AudioCompletionRatio   float64
	BillingDimensions      []string
	SaleUSD                map[string]string
	OfficialUSD            map[string]string
	TokenOfficialRules     []ZTAPIPublicTokenPriceRule
	MediaOfficialUSD       map[string]map[string]string
	TokenPriceRulesJSON    string
	MediaPriceContractJSON string
	ImageSaleContractJSON  string
	InputPriceDisplay      string
	OutputPriceDisplay     string
	ImageProtocolContract  *types.ZTAPIImageProtocolContract `json:"-"`
	VideoProtocolContract  *types.ZTAPIVideoProtocolContract `json:"-"`
}

func ztapiProviderName(provider string) string {
	switch provider {
	case ZTAPIProviderOpenAI:
		return "OpenAI"
	case ZTAPIProviderAnthropic:
		return "Claude"
	case ZTAPIProviderGoogle:
		return "Gemini"
	case ZTAPIProviderDeepSeek:
		return "DeepSeek"
	case ZTAPIProviderDoubao:
		return "Doubao"
	case ZTAPIProviderQwen:
		return "Qwen"
	case ZTAPIProviderMoonshot:
		return "Kimi"
	case ZTAPIProviderGLM:
		return "GLM"
	case ZTAPIProviderMiniMax:
		return "MiniMax"
	case ZTAPIProviderSeedance:
		return "Seedance"
	case ZTAPIProviderSeedream:
		return "Seedream"
	case ZTAPIProviderVidu:
		return "Vidu"
	default:
		return "Other"
	}
}

func ztapiEndpointTypes(protocol, sourceModel string) []constant.EndpointType {
	return ztapiEndpointTypesForModality(protocol, sourceModel, ZTAPIModelModality(sourceModel))
}

func ztapiEndpointTypesForModality(protocol, sourceModel, modality string) []constant.EndpointType {
	if modality == ZTAPIModalityImage {
		return []constant.EndpointType{constant.EndpointTypeImages}
	}
	if modality == ZTAPIModalityVideo {
		return []constant.EndpointType{constant.EndpointTypeVideoTasks}
	}
	if protocol == ZTAPIProtocolOpenAICompatible && modality == ZTAPIModalityEmbedding {
		return []constant.EndpointType{constant.EndpointTypeEmbeddings}
	}
	switch protocol {
	case ZTAPIProtocolAnthropic:
		return []constant.EndpointType{constant.EndpointTypeAnthropic}
	case ZTAPIProtocolGemini:
		return []constant.EndpointType{constant.EndpointTypeGemini}
	default:
		if common.IsOpenAIResponseOnlyModel(sourceModel) {
			return []constant.EndpointType{constant.EndpointTypeOpenAIResponse}
		}
		// A text model also answers the Anthropic messages endpoint, which is
		// what Claude Code and the Anthropic SDKs speak. The catalog said only
		// OpenAI, so customers had no way to know the endpoint was there.
		return []constant.EndpointType{constant.EndpointTypeOpenAI, constant.EndpointTypeAnthropic}
	}
}

func ztapiPublicMediaMetadata(publication ZTAPIRuntimePublication) (*ZTAPIPublicSupportedOptions, []ZTAPIPublicPricingRule, string) {
	contract, err := types.ParseZTAPIMediaPriceContract(publication.MediaPriceContractJSON)
	if err != nil || contract.Modality != publication.Modality {
		return nil, nil, ""
	}
	rules := make([]ZTAPIPublicPricingRule, 0, len(contract.Rules))
	billingUnit := ""
	reportedImageDimensions := map[string]struct{}(nil)
	if publication.Modality == ZTAPIModalityImage && publication.ImageProtocolContract != nil &&
		types.IsZTAPIGPTImage2NotReportedUsageProtocol(*publication.ImageProtocolContract) {
		reportedImageDimensions = make(map[string]struct{}, len(publication.ImageProtocolContract.Usage.Fields))
		for dimension := range publication.ImageProtocolContract.Usage.Fields {
			reportedImageDimensions[dimension] = struct{}{}
		}
	}
	for _, rule := range contract.Rules {
		effectiveRule, effectiveErr := types.EffectiveZTAPIMediaPriceRule(rule, contract.SaleMultiplier)
		if effectiveErr != nil {
			return nil, nil, ""
		}
		rule = effectiveRule
		if reportedImageDimensions != nil {
			if len(rule.SaleUSD) != 1 {
				continue
			}
			reported := false
			for dimension := range rule.SaleUSD {
				_, reported = reportedImageDimensions[dimension]
			}
			if !reported {
				continue
			}
		}
		if billingUnit == "" {
			billingUnit = rule.BillingUnit
		} else if billingUnit != rule.BillingUnit {
			billingUnit = "mixed"
		}
		rules = append(rules, ZTAPIPublicPricingRule{
			ID: rule.ID, Conditions: copyZTAPIStringMap(rule.Conditions),
			BillingUnit: rule.BillingUnit, SaleUSD: copyZTAPIStringMap(rule.SaleUSD),
			OfficialUSD: copyZTAPIStringMap(publication.MediaOfficialUSD[rule.ID]),
		})
	}
	options := &ZTAPIPublicSupportedOptions{}
	switch publication.Modality {
	case ZTAPIModalityImage:
		if publication.ImageProtocolContract == nil {
			return nil, nil, ""
		}
		capabilities := publication.ImageProtocolContract.Capabilities
		options.Sizes = append([]string(nil), capabilities.Sizes...)
		options.Qualities = append([]string(nil), capabilities.Qualities...)
		options.RenderOptions = ztapiPublicImageRenderOptions(capabilities)
		options.ResponseFormats = append([]string(nil), capabilities.ResponseFormats...)
		options.MinCount = capabilities.MinCount
		options.MaxCount = capabilities.MaxCount
		if capabilities.SupportsEdits && (types.ZTAPIMediaPriceContractSupportsImageOperation(contract, "edit") ||
			(publication.PricePolicy == types.ZTAPIYunxinImagePolicy20261211 && types.ZTAPIYunxinImageUsesSharedOperationPrices20261211(contract, *publication.ImageProtocolContract))) {
			if publication.ImageProtocolContract.Edit == nil {
				return nil, nil, ""
			}
			edit := publication.ImageProtocolContract.Edit
			options.SupportsEdits = true
			options.EditInput = &ZTAPIPublicImageEditInput{
				MaxFiles: edit.MaxInputFiles, MaxBytes: edit.MaxInputBytes,
				MaxTotalBytes: edit.MaxTotalInputBytes, MimeTypes: append([]string(nil), edit.AllowedMimeTypes...),
			}
		}
	case ZTAPIModalityVideo:
		if publication.VideoProtocolContract == nil {
			return nil, nil, ""
		}
		capabilities := publication.VideoProtocolContract.Capabilities
		options.Resolutions = append([]string(nil), capabilities.Resolutions...)
		options.DurationSeconds = append([]int(nil), capabilities.DurationSeconds...)
		supportsVideoInput := capabilities.SupportsVideoInput
		options.SupportsVideoInput = &supportsVideoInput
	default:
		return nil, nil, ""
	}
	return options, rules, billingUnit
}

func ztapiBillingRule(dimensions []string) string {
	if len(dimensions) == 1 && dimensions[0] == ZTAPIBillingDimensionInputTokens {
		return "input_only"
	}
	if len(dimensions) == 2 && dimensions[0] == ZTAPIBillingDimensionInputTokens && dimensions[1] == ZTAPIBillingDimensionOutputTokens {
		return "token"
	}
	return "multi_dimension"
}

func copyZTAPIStringMap(values map[string]string) map[string]string {
	result := make(map[string]string, len(values))
	for key, value := range values {
		result[key] = value
	}
	return result
}

func validZTAPISnapshotPricing(snapshot *ZTAPIModelPublicationSnapshot) bool {
	if snapshot == nil || validateZTAPICacheWritePricingMode(snapshot) != nil || validateZTAPIImageSaleSnapshot(snapshot) != nil {
		return false
	}
	modality := ZTAPIModelModality(snapshot.SourceModel)
	if modality == ZTAPIModalityImage || modality == ZTAPIModalityVideo {
		contract, err := types.ParseZTAPIMediaPriceContract(snapshot.MediaPriceContractJSON)
		canonical, canonicalErr := types.CanonicalizeZTAPIMediaPriceContract(snapshot.MediaPriceContractJSON)
		return err == nil && canonicalErr == nil && canonical == snapshot.MediaPriceContractJSON && contract.Modality == modality
	}
	if modality == ZTAPIModalityEmbedding {
		return finitePositiveZTAPIRatio(snapshot.InputPricePerMillion) && snapshot.OutputPricePerMillion == 0
	}
	return finitePositiveZTAPIRatio(snapshot.InputPricePerMillion) &&
		finitePositiveZTAPIRatio(snapshot.OutputPricePerMillion) &&
		finitePositiveZTAPIRatio(snapshot.CacheReadRatio) &&
		finitePositiveZTAPIRatio(snapshot.CacheCreationRatio) &&
		finitePositiveZTAPIRatio(snapshot.CacheCreation5mRatio) &&
		finitePositiveZTAPIRatio(snapshot.CacheCreation1hRatio) &&
		finitePositiveZTAPIRatio(snapshot.ImageRatio) &&
		finitePositiveZTAPIRatio(snapshot.AudioRatio) &&
		finitePositiveZTAPIRatio(snapshot.AudioCompletionRatio)
}

func loadZTAPIActivePublications(db *gorm.DB) ([]ZTAPIRuntimePublication, error) {
	if db == nil {
		return nil, errors.New("ZTAPI database is not initialized")
	}
	return loadZTAPIActivePublicationsMatching(db, "")
}

func loadZTAPIActivePublicationsMatching(db *gorm.DB, publicName string) ([]ZTAPIRuntimePublication, error) {
	var configs []ZTAPIModelConfig
	query := db.Where("published = ? AND publication_snapshot_id > 0", true)
	if publicName != "" {
		query = query.Where("public_name = ?", publicName)
	}
	if err := query.Order("id ASC").Find(&configs).Error; err != nil {
		return nil, err
	}
	result := make([]ZTAPIRuntimePublication, 0, len(configs))
	for i := range configs {
		var snapshot ZTAPIModelPublicationSnapshot
		if err := db.First(&snapshot, configs[i].PublicationSnapshotID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return nil, err
		}
		if snapshot.ModelConfigID != configs[i].ID || snapshot.ModelVersion != configs[i].Version {
			continue
		}
		if NanoSKU(snapshot.PublicName) || snapshot.PricePolicy == NanoPolicy {
			if p, e := nanoPublication(db, &snapshot); e == nil && configs[i].PublicName != nil && *configs[i].PublicName == p.PublicName && configs[i].SourceModel == p.SourceModel {
				result = append(result, p)
			}
			continue
		}
		var profit *ZTAPIModelPublicationSnapshot
		if snapshot.PricePolicy == ztapiProfitSnapshotPolicy || snapshot.ProfitEvidenceJSON != "" || snapshot.ProfitEvidenceMAC != "" {
			base, _, err := verifiedZTAPIProfitSnapshot(db, &snapshot)
			if err != nil {
				continue
			}
			copy := snapshot
			profit, snapshot = &copy, *base
		}
		if !validZTAPISnapshotPricing(&snapshot) {
			continue
		}
		groups := snapshot.Groups()
		if err := validateZTAPIPublicationGroups(groups); err != nil {
			continue
		}
		channels := snapshot.ChannelIDs()
		if len(channels) == 0 {
			continue
		}
		retail, err := ztapiQianxingRetailSnapshot(db, &snapshot)
		if err != nil || validateZTAPIStabilityAlternatePrice20261211(db, retail) != nil {
			continue
		}
		var source ZTAPIModelPriceSource
		if err := db.First(&source, snapshot.PriceSourceID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return nil, err
		}
		if source.ModelConfigID != retail.ModelConfigID || source.SourceModel != retail.SourceModel {
			continue
		}
		if validateZTAPICashSnapshotMode20261030(&source, retail) != nil {
			continue
		}
		if isZTAPICashMarginPolicy20261030(source.PricePolicy) &&
			(ValidateZTAPICashMarginSource20261030(db, &source) != nil || validateZTAPICashMarginRoute20261030(&source, retail.PublicName, retail.ChannelIDs()) != nil) {
			continue
		}
		if isZTAPIDatedRetailPolicy20261107(source.PricePolicy) &&
			(ValidateZTAPIPriceReductionSource20261107(db, &source) != nil || ValidateZTAPIPriceReductionRoute20261107(&source, retail.PublicName, retail.ChannelIDs()) != nil) {
			continue
		}
		if source.PricePolicy == string(ZTAPIPricePolicyXcloud20261114) && ztapiValidateXcloudSnapshot20261114(&source, retail) != nil {
			continue
		}
		if IsZTAPIXcloud20261128Policy(source.PricePolicy) && ztapiValidateXcloudSnapshot20261128(&source, retail) != nil {
			continue
		}
		if source.PricePolicy == string(ZTAPIPricePolicyYunxinFullCostGuard20261210) && ztapiValidateYunxinFullCostGuardSnapshot20261210(&source, retail) != nil {
			continue
		}
		if source.PricePolicy == string(ZTAPIPricePolicyYunxinBTier20261210) && ztapiValidateYunxinBTierSnapshot20261210(&source, retail) != nil {
			continue
		}
		if source.PricePolicy == string(ZTAPIPricePolicyYunxinImage20261211) && validateZTAPIYunxinImageSnapshot20261211(&source, &snapshot) != nil {
			continue
		}
		sourceMultiplier, multiplierErr := ztapiNormalizedSaleMultiplier(source.SaleMultiplier)
		snapshotMultiplier, snapshotMultiplierErr := ztapiNormalizedSaleMultiplier(snapshot.SaleMultiplier)
		if multiplierErr != nil || snapshotMultiplierErr != nil || !sourceMultiplier.Equal(snapshotMultiplier) {
			continue
		}
		if snapshot.TokenPriceRulesJSON != source.TokenPriceRulesJSON {
			continue
		}
		preview, err := BuildZTAPIModelPricePreview(&source)
		if err != nil {
			continue
		}
		officialUSD, tokenOfficialRules, mediaOfficialUSD := ztapiPublicOfficialPriceEvidence(&source)
		modality := ZTAPIModelModality(snapshot.SourceModel)
		runtimeTokenRules, err := ztapiDiscountTokenPriceRules(snapshot.TokenPriceRulesJSON, sourceMultiplier)
		if err != nil {
			continue
		}
		runtimeMediaContract := snapshot.MediaPriceContractJSON
		if modality == ZTAPIModalityImage || modality == ZTAPIModalityVideo {
			if snapshot.MediaPriceContractJSON == "" || snapshot.MediaPriceContractJSON != source.MediaPriceContractJSON {
				continue
			}
			runtimeMediaContract, err = types.WithZTAPIMediaSaleMultiplier(snapshot.MediaPriceContractJSON, sourceMultiplier.StringFixed(10))
			if err != nil {
				continue
			}
		} else if !ztapiStoredPriceMatchesPreview(snapshot.InputPricePerMillion, preview.InputSaleUSDPerMillion) ||
			!ztapiStoredPriceMatchesPreview(snapshot.OutputPricePerMillion, preview.OutputSaleUSDPerMillion) {
			continue
		}
		var imageProtocol *types.ZTAPIImageProtocolContract
		if snapshot.ImageProtocolContractJSON != "" {
			contract, canonical, contractErr := types.ParseZTAPIImageProtocolContract(snapshot.ImageProtocolContractJSON)
			if contractErr != nil || canonical != snapshot.ImageProtocolContractJSON || contract.ProviderModel != snapshot.SourceModel {
				continue
			}
			cloned := contract.Clone()
			imageProtocol = &cloned
		}
		var videoProtocol *types.ZTAPIVideoProtocolContract
		if snapshot.VideoProtocolContractJSON != "" {
			contract, canonical, contractErr := types.ParseZTAPIVideoProtocolContract(snapshot.VideoProtocolContractJSON)
			if contractErr != nil || canonical != snapshot.VideoProtocolContractJSON || contract.ProviderModel != snapshot.SourceModel {
				continue
			}
			mediaContract, mediaErr := types.ParseZTAPIMediaPriceContract(snapshot.MediaPriceContractJSON)
			if mediaErr != nil || types.ValidateZTAPIVideoPriceProtocolCompatibility(mediaContract, contract) != nil {
				continue
			}
			cloned := contract.Clone()
			videoProtocol = &cloned
		}
		if ZTAPIModelModality(snapshot.SourceModel) == ZTAPIModalityVideo && videoProtocol == nil {
			continue
		}
		publication := ZTAPIRuntimePublication{
			PricePolicy:   source.PricePolicy,
			ModelConfigID: configs[i].ID, SnapshotID: snapshot.ID, Version: snapshot.ModelVersion,
			PriceSourceID: source.ID, PriceSourceVersion: source.Version, SaleMultiplier: sourceMultiplier.StringFixed(10),
			QianxingCostSourceID: snapshot.QianxingCostSourceID,
			XcloudCostSourceID:   snapshot.XcloudCostSourceID,
			Modality:             ZTAPIModelModality(snapshot.SourceModel),
			SourceModel:          snapshot.SourceModel, PublicName: snapshot.PublicName,
			ProviderFamily: snapshot.ProviderFamily, Protocol: snapshot.Protocol,
			Groups: groups, AllowedChannelIDs: channels,
			InputPricePerMillion: snapshot.InputPricePerMillion, OutputPricePerMillion: snapshot.OutputPricePerMillion,
			CacheReadRatio: snapshot.CacheReadRatio, CacheCreationRatio: snapshot.CacheCreationRatio,
			CacheCreation5mRatio: snapshot.CacheCreation5mRatio, CacheCreation1hRatio: snapshot.CacheCreation1hRatio,
			ImageRatio: snapshot.ImageRatio, AudioRatio: snapshot.AudioRatio,
			AudioCompletionRatio:   snapshot.AudioCompletionRatio,
			BillingDimensions:      append([]string(nil), preview.BillingDimensions...),
			SaleUSD:                copyZTAPIStringMap(preview.SaleUSD),
			OfficialUSD:            copyZTAPIStringMap(officialUSD),
			TokenOfficialRules:     cloneZTAPIPublicTokenPriceRules(tokenOfficialRules),
			MediaOfficialUSD:       copyZTAPINestedStringMap(mediaOfficialUSD),
			TokenPriceRulesJSON:    runtimeTokenRules,
			MediaPriceContractJSON: runtimeMediaContract,
			ImageSaleContractJSON:  snapshot.ImageSaleContractJSON,
			InputPriceDisplay:      preview.InputSaleUSDPerMillion, OutputPriceDisplay: preview.OutputSaleUSDPerMillion,
			ImageProtocolContract: imageProtocol,
			VideoProtocolContract: videoProtocol,
		}
		if err := applyZTAPICacheWritePricingMode(&publication, snapshot.CacheWritePricingMode); err != nil {
			continue
		}
		if profit != nil {
			publication.SnapshotID, publication.Version = profit.ID, profit.ModelVersion
			publication.InputPricePerMillion, publication.OutputPricePerMillion = profit.InputPricePerMillion, profit.OutputPricePerMillion
			publication.CacheReadRatio, publication.CacheCreationRatio = profit.CacheReadRatio, profit.CacheCreationRatio
			publication.CacheCreation5mRatio, publication.CacheCreation1hRatio = profit.CacheCreation5mRatio, profit.CacheCreation1hRatio
			if profit.TokenPriceRulesJSON != "" {
				publication.TokenPriceRulesJSON = profit.TokenPriceRulesJSON
				freeGLMCache := publication.PricePolicy == string(ZTAPIPricePolicyXcloud20261128) && snapshot.SourceModel == "glm-5.2" && snapshot.Protocol == ZTAPIProtocolOpenAICompatible && len(publication.AllowedChannelIDs) == 1 && publication.AllowedChannelIDs[0] == 8
				rules, err := ztapiPublicTokenPriceRulesWithFreeGLMCache(profit.TokenPriceRulesJSON, publication.BillingDimensions, freeGLMCache)
				if err != nil {
					continue
				}
				publication.SaleUSD = copyZTAPIStringMap(rules[0].SaleUSD)
				publication.InputPriceDisplay = publication.SaleUSD[ZTAPIBillingDimensionInputTokens]
				publication.OutputPriceDisplay = publication.SaleUSD[ZTAPIBillingDimensionOutputTokens]
			} else {
				publication.MediaPriceContractJSON = profit.MediaPriceContractJSON
			}
		}
		if types.IsQianxingGemini(snapshot.SourceModel) {
			// Only the verified single-tier candidate can use the flat Chat meter.
			if profit == nil || !signedGeminiTariff(snapshot, profit) {
				continue
			}
			publication.TokenPriceRulesJSON = ""
		}
		result = append(result, publication)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].ProviderFamily == result[j].ProviderFamily {
			return result[i].PublicName < result[j].PublicName
		}
		return result[i].ProviderFamily < result[j].ProviderFamily
	})
	return result, nil
}

func ListZTAPIPublicCatalog() ([]ZTAPIPublicCatalogItem, error) {
	items, _, err := ListZTAPIPublicCatalogAndRuntime()
	return items, err
}

func ListZTAPIPublicCatalogAndRuntime() ([]ZTAPIPublicCatalogItem, map[string]ZTAPIRuntimePublication, error) {
	publications, err := listCachedZTAPIRuntimePublications()
	return ztapiCatalogWithRuntime(publications, err)
}

// Workbench uses the authoritative publications when pricing is changed by
// another process. Do not invalidate the shared alias cache on every request.
func ListZTAPIWorkbenchCurrentCatalog(ctx context.Context) ([]ZTAPIPublicCatalogItem, map[string]ZTAPIRuntimePublication, error) {
	if DB == nil {
		return nil, nil, ErrZTAPIModelNotPublic
	}
	publications, err := loadZTAPIActivePublicationsMatching(workbenchCatalogDB(ctx), "")
	return ztapiCatalogWithRuntime(publications, err)
}

func GetZTAPIWorkbenchCurrentPublication(ctx context.Context, publicName string) (*ZTAPIRuntimePublication, error) {
	if DB == nil || publicName == "" {
		return nil, ErrZTAPIModelNotPublic
	}
	publications, err := loadZTAPIActivePublicationsMatching(workbenchCatalogDB(ctx), publicName)
	if err != nil {
		return nil, err
	}
	if len(publications) != 1 || publications[0].PublicName != publicName {
		return nil, ErrZTAPIModelNotPublic
	}
	return &publications[0], nil
}

func ztapiCatalogWithRuntime(publications []ZTAPIRuntimePublication, err error) ([]ZTAPIPublicCatalogItem, map[string]ZTAPIRuntimePublication, error) {
	if err != nil {
		return nil, nil, err
	}
	byName := make(map[string]ZTAPIRuntimePublication, len(publications))
	for _, pub := range publications {
		byName[pub.PublicName] = pub
	}
	return buildZTAPIPublicCatalog(publications), byName, nil
}

func runtimePublicationFromCache(publication ztapiPublishedModel) ZTAPIRuntimePublication {
	return ZTAPIRuntimePublication{
		PricePolicy:   publication.PricePolicy,
		ModelConfigID: publication.ModelConfigID, SnapshotID: publication.SnapshotID, Version: publication.Version,
		PriceSourceID: publication.PriceSourceID, PriceSourceVersion: publication.PriceSourceVersion,
		QianxingCostSourceID: publication.QianxingCostSourceID,
		XcloudCostSourceID:   publication.XcloudCostSourceID,
		SaleMultiplier:       publication.SaleMultiplier,
		Modality:             publication.Modality,
		SourceModel:          publication.SourceModel, PublicName: publication.PublicName,
		ProviderFamily: publication.ProviderFamily, Protocol: publication.Protocol,
		Groups:                append([]string(nil), publication.Groups...),
		AllowedChannelIDs:     append([]int(nil), publication.AllowedChannelIDs...),
		InputPricePerMillion:  publication.InputPricePerMillion,
		OutputPricePerMillion: publication.OutputPricePerMillion,
		CacheReadRatio:        publication.CacheReadRatio, CacheCreationRatio: publication.CacheCreationRatio,
		CacheCreation5mRatio: publication.CacheCreation5mRatio, CacheCreation1hRatio: publication.CacheCreation1hRatio,
		ImageRatio: publication.ImageRatio, AudioRatio: publication.AudioRatio,
		AudioCompletionRatio:   publication.AudioCompletionRatio,
		BillingDimensions:      append([]string(nil), publication.BillingDimensions...),
		SaleUSD:                copyZTAPIStringMap(publication.SaleUSD),
		OfficialUSD:            copyZTAPIStringMap(publication.OfficialUSD),
		TokenOfficialRules:     cloneZTAPIPublicTokenPriceRules(publication.TokenOfficialRules),
		MediaOfficialUSD:       copyZTAPINestedStringMap(publication.MediaOfficialUSD),
		TokenPriceRulesJSON:    publication.TokenPriceRulesJSON,
		MediaPriceContractJSON: publication.MediaPriceContractJSON,
		ImageSaleContractJSON:  publication.ImageSaleContractJSON,
		InputPriceDisplay:      publication.InputPriceDisplay, OutputPriceDisplay: publication.OutputPriceDisplay,
		ImageProtocolContract: cloneZTAPIImageProtocolContract(publication.ImageProtocolContract),
		VideoProtocolContract: cloneZTAPIVideoProtocolContract(publication.VideoProtocolContract),
	}
}

func cloneZTAPIImageProtocolContract(contract *types.ZTAPIImageProtocolContract) *types.ZTAPIImageProtocolContract {
	if contract == nil {
		return nil
	}
	cloned := contract.Clone()
	return &cloned
}

func cloneZTAPIVideoProtocolContract(contract *types.ZTAPIVideoProtocolContract) *types.ZTAPIVideoProtocolContract {
	if contract == nil {
		return nil
	}
	cloned := contract.Clone()
	return &cloned
}

func listCachedZTAPIRuntimePublications() ([]ZTAPIRuntimePublication, error) {
	if err := ensureZTAPIAliasCache(); err != nil {
		return nil, err
	}
	ztapiAliasCache.RLock()
	result := make([]ZTAPIRuntimePublication, 0, len(ztapiAliasCache.aliases))
	for _, publication := range ztapiAliasCache.aliases {
		result = append(result, runtimePublicationFromCache(publication))
	}
	ztapiAliasCache.RUnlock()
	sort.Slice(result, func(i, j int) bool {
		if result[i].ProviderFamily == result[j].ProviderFamily {
			return result[i].PublicName < result[j].PublicName
		}
		return result[i].ProviderFamily < result[j].ProviderFamily
	})
	return result, nil
}

// ListZTAPIActiveRuntimePublications returns defensive copies of the immutable
// publication snapshots for trusted server-side consumers. Callers must not
// serialize SourceModel or AllowedChannelIDs into user-facing responses.
func ListZTAPIActiveRuntimePublications() ([]ZTAPIRuntimePublication, error) {
	return listCachedZTAPIRuntimePublications()
}

func buildZTAPIPublicCatalog(publications []ZTAPIRuntimePublication) []ZTAPIPublicCatalogItem {
	items := make([]ZTAPIPublicCatalogItem, 0, len(publications))
	for _, publication := range publications {
		item := ZTAPIPublicCatalogItem{
			SupportsVision:         publication.Modality == ZTAPIModalityText && (common.ZTAPIRC70SupportsVision(publication.PublicName, publication.SourceModel) || (publication.QianxingCostSourceID > 0 && types.QianxingGeminiBinding(publication.SourceModel, publication.PublicName, publication.AllowedChannelIDs))),
			Modality:               publication.Modality,
			ModelName:              publication.PublicName,
			ProviderFamily:         publication.ProviderFamily,
			ProviderName:           ztapiProviderName(publication.ProviderFamily),
			Protocol:               publication.Protocol,
			EnableGroups:           append([]string(nil), publication.Groups...),
			SupportedEndpointTypes: ztapiEndpointTypesForModality(publication.Protocol, publication.SourceModel, publication.Modality),
			InputPricePerMillion:   publication.InputPriceDisplay,
			OutputPricePerMillion:  publication.OutputPriceDisplay,
			BillingDimensions:      append([]string(nil), publication.BillingDimensions...),
			SaleUSD:                copyZTAPIStringMap(publication.SaleUSD),
			OfficialUSD:            copyZTAPIStringMap(publication.OfficialUSD),
			BillingRule:            ztapiBillingRule(publication.BillingDimensions),
			PricingVersion:         fmt.Sprintf("ztapi-snapshot-%d", publication.SnapshotID),
		}
		if publication.PricePolicy == NanoPolicy {
			specs, specsOK := NanoSpecsFromSaleMap(publication.SaleUSD)
			if !specsOK || !NanoAvailable(DB, publication.PublicName) {
				continue
			}
			item.BillingRule = "multi_dimension"
			item.BillingUnit = "usd_per_image"
			item.BillingDimensions = []string{}
			item.SaleUSD = map[string]string{}
			item.PricingRules = buildNanoPublicPricingRules(specs, item.BillingUnit)
			sizes := make([]string, 0, len(specs))
			seenSize := map[string]bool{}
			qualities := make([]string, 0, 2)
			seenQuality := map[string]bool{}
			renderOpts := make([]ZTAPIPublicImageRenderOption, 0, len(specs))
			var allowedReqs []types.ZTAPIImageSaleAllowedRequest
			supportsEdits := false
			asymmetricOps := false
			for _, sp := range specs {
				if !seenSize[sp.Size] {
					seenSize[sp.Size] = true
					sizes = append(sizes, sp.Size)
				}
				if !seenQuality[sp.Quality] {
					seenQuality[sp.Quality] = true
					qualities = append(qualities, sp.Quality)
				}
				renderOpts = append(renderOpts, ZTAPIPublicImageRenderOption{
					AspectRatio: sp.AspectRatio,
					Resolution:  sp.Resolution,
					Size:        sp.Size,
					Quality:     sp.Quality,
				})
				if sp.AllowEdit {
					supportsEdits = true
				}
				if !sp.AllowGeneration || !sp.AllowEdit {
					asymmetricOps = true
				}
				if sp.AllowGeneration {
					allowedReqs = append(allowedReqs, types.ZTAPIImageSaleAllowedRequest{
						Operation: "generation", Size: sp.Size, Quality: sp.Quality, Resolution: sp.Resolution,
					})
				}
				if sp.AllowEdit {
					allowedReqs = append(allowedReqs, types.ZTAPIImageSaleAllowedRequest{
						Operation: "edit", Size: sp.Size, Quality: sp.Quality, Resolution: sp.Resolution,
					})
				}
			}
			var edit *ZTAPIPublicImageEditInput
			maxFiles := 0
			var maxBytes, maxTotalBytes int64
			var mimeTypes []string
			if supportsEdits {
				edit = &ZTAPIPublicImageEditInput{MaxFiles: 1, MaxBytes: 3 << 20, MaxTotalBytes: 3 << 20, MimeTypes: []string{"image/jpeg", "image/png"}}
				maxFiles, maxBytes, maxTotalBytes, mimeTypes = edit.MaxFiles, edit.MaxBytes, edit.MaxTotalBytes, edit.MimeTypes
			}
			var exposedAllowed []types.ZTAPIImageSaleAllowedRequest
			if asymmetricOps {
				exposedAllowed = allowedReqs
			}
			caps := &ZTAPIPublicImageCapabilities{
				Sizes: sizes, Qualities: qualities, RenderOptions: renderOpts, ResponseFormats: []string{"b64_json"},
				MinCount: 1, MaxCount: 1, SupportsEdits: supportsEdits, EditInput: edit,
				MaxInputFiles: maxFiles, MaxInputBytes: maxBytes, MaxTotalInputBytes: maxTotalBytes, AllowedMimeTypes: mimeTypes,
				AllowedRequests: exposedAllowed,
			}
			item.ImageCapabilities = caps
			item.SupportedOptions = &ZTAPIPublicSupportedOptions{
				Sizes: caps.Sizes, Qualities: caps.Qualities, RenderOptions: caps.RenderOptions, ResponseFormats: caps.ResponseFormats,
				MinCount: 1, MaxCount: 1, SupportsEdits: supportsEdits, EditInput: edit,
				MaxInputFiles: maxFiles, MaxInputBytes: maxBytes, MaxTotalInputBytes: maxTotalBytes, AllowedMimeTypes: mimeTypes,
				AllowedRequests: exposedAllowed,
			}
			applyZTAPIS89OfficialReference(publication.SourceModel, &item)
			items = append(items, item)
			continue
		}
		if ztapiPublicTokenQuotaGuardEligible(publication) {
			item.OrderRounding = types.ZTAPIOrderRoundingTokenQuotaGuardV1
		}
		if publication.TokenPriceRulesJSON != "" {
			freeGLMCache := publication.PricePolicy == string(ZTAPIPricePolicyXcloud20261128) && publication.SourceModel == "glm-5.2" &&
				publication.Protocol == ZTAPIProtocolOpenAICompatible && len(publication.AllowedChannelIDs) == 1 && publication.AllowedChannelIDs[0] == 8
			rules, err := ztapiPublicTokenPriceRulesWithFreeGLMCache(publication.TokenPriceRulesJSON, publication.BillingDimensions, freeGLMCache)
			if err != nil {
				continue
			}
			item.TokenPriceRules = rules
			if len(publication.TokenOfficialRules) == len(item.TokenPriceRules) {
				for index := range item.TokenPriceRules {
					item.TokenPriceRules[index].OfficialUSD = copyZTAPIStringMap(publication.TokenOfficialRules[index].OfficialUSD)
				}
			} else if publication.PricePolicy != string(ZTAPIPricePolicyYunxinBTier20261210) {
				if verified := ztapiPublicVerifiedOfficialTokenPrices(publication.SourceModel, item.TokenPriceRules); len(verified) > 0 {
					item.TokenPriceRules = verified
				}
			}
			item.InputPricePerMillion = ""
			item.OutputPricePerMillion = ""
			item.SaleUSD = map[string]string{}
			item.OfficialUSD = map[string]string{}
		}
		if publication.Modality == ZTAPIModalityImage || publication.Modality == ZTAPIModalityVideo {
			item.SupportedOptions, item.PricingRules, item.BillingUnit = ztapiPublicMediaMetadata(publication)
			if item.SupportedOptions == nil || len(item.PricingRules) == 0 || item.BillingUnit == "" {
				continue
			}
			item.InputPricePerMillion = ""
			item.OutputPricePerMillion = ""
			item.BillingDimensions = []string{}
			item.SaleUSD = map[string]string{}
			item.OfficialUSD = map[string]string{}
			item.BillingRule = "multi_dimension"
		}
		if publication.ImageSaleContractJSON != "" {
			if !applyZTAPIPublicImageSale(publication, &item) {
				continue
			}
		} else {
			applyZTAPIOfficialComparison20261107(publication.SourceModel, &item)
			applyZTAPIVerifiedOfficialReferenceFallback(publication.SourceModel, &item)
			applyZTAPIS89OfficialReference(publication.SourceModel, &item)
		}
		items = append(items, item)
	}
	return items
}

func GetZTAPIRuntimePublication(publicName string) (*ZTAPIRuntimePublication, error) {
	if err := ensureZTAPIAliasCache(); err != nil {
		return nil, err
	}
	publicName = strings.TrimSpace(publicName)
	if NanoSKU(publicName) && !NanoAvailable(DB, publicName) {
		return nil, gorm.ErrRecordNotFound
	}
	ztapiAliasCache.RLock()
	publication, ok := ztapiAliasCache.aliases[publicName]
	ztapiAliasCache.RUnlock()
	if ok {
		runtime := runtimePublicationFromCache(publication)
		return &runtime, nil
	}
	return nil, gorm.ErrRecordNotFound
}

func FilterZTAPIPublicCatalogByGroups(items []ZTAPIPublicCatalogItem, groups []string) []ZTAPIPublicCatalogItem {
	groups = normalizeZTAPIGroups(groups)
	result := make([]ZTAPIPublicCatalogItem, 0, len(items))
	for _, item := range items {
		for _, group := range groups {
			if ztapiGroupAllowed(item.EnableGroups, group) {
				result = append(result, item)
				break
			}
		}
	}
	return result
}

func ZTAPIPublicCatalogNames(items []ZTAPIPublicCatalogItem) []string {
	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, item.ModelName)
	}
	return names
}
