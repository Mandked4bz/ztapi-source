package operating

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestOperatingSupplierQianxingExactQuotes(t *testing.T) {
	p := &model.ZTAPIModelPriceSource{
		ID: 19, SourceModel: "claude-fable-5-1", SpendTier: "claude-max", Currency: "CNY",
		PricePolicy: types.ZTAPIQianxingCostPolicy20261215, PlatformCNYPerUnit: "6.63",
		InputPerMillion: "14", OutputPerMillion: "70", CacheReadPerMillion: "0.35",
		CacheWrite5mPerMillion: "17.5", CacheWrite1hPerMillion: "28",
	}
	base := model.ZTAPIRequestSettlement{Status: model.ZTAPISettlementSettled,
		PriceSnapshotJSON: `{"PriceSourceID":18,"qianxing_cost_source_id":19,"SourceModel":"claude-fable-5-1","Modality":"text","AllowedChannelIDs":[101]}`}
	for _, tc := range []struct {
		name, dims, wantPanel string
	}{
		{"verified mixed TTL writes", `[{"dimension":"input_tokens","units":"16"},{"dimension":"output_tokens","units":"4"},{"dimension":"cache_write_5m","units":"4397"},{"dimension":"cache_write_1h","units":"11938"}]`, "0.411716"},
		{"verified cache read", `[{"dimension":"input_tokens","units":"16"},{"dimension":"output_tokens","units":"4"},{"dimension":"cache_read","units":"16335"}]`, "0.006222"},
		{"unverified aggregate", `[{"dimension":"cache_write","units":"16335"}]`, ""},
		{"duplicate bucket", `[{"dimension":"input_tokens","units":"16"},{"dimension":"input_tokens","units":"16"}]`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := base
			req.ChargeDimensionsJSON = tc.dims
			q := quotedCost(req, p, "Qianxing", nil, 101)
			require.Equal(t, tc.wantPanel != "", q.present)
			if q.present {
				require.False(t, q.upper)
				require.True(t, q.value.Equal(decimal.RequireFromString(tc.wantPanel).DivRound(decimal.RequireFromString("6.63"), 18)))
			}
			require.False(t, quotedCost(req, p, "Qianxing", nil, 37).present)
			require.False(t, quotedCost(req, p, "Yunxin", nil, 101).present)
		})
	}
}

func TestOperatingSupplierQianxingCodexTierUsesAllInput(t *testing.T) {
	p := &model.ZTAPIModelPriceSource{
		ID: 22, SourceModel: "gpt-6.3-astra", SpendTier: "codex", Currency: "CNY",
		PricePolicy: types.ZTAPIQianxingCostPolicy20261215, PlatformCNYPerUnit: "6.63",
		TokenPriceRulesJSON: `[{"conditions":["输入长度≤272K"],"sale":{"input_tokens":"1.6","output_tokens":"8","cache_read":"0.08"}},{"conditions":["输入长度>272K"],"sale":{"input_tokens":"3.2","output_tokens":"12","cache_read":"0.16"}}]`,
	}
	req := model.ZTAPIRequestSettlement{
		Status:               model.ZTAPISettlementSettled,
		PriceSnapshotJSON:    `{"PriceSourceID":20,"qianxing_cost_source_id":22,"SourceModel":"gpt-6.3-astra","Modality":"text","AllowedChannelIDs":[102]}`,
		ChargeDimensionsJSON: `[{"dimension":"input_tokens","units":"260000"},{"dimension":"output_tokens","units":"200"},{"dimension":"cache_read","units":"12001"}]`,
	}
	q := quotedCost(req, p, "Qianxing", nil, 102)
	require.True(t, q.present)
	require.False(t, q.upper)
	require.True(t, q.value.Equal(decimal.RequireFromString("0.836320").DivRound(decimal.RequireFromString("6.63"), 18)), "%s", q.value)
	req.ChargeDimensionsJSON = `[{"dimension":"input_tokens","units":"5757"},{"dimension":"output_tokens","units":"5"}]`
	q = quotedCost(req, p, "Qianxing", nil, 102)
	require.True(t, q.present)
	require.True(t, q.value.Equal(decimal.RequireFromString("0.009252").DivRound(decimal.RequireFromString("6.63"), 18)), "%s", q.value)
	req.ChargeDimensionsJSON = `[{"dimension":"input_tokens","units":"10"},{"dimension":"cache_write","units":"1"}]`
	require.False(t, quotedCost(req, p, "Qianxing", nil, 102).present)
}

func TestOperatingSupplierQianxingMatchesObservedHalfQuota(t *testing.T) {
	p := &model.ZTAPIModelPriceSource{
		ID: 19, SourceModel: "claude-sonnet-4-6", SpendTier: "claude-max", Currency: "CNY",
		PricePolicy: types.ZTAPIQianxingCostPolicy20261215, PlatformCNYPerUnit: "6.63",
		InputPerMillion: "4.2", OutputPerMillion: "21", CacheReadPerMillion: "0.42",
		CacheWrite5mPerMillion: "5.25", CacheWrite1hPerMillion: "8.4",
	}
	req := model.ZTAPIRequestSettlement{
		Status:               model.ZTAPISettlementSettled,
		PriceSnapshotJSON:    `{"PriceSourceID":18,"qianxing_cost_source_id":19,"SourceModel":"claude-sonnet-4-6","Modality":"text","AllowedChannelIDs":[101]}`,
		ChargeDimensionsJSON: `[{"dimension":"input_tokens","units":"30"},{"dimension":"output_tokens","units":"5"}]`,
	}
	q := quotedCost(req, p, "Qianxing", nil, 101)
	require.True(t, q.present)
	require.True(t, q.value.Equal(decimal.RequireFromString("0.000230").DivRound(decimal.RequireFromString("6.63"), 18)))
	p.SourceModel = "claude-sonnet-5"
	req.PriceSnapshotJSON = `{"PriceSourceID":18,"qianxing_cost_source_id":19,"SourceModel":"claude-sonnet-5","Modality":"text","AllowedChannelIDs":[101]}`
	require.False(t, quotedCost(req, p, "Qianxing", nil, 101).present)
}
