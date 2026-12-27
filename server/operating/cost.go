package operating

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
)

// A channel's protocol family is unrelated to the company supplying it.
func operatingSupplier(baseURL string) string {
	switch strings.TrimRight(strings.TrimSpace(baseURL), "/") {
	case "https://ai.yunxinapi.com/hub":
		return "Yunxin"
	case "https://www.xcloudtoken.com":
		return "Xcloud"
	case "https://fast.qianxing.pro", "https://qianxing.pro":
		return "Qianxing"
	default:
		return ""
	}
}

type frozenPricing struct {
	PriceSourceID        int64
	XcloudCostSourceID   int64 `json:"xcloud_cost_source_id"`
	QianxingCostSourceID int64 `json:"qianxing_cost_source_id"`
	SourceModel          string
	Modality             string
	AllowedChannelIDs    []int
}

func quotedCost(s model.ZTAPIRequestSettlement, p *model.ZTAPIModelPriceSource, provider string, fxFactor *decimal.Decimal, channel int) quote {
	var frozen frozenPricing
	if p == nil || common.UnmarshalJsonStr(s.PriceSnapshotJSON, &frozen) != nil || frozen.SourceModel != p.SourceModel {
		return quote{}
	}
	selected, ok := frozen.routeCostSource(provider, channel)
	if !ok || selected != p.ID {
		return quote{}
	}
	if provider == "Qianxing" {
		return quotedQianxingTextCost(s, p, frozen)
	}
	if frozen.Modality == "image" {
		return quotedYunxinImageCost(s, p, frozen, provider, channel)
	}
	if frozen.Modality != "text" || p.MediaPriceContractJSON != "" {
		return quote{}
	}
	if frozen.XcloudCostSourceID != 0 && provider == "Xcloud" {
		group, _ := model.ZTAPIXcloudChannelGroup20261128(channel)
		if p.SpendTier != group || p.PricePolicy != string(model.ZTAPIPricePolicyXcloud20261128) {
			return quote{}
		}
	}
	var rules []json.RawMessage
	if p.TokenPriceRulesJSON != "" && json.Unmarshal([]byte(p.TokenPriceRulesJSON), &rules) != nil {
		return quote{}
	}
	var dims []struct {
		Dimension string `json:"dimension"`
		Units     string `json:"units"`
	}
	if json.Unmarshal([]byte(s.ChargeDimensionsJSON), &dims) != nil || len(dims) == 0 || len(dims) > 32 {
		return quote{}
	}
	if provider == "Yunxin" && channel == 2 && strings.Contains(s.UsageJSON, `"yunxin_included_write"`) {
		units := make(map[string]int64, len(dims))
		for _, d := range dims {
			n, err := strconv.ParseInt(d.Units, 10, 64)
			if err != nil || n <= 0 || n > 1_000_000_000 || units[d.Dimension] != 0 {
				return quote{}
			}
			units[d.Dimension] = n
		}
		value, valid := model.ReadZTAPIYunxinIncludedQuote(*p, s.PriceSnapshotJSON, s.UsageJSON, units)
		return quote{value: value, present: valid}
	}
	var scale decimal.Decimal
	switch {
	case p.Currency == "CNY" && provider == "Yunxin":
		base := p.PlatformCNYPerUnit
		if !parsePositive(base).IsPositive() {
			base = p.CNYPerUSD
		}
		n := parsePositive(base)
		if !n.IsPositive() {
			return quote{}
		}
		scale = decimal.NewFromInt(1).DivRound(n, 18)
	case p.Currency == "USD" && provider == "Xcloud":
		// Cash-rate policies already include the supplier funding coefficient.
		if model.IsZTAPIXcloud20261128Policy(p.PricePolicy) || p.PricePolicy == string(model.ZTAPIPricePolicyXcloud20261114) {
			scale = decimal.NewFromInt(1)
		} else if p.PricePolicy == string(model.ZTAPIPricePolicyXcloudGLM53) && fxFactor != nil {
			scale = *fxFactor
		} else {
			return quote{}
		}
	default:
		return quote{}
	}
	prices := map[string]string{
		"input_tokens": p.InputPerMillion, "output_tokens": p.OutputPerMillion,
		"cache_read": p.CacheReadPerMillion, "cache_write": p.CacheWritePerMillion,
		"cache_write_5m": p.CacheWrite5mPerMillion, "cache_write_1h": p.CacheWrite1hPerMillion,
	}
	seen := make(map[string]bool, len(dims))
	sum := decimal.Zero
	for _, d := range dims {
		n, err := decimal.NewFromString(d.Units)
		if err != nil || n.IsNegative() || n.Exponent() != 0 || n.GreaterThan(decimal.NewFromInt(1_000_000_000)) || seen[d.Dimension] {
			return quote{}
		}
		seen[d.Dimension] = true
		if n.IsZero() {
			continue
		}
		unit := parsePositive(prices[d.Dimension])
		if !unit.IsPositive() {
			return quote{}
		}
		sum = sum.Add(unit.Mul(n))
	}
	return quote{value: sum.Mul(scale).Shift(-6), upper: len(rules) > 1, present: true}
}

func quotedYunxinImageCost(s model.ZTAPIRequestSettlement, p *model.ZTAPIModelPriceSource, frozen frozenPricing, provider string, channel int) quote {
	const policy = string(model.ZTAPIPricePolicyYunxinImage20261211)
	if provider != "Yunxin" || channel != 2 || s.Status != model.ZTAPISettlementSettled ||
		types.ZTAPIYunxinImagePhysicalModel20261211(p.SourceModel) == "" || p.Currency != "CNY" || p.PricePolicy != policy ||
		frozen.XcloudCostSourceID != 0 || len(frozen.AllowedChannelIDs) != 1 || frozen.AllowedChannelIDs[0] != channel {
		return quote{}
	}
	var media struct {
		PricePolicy            string
		MediaPriceContractJSON string
	}
	if common.UnmarshalJsonStr(s.PriceSnapshotJSON, &media) != nil || media.PricePolicy != policy {
		return quote{}
	}
	contract, err := types.ParseZTAPIMediaPriceContract(p.MediaPriceContractJSON)
	if err != nil || contract.Modality != "image" || len(contract.Rules) != 5 || contract.Rules[0].Conditions["token_bucket"] == "" {
		return quote{}
	}
	rules := make(map[string]types.ZTAPIMediaPriceRule, len(contract.Rules))
	for _, rule := range contract.Rules {
		if rule.BillingUnit != types.ZTAPIMediaBillingUnitUSDPerMillionTokens || rule.Conditions["token_bucket"] != rule.ID ||
			len(rule.CostUSD) != 1 || !parsePositive(rule.CostUSD[rule.ID]).IsPositive() {
			return quote{}
		}
		rules[rule.ID] = rule
	}
	if media.MediaPriceContractJSON != "" && media.MediaPriceContractJSON != p.MediaPriceContractJSON {
		matrix, err := types.ParseZTAPIMediaPriceContract(media.MediaPriceContractJSON)
		if err != nil || matrix.Modality != contract.Modality || len(matrix.Rules) != len(rules) {
			return quote{}
		}
		// A frozen runtime sale multiplier can differ without changing bucket costs.
		for _, rule := range matrix.Rules {
			if matrix.Version == 2 {
				// The runtime profit publication preserves the original cost,
				// conditions and source cells; only retail is replaced.
				rule.SaleUSD = rules[rule.ID].SaleUSD
			}
			if !reflect.DeepEqual(rule, rules[rule.ID]) {
				return quote{}
			}
		}
	}

	var dims []model.ZTAPISupplierRefundDimension
	if common.UnmarshalJsonStr(s.ChargeDimensionsJSON, &dims) != nil || len(dims) == 0 || len(dims) > len(rules) {
		return quote{}
	}
	seen := make(map[string]bool, len(dims))
	sum := decimal.Zero
	for _, d := range dims {
		// The settlement stores the bucket, not its rule ID. This matrix binds them 1:1.
		price := parsePositive(rules[d.Dimension].CostUSD[d.Dimension])
		units, err := strconv.ParseInt(d.Units, 10, 64)
		if !price.IsPositive() || err != nil || units <= 0 || d.Units != strconv.FormatInt(units, 10) || seen[d.Dimension] {
			return quote{}
		}
		seen[d.Dimension] = true
		sum = sum.Add(price.Mul(decimal.NewFromInt(units)))
	}
	// This is a bound quote in platform U, not an independently observed debit.
	// A legacy row without its frozen matrix still carries only a ceiling.
	return quote{value: sum.Shift(-6), upper: media.MediaPriceContractJSON == "", present: true}
}

func (f frozenPricing) routeCostSource(provider string, channel int) (int64, bool) {
	if provider == "Qianxing" || f.QianxingCostSourceID != 0 {
		return f.QianxingCostSourceID, provider == "Qianxing" && f.QianxingCostSourceID > 0 &&
			f.PriceSourceID > 0 && f.QianxingCostSourceID != f.PriceSourceID && f.XcloudCostSourceID == 0 &&
			channel > 0 && len(f.AllowedChannelIDs) == 1 && channel == f.AllowedChannelIDs[0]
	}
	if f.XcloudCostSourceID == 0 {
		return f.PriceSourceID, f.PriceSourceID > 0
	}
	primary := model.ZTAPIStabilityPrimary20261211(f.SourceModel)
	if primary == 0 || !model.ZTAPIUsesXcloudAlternateCost(f.SourceModel, f.AllowedChannelIDs) || f.XcloudCostSourceID == f.PriceSourceID {
		return 0, false
	}
	switch {
	case channel == 2 && provider == "Yunxin" && len(f.AllowedChannelIDs) == 2:
		return f.PriceSourceID, f.PriceSourceID > 0
	case channel == primary && provider == "Xcloud":
		return f.XcloudCostSourceID, f.XcloudCostSourceID > 0
	default:
		return 0, false
	}
}

func parsePositive(s string) decimal.Decimal {
	if len(s) > 24 {
		return decimal.Zero
	}
	v, err := decimal.NewFromString(s)
	if err != nil || !v.IsPositive() || v.Exponent() < -12 || v.Exponent() > 9 {
		return decimal.Zero
	}
	return v
}
