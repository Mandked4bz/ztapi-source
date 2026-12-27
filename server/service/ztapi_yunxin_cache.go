package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"github.com/tidwall/sjson"
	"strings"
)

// Re-check the immutable source from the reservation, not today's catalog.
// The charge has already been rounded to wallet quota, including any residual.
func yunxinK3OmittedWriteProfitable(s *relaycommon.ZTAPIPublicationSnapshot, channel int, check relaycommon.ZTAPIUsageDimensionResult, quota int, observed map[string]int64) bool {
	if s == nil || channel != 2 || s.SourceModel != "kimi-k3" || s.PublicName != "zt-kimi-k3" || s.Modality != "text" ||
		len(s.AllowedChannelIDs) != 1 || s.AllowedChannelIDs[0] != 2 || s.XcloudCostSourceID != 0 || s.QianxingCostSourceID != 0 ||
		s.PriceSourceID <= 0 || s.PriceSourceVersion != 6 || s.PricePolicy != string(model.ZTAPIPricePolicyYunxinBTier20261210) ||
		quota <= 0 || common.QuotaPerUnit != 500000 || check.Pending || check.UsageMissing || model.DB == nil {
		return false
	}
	var src model.ZTAPIModelPriceSource
	if model.DB.Where("id = ? AND version = ?", s.PriceSourceID, s.PriceSourceVersion).Take(&src).Error != nil ||
		src.SourceModel != s.SourceModel || src.ModelConfigID != s.PublicationID || src.PricePolicy != s.PricePolicy ||
		src.TokenPriceRulesJSON != s.TokenPriceRulesJSON || model.ValidateZTAPIModelPriceSource(&src) != nil {
		return false
	}
	var ch model.Channel
	if model.DB.Select("id", "base_url", "ztapi_managed").Where("id = ?", channel).Take(&ch).Error != nil ||
		!ch.ZTAPIManaged || model.ValidateZTAPIYunxinBTierRoute20261210(src.SourceModel, channel, ch.GetBaseURL(), "kimi-k3-prime") != nil {
		return false
	}
	return yunxinK3CostGate(src, check, quota, observed)
}

func yunxinK3CostGate(src model.ZTAPIModelPriceSource, check relaycommon.ZTAPIUsageDimensionResult, quota int, observed map[string]int64) bool {
	fx, err := decimal.NewFromString(src.PlatformCNYPerUnit)
	if err != nil || !fx.IsPositive() || src.Currency != "CNY" {
		return false
	}
	prices := map[string]string{"input_tokens": src.InputPerMillion, "output_tokens": src.OutputPerMillion, "cache_read": src.CacheReadPerMillion}
	remaining := map[string]int64{"input_tokens": observed["input"] - observed["cache_read"], "output_tokens": observed["output"], "cache_read": observed["cache_read"]}
	cny := decimal.Zero
	for _, d := range check.Dimensions {
		rate, e := decimal.NewFromString(prices[d.Dimension])
		if e != nil || !rate.IsPositive() || d.Unit != "token" || d.Quantity <= 0 || remaining[d.Dimension] != d.Quantity {
			return false
		}
		cny = cny.Add(rate.Mul(decimal.NewFromInt(d.Quantity)))
		delete(remaining, d.Dimension)
	}
	for _, v := range remaining {
		if v != 0 {
			return false
		}
	}
	// Compare in CNY by cross-multiplying the quota and per-million scales.
	// Use the smaller of the frozen retail and the actual rounded wallet charge.
	var rules []struct {
		Sale map[string]string `json:"sale"`
	}
	if common.UnmarshalJsonStr(src.TokenPriceRulesJSON, &rules) != nil || len(rules) != 1 {
		return false
	}
	retail := decimal.Zero
	for _, d := range check.Dimensions {
		rate, e := decimal.NewFromString(rules[0].Sale[d.Dimension])
		if e != nil || !rate.IsPositive() {
			return false
		}
		retail = retail.Add(rate.Mul(decimal.NewFromInt(d.Quantity)))
	}
	scale := decimal.NewFromInt(500000)
	sale := decimal.Min(retail.Mul(scale), decimal.NewFromInt(int64(quota)).Shift(6)).Mul(fx)
	cost := cny.Mul(scale)
	_, pass := model.ZTAPIProfitPercent(cost, sale, fx)
	return cost.IsPositive() && sale.GreaterThan(cost) && pass
}

// Never apply a general write multiplier to input-inclusive telemetry. Bind
// the quote to the exact reservation, approved source and rounded wallet debit.
func yunxinIncludedCost(s *relaycommon.ZTAPIPublicationSnapshot, channel int, check relaycommon.ZTAPIUsageDimensionResult, quota int, observed map[string]int64, tier string, selected *relaycommon.ZTAPIPublicationSnapshot) *model.ZTAPIYunxinIncludedCost {
	if s == nil || selected == nil || channel != 2 || len(s.AllowedChannelIDs) != 1 || s.AllowedChannelIDs[0] != 2 ||
		s.PriceSourceID <= 0 || s.PriceSourceVersion == 0 || s.QianxingCostSourceID != 0 || s.XcloudCostSourceID != 0 ||
		s.Modality != "text" || s.PublicName != "zt-"+s.SourceModel || quota <= 0 || common.QuotaPerUnit != 500000 || check.Pending || check.UsageMissing || model.DB == nil {
		return nil
	}
	var ch model.Channel
	if model.DB.Select("id", "base_url", "ztapi_managed").Where("id = ?", channel).Take(&ch).Error != nil || !ch.ZTAPIManaged || strings.TrimRight(ch.GetBaseURL(), "/") != "https://ai.yunxinapi.com/hub" {
		return nil
	}
	var src model.ZTAPIModelPriceSource
	if model.DB.Where("id = ? AND version = ?", s.PriceSourceID, s.PriceSourceVersion).Take(&src).Error != nil ||
		src.SourceModel != s.SourceModel || src.ModelConfigID != s.PublicationID || src.PricePolicy != s.PricePolicy ||
		src.TokenPriceRulesJSON != s.TokenPriceRulesJSON || model.ValidateZTAPIModelPriceSource(&src) != nil {
		return nil
	}
	physical, _ := types.ZTAPIYunxinAutoCacheRoute(s.SourceModel)
	if src.PricePolicy == string(model.ZTAPIPricePolicyYunxinBTier20261210) {
		if model.ValidateZTAPIYunxinBTierRoute20261210(src.SourceModel, channel, ch.GetBaseURL(), physical) != nil {
			return nil
		}
	} else if model.ValidateZTAPIPriceReductionSource20261107(model.DB, &src) != nil || model.ValidateZTAPIPriceReductionRoute20261107(&src, s.PublicName, s.AllowedChannelIDs) != nil {
		return nil
	}
	units := map[string]int64{}
	retail := decimal.Zero
	for _, d := range check.Dimensions {
		rate, e := decimal.NewFromString(selected.SaleUSD[d.Dimension])
		if e != nil || !rate.IsPositive() || d.Unit != "token" || d.Quantity <= 0 || units[d.Dimension] != 0 {
			return nil
		}
		units[d.Dimension] = d.Quantity
		retail = retail.Add(rate.Mul(decimal.NewFromInt(d.Quantity)))
	}
	if units["input_tokens"] != observed["input"]-observed["cache_read"] || units["cache_read"] != observed["cache_read"] || units["output_tokens"] != observed["output"] {
		return nil
	}
	quote, ok := model.ZTAPIYunxinIncludedQuote(&src, tier, observed["yunxin_auto_write"], units)
	if !ok {
		return nil
	}
	fx := decimal.RequireFromString(src.PlatformCNYPerUnit)
	sale := decimal.Min(retail.Shift(-6), decimal.NewFromInt(int64(quota)).Mul(decimal.New(2, -6))).Mul(fx)
	cost := decimal.RequireFromString(quote.CostCNY)
	if _, pass := model.ZTAPIProfitPercent(cost, sale, fx); !pass || !cost.IsPositive() || !sale.GreaterThan(cost) {
		return nil
	}
	return &quote
}

func attachYunxinIncludedCost(raw []byte, cost *model.ZTAPIYunxinIncludedCost) ([]byte, error) {
	return sjson.SetBytes(raw, "yunxin_included_write", cost)
}
