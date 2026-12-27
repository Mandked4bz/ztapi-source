package model

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
)

// This is a frozen procurement quote, not a claim of a supplier payment.
// Rebuild it at read time from the tier and the final charged dimensions.
type ZTAPIYunxinIncludedCost struct {
	SourceID int64  `json:"source_id"`
	ConfigID int    `json:"config_id"`
	Tier     string `json:"tier"`
	Included int64  `json:"included_tokens"`
	CostCNY  string `json:"cost_cny"`
}

func ZTAPIYunxinIncludedQuote(src *ZTAPIModelPriceSource, tier string, included int64, units map[string]int64) (ZTAPIYunxinIncludedCost, bool) {
	var zero ZTAPIYunxinIncludedCost
	idx, err := strconv.Atoi(strings.TrimPrefix(tier, "tier_"))
	if err != nil || idx < 0 || tier != "tier_"+strconv.Itoa(idx) || included <= 0 || included > units["input_tokens"] ||
		src == nil || src.ID <= 0 || src.ModelConfigID <= 0 || src.Currency != "CNY" || !ztapiSameDecimal(src.PlatformCNYPerUnit, "6.63") {
		return zero, false
	}
	physical, _ := types.ZTAPIYunxinAutoCacheRoute(src.SourceModel)
	if physical == "" {
		return zero, false
	}
	prices := map[string]string{}
	switch {
	case src.PricePolicy == string(ZTAPIPricePolicyYunxinBTier20261210):
		spec := ztapiYunxinBTierSpecs20261210[src.SourceModel]
		if idx >= len(spec.tiers) || spec.upstreamModel != physical || spec.expectedConfigID > 0 && spec.expectedConfigID != src.ModelConfigID {
			return zero, false
		}
		prices = spec.tiers[idx].costCNY
	case isZTAPIDatedRetailPolicy20261107(src.PricePolicy):
		b, _, _, rows, e := ztapiReductionApproval20261107(src.ModelConfigID)
		if e != nil || b.SourceModel != src.SourceModel {
			return zero, false
		}
		for _, row := range rows {
			if row.Tier != strconv.Itoa(idx+1) {
				continue
			}
			if _, e := ztapiReductionRowCost20261107(row); e != nil || len(row.Channels) != 1 || row.Channels[0] != 2 || !ztapiSameDecimal(row.Platform, src.PlatformCNYPerUnit) {
				return zero, false
			}
			price := decimal.RequireFromString(row.QuoteNative).Mul(decimal.RequireFromString(row.Fraction))
			if row.QuoteCurrency == "USD" {
				price = price.Mul(decimal.RequireFromString(row.Upstream))
			}
			prices[row.Dimension] = price.String()
		}
	default:
		return zero, false
	}
	cny := decimal.Zero
	for key, n := range units {
		if (key != "input_tokens" && key != "cache_read" && key != "output_tokens") || n < 0 {
			return zero, false
		}
		rate, err := decimal.NewFromString(prices[key])
		if err != nil || !rate.IsPositive() {
			return zero, false
		}
		cny = cny.Add(rate.Mul(decimal.NewFromInt(n)))
	}
	return ZTAPIYunxinIncludedCost{SourceID: src.ID, ConfigID: src.ModelConfigID, Tier: tier, Included: included, CostCNY: cny.Shift(-6).String()}, true
}

func ReadZTAPIYunxinIncludedQuote(src ZTAPIModelPriceSource, snapshot, usage string, units map[string]int64) (decimal.Decimal, bool) {
	var frozen struct {
		SourceModel, PublicName, PricePolicy, TokenPriceRulesJSON string
		PublicationID                                             int
		PriceSourceID                                             int64
		PriceSourceVersion                                        uint64
		AllowedChannelIDs                                         []int
	}
	var proof struct {
		Cost ZTAPIYunxinIncludedCost `json:"yunxin_included_write"`
	}
	if common.UnmarshalJsonStr(snapshot, &frozen) != nil || frozen.PriceSourceID != src.ID || src.Version == 0 || frozen.PriceSourceVersion != src.Version ||
		frozen.SourceModel != src.SourceModel || frozen.PublicName != "zt-"+src.SourceModel || frozen.PublicationID != src.ModelConfigID ||
		len(frozen.AllowedChannelIDs) != 1 || frozen.AllowedChannelIDs[0] != 2 ||
		frozen.PricePolicy != src.PricePolicy || frozen.TokenPriceRulesJSON != src.TokenPriceRulesJSON ||
		common.UnmarshalJsonStr(usage, &proof) != nil {
		return decimal.Zero, false
	}
	quote, ok := ZTAPIYunxinIncludedQuote(&src, proof.Cost.Tier, proof.Cost.Included, units)
	if !ok || quote != proof.Cost {
		return decimal.Zero, false
	}
	return decimal.RequireFromString(quote.CostCNY).DivRound(decimal.RequireFromString(src.PlatformCNYPerUnit), 18), true
}
