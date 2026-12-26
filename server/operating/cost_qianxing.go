package operating

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
)

func quotedQianxingTextCost(s model.ZTAPIRequestSettlement, source *model.ZTAPIModelPriceSource, frozen frozenPricing) quote {
	if s.Status != model.ZTAPISettlementSettled || frozen.Modality != "text" || source.Currency != "CNY" ||
		source.PricePolicy != types.ZTAPIQianxingCostPolicy20261215 || source.MediaPriceContractJSON != "" {
		return quote{}
	}
	fx := parsePositive(source.PlatformCNYPerUnit)
	if !fx.Equal(decimal.RequireFromString("6.63")) {
		return quote{}
	}
	codex := types.IsZTAPIQianxingCodexModel(frozen.SourceModel)
	claude := types.IsZTAPIQianxingClaudeModel(frozen.SourceModel)
	if !(codex && source.SpendTier == "codex" || claude && source.SpendTier == "claude-max") {
		return quote{}
	}
	groupRate := decimal.RequireFromString("0.20")
	if claude {
		groupRate = decimal.RequireFromString("1.40")
	}
	keys := []string{"input_tokens", "output_tokens", "cache_read"}
	rates := map[string]string{
		"input_tokens": source.InputPerMillion, "output_tokens": source.OutputPerMillion, "cache_read": source.CacheReadPerMillion,
	}
	if claude {
		keys = append(keys, "cache_write_5m", "cache_write_1h")
		rates["cache_write_5m"], rates["cache_write_1h"] = source.CacheWrite5mPerMillion, source.CacheWrite1hPerMillion
	}
	allowed := make(map[string]bool, len(keys))
	for _, k := range keys {
		allowed[k] = true
	}
	var dims []model.ZTAPISupplierRefundDimension
	if json.Unmarshal([]byte(s.ChargeDimensionsJSON), &dims) != nil || len(dims) == 0 || len(dims) > len(keys) {
		return quote{}
	}
	units := make(map[string]int64, len(dims))
	var totalInput, totalOutput int64
	for _, d := range dims {
		n, err := strconv.ParseInt(d.Units, 10, 64)
		if err != nil || n <= 0 || n > 1_000_000_000 || d.Units != strconv.FormatInt(n, 10) ||
			!allowed[d.Dimension] || units[d.Dimension] != 0 {
			return quote{}
		}
		units[d.Dimension] = n
		if d.Dimension == "output_tokens" {
			totalOutput += n
		} else {
			totalInput += n
		}
	}
	if codex {
		// GPT has no verified nonzero write bucket on the default route. Do not
		// guess a TTL from the retail aggregate or use the highest tier as exact.
		prices, tier, err := relaycommon.SelectZTAPIFrozenTokenTier(&relaycommon.ZTAPIPublicationSnapshot{
			BillingDimensions: keys, TokenPriceRulesJSON: source.TokenPriceRulesJSON,
		}, &dto.Usage{PromptTokens: int(totalInput), CompletionTokens: int(totalOutput)})
		if err != nil || tier == "" {
			return quote{}
		}
		rates = prices.SaleUSD
	} else if source.TokenPriceRulesJSON != "" {
		return quote{}
	}
	var exprCost float64
	for _, k := range keys {
		// The source rates are already multiplied by the frozen group rate.
		rate := parsePositive(rates[k])
		if !rate.IsPositive() {
			return quote{}
		}
		base, _ := rate.DivRound(groupRate, 12).Float64()
		exprCost += float64(units[k]) * base
	}
	// Match the supplier expression engine: convert to quota, apply group,
	// then round. Decimal-only arithmetic can differ by 1 quota at a half.
	group, _ := groupRate.Float64()
	rounded := math.Round(exprCost / 1_000_000 * 500_000 * group)
	if rounded < 0 || rounded >= math.MaxInt64 || math.IsNaN(rounded) {
		return quote{}
	}
	panelQuota := decimal.NewFromInt(int64(rounded))
	if strings.Contains(s.UsageJSON, model.ZTAPIUnsolicitedSearch) {
		var record struct {
			Proof model.ZTAPIUnsolicitedSearchProof `json:"unsolicited_upstream_web_search"`
		}
		if !claude || json.Unmarshal([]byte(s.UsageJSON), &record) != nil {
			return quote{}
		}
		units["web_search"] = record.Proof.Count
		if !model.ZTAPIQianxingSearchCostForOperating(source.SourceModel, units, record.Proof, s.ChargedQuota) {
			return quote{}
		}
		panelQuota = decimal.NewFromInt(record.Proof.Quota)
	}
	return quote{present: true, value: panelQuota.DivRound(decimal.NewFromInt(500000).Mul(fx), 18)}
}
