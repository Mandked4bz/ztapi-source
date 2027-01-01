package service

import (
	"bytes"
	"encoding/json"
	"github.com/QuantumNous/new-api/types"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/shopspring/decimal"
)

const ZTAPIWorkbenchMaxWire = model.ZTAPIWorkbenchMaxWire
const workbenchInputQuotePadding = 256

type workbenchResponsesBody struct {
	Model          string          `json:"model"`
	Input          json.RawMessage `json:"input"`
	Instructions   string          `json:"instructions"`
	Stream         bool            `json:"stream"`
	Store          *bool           `json:"store"`
	Output         int             `json:"max_output_tokens"`
	Tools          json.RawMessage `json:"tools"`
	ToolChoice     string          `json:"tool_choice"`
	Parallel       *bool           `json:"parallel_tool_calls"`
	CacheKey       string          `json:"prompt_cache_key"`
	Reasoning      json.RawMessage `json:"reasoning"`
	ServiceTier    json.RawMessage `json:"service_tier"`
	CacheRetention json.RawMessage `json:"prompt_cache_retention"`
	CacheOptions   json.RawMessage `json:"prompt_cache_options"`
}

// ZTAPIWorkbenchWireRejection only carries fixed diagnostic labels.
// Never populate it with decoder messages, arbitrary keys, or input values.
type ZTAPIWorkbenchWireRejection struct {
	field string
	code  string
}

func (e *ZTAPIWorkbenchWireRejection) Error() string { return model.ErrZTAPISettlementInvalid.Error() }
func (e *ZTAPIWorkbenchWireRejection) Unwrap() error { return model.ErrZTAPISettlementInvalid }
func (e *ZTAPIWorkbenchWireRejection) Details() (field, code string) {
	return e.field, e.code
}

func rejectWorkbenchWire(field, code string) *ZTAPIWorkbenchWireRejection {
	return &ZTAPIWorkbenchWireRejection{field: field, code: code}
}

func decodeWorkbenchWire(data []byte, dst any) bool {
	return common.RejectDuplicateJsonObjectMembers(bytes.NewReader(data)) == nil && common.DecodeJsonStrict(bytes.NewReader(data), dst) == nil
}

func workbenchText(raw json.RawMessage, parts bool) bool {
	return workbenchTextWithCache(raw, parts, false)
}

func workbenchTextWithCache(raw json.RawMessage, parts, cache bool) bool {
	var text string
	if len(raw) > 0 && raw[0] == '"' && common.Unmarshal(raw, &text) == nil {
		return true
	}
	var content []struct {
		Type  string          `json:"type"`
		Text  *string         `json:"text"`
		Cache json.RawMessage `json:"cache_control"`
	}
	if !parts || !decodeWorkbenchWire(raw, &content) || len(content) == 0 {
		return false
	}
	for _, part := range content {
		if (part.Type != "input_text" && part.Type != "output_text" && part.Type != "text") || part.Text == nil {
			return false
		}
		if len(part.Cache) > 0 {
			var control workbenchMessagesCache
			if !cache || part.Type != "text" || !decodeWorkbenchWire(part.Cache, &control) || !control.valid() {
				return false
			}
		}
	}
	return true
}

func ZTAPIWorkbenchWireOutput(data []byte, expectedModel string) (int, error) {
	output, _, err := workbenchResponsesWire(data, expectedModel, false, nil)
	return output, err
}

func workbenchResponsesWire(data []byte, expectedModel string, deepSeek bool, generation *workbenchGenerationWire) (int, json.RawMessage, error) {
	if len(data) > ZTAPIWorkbenchMaxWire {
		return 0, nil, rejectWorkbenchWire("wire", "too_large")
	}
	var hasReasoning bool
	var replay *bool
	if deepSeek {
		replay = &hasReasoning
	}
	projected, err := (*workbenchImageTotals)(nil).project(data, false, replay, generation)
	if err != nil {
		return 0, nil, err
	}
	if hasReasoning && !utf8.Valid(data) {
		return 0, nil, rejectWorkbenchWire("wire", "invalid_json")
	}
	body, decodeErr := workbenchResponsesOutput(projected, expectedModel, hasReasoning, generation)
	if decodeErr != nil || !hasReasoning {
		return body.Output, nil, decodeErr
	}
	return body.Output, body.Input, nil
}

func workbenchResponsesOutput(data []byte, expectedModel string, deepSeek bool, generation *workbenchGenerationWire) (workbenchResponsesBody, error) {
	var body workbenchResponsesBody
	switch {
	case !decodeWorkbenchWire(data, &body):
		return workbenchResponsesBody{}, rejectWorkbenchWire("wire", "invalid_json")
	case body.Model != expectedModel:
		return workbenchResponsesBody{}, rejectWorkbenchWire("model", "model_mismatch")
	case !body.Stream:
		return workbenchResponsesBody{}, rejectWorkbenchWire("stream", "invalid_value")
	case body.Store == nil || *body.Store:
		return workbenchResponsesBody{}, rejectWorkbenchWire("store", "invalid_value")
	case body.Output < 1 || body.Output > model.ZTAPIWorkbenchMaxOutput:
		return workbenchResponsesBody{}, rejectWorkbenchWire("max_output_tokens", "out_of_range")
	case !generation.reasoning(body.Reasoning):
		return workbenchResponsesBody{}, rejectWorkbenchWire("reasoning", "invalid_control")
	case !body.validQianxingControls(generation):
		return workbenchResponsesBody{}, rejectWorkbenchWire("supplier_controls", "invalid_control")
	case len(body.CacheKey) > 128:
		return workbenchResponsesBody{}, rejectWorkbenchWire("prompt_cache_key", "too_large")
	case !workbenchToolChoice(body.ToolChoice):
		return workbenchResponsesBody{}, rejectWorkbenchWire("tool_choice", "invalid_value")
	case !workbenchToolDeclarations(body.Tools, true):
		return workbenchResponsesBody{}, rejectWorkbenchWire("tools", "invalid_declaration")
	case !workbenchToolHistory(body.Input, true, false, deepSeek):
		return workbenchResponsesBody{}, rejectWorkbenchWire("input", "invalid_history")
	}
	return body, nil
}

func (body workbenchResponsesBody) validQianxingControls(generation *workbenchGenerationWire) bool {
	if body.ServiceTier == nil && body.CacheRetention == nil && body.CacheOptions == nil {
		return true
	}
	if !generation.allowQianxingControls() {
		return false
	}
	if body.ServiceTier != nil {
		switch workbenchImageString(body.ServiceTier) {
		case "auto", "default", "fast", "flex", "priority", "ultrafast":
		default:
			return false
		}
	}
	if body.CacheRetention != nil {
		switch workbenchImageString(body.CacheRetention) {
		case "in_memory", "12h", "24h":
		default:
			return false
		}
	}
	if body.CacheOptions != nil {
		options := workbenchImageObject(body.CacheOptions, "ttl")
		switch workbenchImageString(options["ttl"]) {
		case "30m", "12h":
		default:
			return false
		}
	}
	return true
}

// ZTAPIWorkbenchQuote covers the bounded text wire, at the highest applicable
// input/cache rate and output rate. Unknown billing dimensions fail closed.
func ZTAPIWorkbenchQuote(snapshot *relaycommon.ZTAPIPublicationSnapshot, outboundBytes, maxOutput int) (int64, error) {
	return workbenchQuote(snapshot, outboundBytes, maxOutput, 0)
}

func workbenchQuote(snapshot *relaycommon.ZTAPIPublicationSnapshot, nonImageBytes, maxOutput, imageInputTokens int) (int64, error) {
	if snapshot == nil || snapshot.Modality != model.ZTAPIModalityText || snapshot.PriceSourceID <= 0 || len(snapshot.AllowedChannelIDs) == 0 ||
		nonImageBytes < 1 || nonImageBytes > ZTAPIWorkbenchMaxWire || maxOutput < 1 || maxOutput > model.ZTAPIWorkbenchMaxOutput ||
		common.QuotaPerUnit <= 0 || math.IsNaN(common.QuotaPerUnit) || math.IsInf(common.QuotaPerUnit, 0) {
		return 0, model.ErrZTAPISettlementInvalid
	}
	// Reserve the hidden reasoning floor without rewriting the hashed wire or client's cap.
	if snapshot.QianxingCostSourceID > 0 && types.QianxingGeminiBinding(snapshot.SourceModel, snapshot.PublicName, snapshot.AllowedChannelIDs) {
		maxOutput = max(maxOutput, model.ZTAPIReasoningOutputFloor)
	}
	if imageInputTokens > 0 && !workbenchImageTokenPricing(snapshot) {
		return 0, model.ErrZTAPISettlementInvalid
	}
	inputCount := int64(max(nonImageBytes+workbenchInputQuotePadding, common.PreConsumedQuota)) + int64(imageInputTokens)
	if snapshot.PricePolicy == string(model.ZTAPIPricePolicyTokenQuotaGuardV1) {
		if len(snapshot.AllowedChannelIDs) != 1 {
			return 0, model.ErrZTAPISettlementInvalid
		}
		units := make(map[string]int64, len(snapshot.BillingDimensions))
		for _, bucket := range snapshot.BillingDimensions {
			units[bucket] = 0
		}
		units[model.ZTAPIBillingDimensionOutputTokens] = int64(maxOutput)
		var hold int64
		// The guard is the maximum of linear nonnegative charges. The largest
		// allocation for the total input occurs entirely inside one input bucket.
		for _, bucket := range snapshot.BillingDimensions {
			if bucket == model.ZTAPIBillingDimensionOutputTokens {
				continue
			}
			units[bucket] = inputCount
			base, final, err := model.ZTAPIFrozenGuardQuote(snapshot, snapshot.AllowedChannelIDs[0], units)
			if err != nil {
				return 0, err
			}
			hold = max(hold, base, final)
			units[bucket] = 0
		}
		if hold < 1 {
			return 0, model.ErrZTAPISettlementInvalid
		}
		return hold, nil
	}
	priceMaps := []map[string]string{snapshot.SaleUSD}
	if raw := strings.TrimSpace(snapshot.TokenPriceRulesJSON); raw != "" {
		var rules []struct {
			Conditions    []string          `json:"conditions"`
			Sale          map[string]string `json:"sale"`
			RetailBasisID int64             `json:"retail_basis_id,omitempty"`
		}
		if !decodeWorkbenchWire([]byte(raw), &rules) || len(rules) == 0 || len(rules) > 128 {
			return 0, model.ErrZTAPISettlementInvalid
		}
		for _, rule := range rules {
			if rule.RetailBasisID < 0 {
				return 0, model.ErrZTAPISettlementInvalid
			}
			priceMaps = append(priceMaps, rule.Sale)
		}
	}
	var input, output decimal.Decimal
	for _, prices := range priceMaps {
		in, out, err := workbenchMaxTokenRates(prices)
		if err != nil {
			return 0, err
		}
		if imageInputTokens > 0 {
			baseInput, err := decimal.NewFromString(prices[model.ZTAPIBillingDimensionInputTokens])
			if err != nil || !baseInput.IsPositive() {
				return 0, model.ErrZTAPISettlementInvalid
			}
			for dim := range prices {
				if !slices.Contains(snapshot.BillingDimensions, dim) {
					return 0, model.ErrZTAPISettlementInvalid
				}
			}
		}
		input, output = decimal.Max(input, in), decimal.Max(output, out)
	}
	inputTokens := decimal.NewFromInt(inputCount)
	scaled := input.Mul(inputTokens).Add(decimal.Max(input, output).Mul(decimal.NewFromInt(int64(maxOutput)))).
		Mul(decimal.NewFromFloat(common.QuotaPerUnit))
	quota := scaled.Shift(-6).Ceil()
	if imageInputTokens == 0 {
		quota = scaled.Div(decimal.NewFromInt(1000000)).Ceil()
	}
	if !quota.IsPositive() || quota.GreaterThan(decimal.NewFromInt(math.MaxInt32)) {
		return 0, model.ErrZTAPIWorkbenchBudget
	}
	return quota.IntPart(), nil
}

// ZTAPIWorkbenchImagePricingEligible checks the frozen price shape, not model
// image capability, the upstream meter, or whether a particular quote fits.
func ZTAPIWorkbenchImagePricingEligible(snapshot *relaycommon.ZTAPIPublicationSnapshot) bool {
	_, err := workbenchQuote(snapshot, 1, 1, 1)
	return err == nil
}

func workbenchImageTokenPricing(snapshot *relaycommon.ZTAPIPublicationSnapshot) bool {
	// This quote only supports vision usage included in ordinary input/cache
	// tokens. An input-image capability is not an image-generation contract.
	if snapshot.PriceSourceVersion == 0 || !slices.Contains(snapshot.BillingDimensions, model.ZTAPIBillingDimensionInputTokens) ||
		!slices.Contains(snapshot.BillingDimensions, model.ZTAPIBillingDimensionOutputTokens) ||
		snapshot.MediaPriceContractJSON != "" || snapshot.ImageSaleContractJSON != "" ||
		snapshot.ImageProtocolContract != nil || snapshot.VideoProtocolContract != nil ||
		(snapshot.ImageRatio != 0 && snapshot.ImageRatio != 1) {
		return false
	}
	guardV1 := snapshot.PricePolicy == string(model.ZTAPIPricePolicyTokenQuotaGuardV1) && len(snapshot.AllowedChannelIDs) == 1
	for _, dim := range snapshot.BillingDimensions {
		switch dim {
		case model.ZTAPIBillingDimensionInputTokens, model.ZTAPIBillingDimensionOutputTokens,
			model.ZTAPIBillingDimensionCacheRead, model.ZTAPIBillingDimensionCacheWrite,
			model.ZTAPIBillingDimensionCacheWrite5m, model.ZTAPIBillingDimensionCacheWrite1h:
			if !guardV1 {
				if _, ok := snapshot.SaleUSD[dim]; !ok {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

func workbenchMaxTokenRates(prices map[string]string) (decimal.Decimal, decimal.Decimal, error) {
	var input, output decimal.Decimal
	for dim, raw := range prices {
		price, err := decimal.NewFromString(raw)
		if err != nil || price.IsNegative() {
			return input, output, model.ErrZTAPISettlementInvalid
		}
		switch dim {
		case model.ZTAPIBillingDimensionInputTokens, model.ZTAPIBillingDimensionCacheRead, model.ZTAPIBillingDimensionCacheWrite,
			model.ZTAPIBillingDimensionCacheWrite5m, model.ZTAPIBillingDimensionCacheWrite1h:
			input = decimal.Max(input, price)
		case model.ZTAPIBillingDimensionOutputTokens:
			output = price
		default:
			return input, output, model.ErrZTAPISettlementInvalid
		}
	}
	if _, ok := prices[model.ZTAPIBillingDimensionInputTokens]; !ok || !input.IsPositive() || !output.IsPositive() {
		return input, output, model.ErrZTAPISettlementInvalid
	}
	return input, output, nil
}
