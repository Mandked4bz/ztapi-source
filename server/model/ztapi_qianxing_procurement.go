package model

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
)

// Supplier expressions, checked against the 86-row reconciled ledger. Values
// are expressed per million tokens before the effective account multiplier.
type ztapiQianxingBaseRates struct {
	input, output, read, write, longWrite string
}

func ztapiQianxingBaseQuote(source string) []ztapiQianxingBaseRates {
	switch source {
	case "gemini-4-hydrogen", "gemini-helium":
		return []ztapiQianxingBaseRates{{"1.5", "7.5", "0.075", "1.875", ""}}
	case "gemini-4-neon":
		return []ztapiQianxingBaseRates{{"3", "15", "0.15", "3.75", ""}}
	case "gpt-6.2-astra", "gpt-6.3-astra":
		return []ztapiQianxingBaseRates{{"8", "40", "0.4", "10", "20"}, {"16", "60", "0.8", "20", "40"}}
	case "gpt-6.2-sol", "gpt-6.1-sol":
		return []ztapiQianxingBaseRates{{"2", "10", "0.2", "2.5", "5"}, {"4", "20", "0.4", "5", "10"}}
	case "gpt-6-astra":
		return []ztapiQianxingBaseRates{{"10", "50", "1", "12.5", "12.5"}, {"20", "75", "2", "25", "25"}}
	case "gpt-6-sol":
		return []ztapiQianxingBaseRates{{"2", "10", "0.2", "2.5", "2.5"}, {"4", "15", "0.4", "5", "5"}}
	case "gpt-5.6-sol":
		return []ztapiQianxingBaseRates{{"5", "30", "0.5", "6.25", "6.25"}, {"10", "45", "1", "12.5", "12.5"}}
	case "gpt-5.6-terra":
		return []ztapiQianxingBaseRates{{"2", "12", "0.2", "2.5", "2.5"}, {"4", "18", "0.4", "5", "5"}}
	case "claude-opus-5-5", "claude-opus-5-6":
		return []ztapiQianxingBaseRates{{"4", "20", "0.2", "5", "8"}}
	case "claude-opus-5", "claude-opus-4-6", "claude-opus-4-7", "claude-opus-4-8":
		return []ztapiQianxingBaseRates{{"5", "25", "0.5", "6.25", "10"}}
	case "claude-sonnet-5-6":
		return []ztapiQianxingBaseRates{{"2", "10", "0.1", "2.5", "4"}}
	case "claude-sonnet-4-6":
		return []ztapiQianxingBaseRates{{"3", "15", "0.3", "3.75", "6"}}
	case "claude-fable-5":
		return []ztapiQianxingBaseRates{{"10", "50", "1", "12.5", "20"}}
	case "claude-fable-5-1":
		return []ztapiQianxingBaseRates{{"10", "50", "0.25", "12.5", "20"}}
	default:
		return nil
	}
}

var ztapiQianxingCodexConditions = [...]string{"\u8f93\u5165\u957f\u5ea6\u2264272K", "\u8f93\u5165\u957f\u5ea6>272K"}

// BuildZTAPIQianxingProcurementSource builds a cost-only source, not a new
// customer tariff. The unverified GPT write buckets are cost ceilings only.
func BuildZTAPIQianxingProcurementSource(source string, configID, operatorID int, effectiveAt int64, proofSHA256 string) (ZTAPIModelPriceSource, error) {
	quote := ztapiQianxingBaseQuote(source)
	if len(quote) == 0 || configID <= 0 || operatorID <= 0 || effectiveAt <= 0 || !ztapiPriceSourceChecksumPattern.MatchString(proofSHA256) {
		return ZTAPIModelPriceSource{}, errors.New("Qianxing procurement source lacks approved identity or evidence")
	}
	group := "codex"
	ratio := decimal.RequireFromString("0.20")
	if types.IsQianxingGemini(source) {
		group, ratio = types.QianxingGeminiGroup, decimal.RequireFromString("0.80")
	} else if len(quote) == 1 {
		group, ratio = "claude-max", decimal.RequireFromString("1.40")
	}
	price := func(s string) string { return decimal.RequireFromString(s).Mul(ratio).String() }
	top := quote[len(quote)-1]
	out := ZTAPIModelPriceSource{
		ModelConfigID: configID, SourceModel: source, ResourceType: "pool",
		PricePolicy: types.ZTAPIQianxingCostPolicy20261215, SaleMultiplier: "1", SpendTier: group,
		Currency: "CNY", PlatformCNYPerUnit: "6.63", CNYPerUSD: "6.63",
		InputPerMillion: price(top.input), OutputPerMillion: price(top.output), CacheReadPerMillion: price(top.read),
		QuotationEffectiveAt: effectiveAt, SourceDocumentChecksum: proofSHA256, OperatorID: operatorID, Version: 1,
	}
	if group == types.QianxingGeminiGroup {
		out.CacheWritePerMillion = price(top.write)
		out.BillingDimensions = `["input_tokens","output_tokens","cache_read","cache_write"]`
	} else if group == "claude-max" {
		out.CacheWrite5mPerMillion, out.CacheWrite1hPerMillion = price(top.write), price(top.longWrite)
		out.BillingDimensions = `["input_tokens","output_tokens","cache_read","cache_write_5m","cache_write_1h"]`
	} else {
		out.CacheWritePerMillion = price(top.longWrite)
		out.BillingDimensions = `["input_tokens","output_tokens","cache_read"]`
		tiers := make([]ztapiABFrozenSaleRule, len(quote))
		for i, base := range quote {
			tiers[i] = ztapiABFrozenSaleRule{Conditions: []string{ztapiQianxingCodexConditions[i]},
				Sale: map[string]string{"input_tokens": price(base.input), "output_tokens": price(base.output), "cache_read": price(base.read)}}
		}
		raw, err := json.Marshal(tiers)
		if err != nil {
			return ZTAPIModelPriceSource{}, err
		}
		out.TokenPriceRulesJSON = string(raw)
	}
	return out, nil
}

func ztapiQianxingQuoteMatches(actual, expected ZTAPIModelPriceSource) bool {
	if actual.TokenPriceRulesJSON != expected.TokenPriceRulesJSON || actual.BillingDimensions != expected.BillingDimensions ||
		actual.SpendTier != expected.SpendTier || actual.ResourceType != expected.ResourceType {
		return false
	}
	for _, pair := range [][2]string{
		{actual.InputPerMillion, expected.InputPerMillion}, {actual.OutputPerMillion, expected.OutputPerMillion},
		{actual.CacheReadPerMillion, expected.CacheReadPerMillion}, {actual.CacheWritePerMillion, expected.CacheWritePerMillion},
		{actual.CacheWrite5mPerMillion, expected.CacheWrite5mPerMillion}, {actual.CacheWrite1hPerMillion, expected.CacheWrite1hPerMillion},
	} {
		normalized := func(value string) string {
			if strings.TrimSpace(value) == "" {
				return "0"
			}
			return value
		}
		if !ztapiSameDecimal(normalized(pair[0]), normalized(pair[1])) {
			return false
		}
	}
	return true
}
