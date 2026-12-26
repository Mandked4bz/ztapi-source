package operating

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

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

func TestOperatingSupplierQianxingUnsolicitedSearchInlineAndReconciled(t *testing.T) {
	db := operatingTestDB(t)
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	t0 := now.Add(-10 * time.Minute)
	origin := "https://fast.qianxing.pro"
	require.NoError(t, db.Create(&model.Channel{Id: 14, Name: "Qianxing Claude Max", BaseURL: &origin, ZTAPIFamily: model.ZTAPIModelFamilyClaude}).Error)
	costSource, err := model.BuildZTAPIQianxingProcurementSource("claude-opus-5-6", 1769, 1, t0.Unix(), strings.Repeat("c", 64))
	require.NoError(t, err)
	costSource.ID = 1992
	require.NoError(t, db.Create(&costSource).Error)

	rawNumeric := []byte(`{"input_tokens":11792,"output_tokens":130,"cache_read_input_tokens":0,"cache_creation_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0}}`)
	outboundBytes := int64(25944)
	meter := &types.ZTAPIMeteringEvidence{
		Version:                   1,
		OutboundBodyBytes:         &outboundBytes,
		Tools:                     41,
		ToolDefinitionBytes:       23973,
		ToolsMissingEstimate:      true,
		QianxingNoToolsWireSHA256: strings.Repeat("b", 64),
		QianxingSearchCalls:       1,
		UsageObservations:         2,
		RawUsage:                  rawNumeric,
		RawUsageSHA256:            fmt.Sprintf("%x", sha256.Sum256(rawNumeric)),
	}
	counts := map[string]int64{"input_tokens": 11792, "output_tokens": 130, "web_search": 1}
	chargedQuota := int64(19410) // (11792*3.12e-6 + 130*15.6e-6)*500000 = 19410 quota (0.038820 U)
	inlineProof, ok := model.BuildZTAPIQianxingInlineSearchProof("claude-opus-5-6", 14, "/v1/messages", meter, counts, chargedQuota, "202612260830110872293888268d9d69jaemOV2")
	require.True(t, ok)
	require.Equal(t, model.ZTAPIUnsolicitedSearchInline, inlineProof.Source)
	require.EqualValues(t, 41838, inlineProof.Quota) // round((11792*4 + 130*20)/1e6*500000*1.4 + 7000) = 34838 + 7000 = 41838
	require.EqualValues(t, 7000, inlineProof.SearchSurchargeQuota)

	usageBytes, err := json.Marshal(map[string]any{
		"prompt_tokens":                   11792,
		"completion_tokens":               130,
		"usage_source":                    "upstream_reported",
		model.ZTAPIUnsolicitedSearch:      inlineProof,
		"ztapi_metering_evidence":         meter,
		"ztapi_billing_dimension_evidence": map[string]any{"version": 1, "managed": true, "pending": false},
	})
	require.NoError(t, err)
	frozen := `{"PriceSourceID":1991,"qianxing_cost_source_id":1992,"SourceModel":"claude-opus-5-6","Modality":"text","AllowedChannelIDs":[14]}`
	dims := `[{"dimension":"input_tokens","units":"11792"},{"dimension":"output_tokens","units":"130"}]`

	// Verify direct quotedCost includes the 7000 supplier quota search surcharge (41838 / (500000 * 6.63)).
	row := model.ZTAPIRequestSettlement{
		Status: model.ZTAPISettlementSettled, ChargedQuota: chargedQuota,
		PriceSnapshotJSON: frozen, ChargeDimensionsJSON: dims, UsageJSON: string(usageBytes),
	}
	q := quotedCost(row, &costSource, "Qianxing", nil, 14)
	require.True(t, q.present)
	expectedCost := decimal.NewFromInt(41838).DivRound(decimal.NewFromInt(500000).Mul(decimal.RequireFromString("6.63")), 18)
	require.True(t, q.value.Equal(expectedCost), "got=%s want=%s", q.value, expectedCost)

	// Tampered quota must fail closed.
	tampered := *inlineProof
	tampered.Quota = 34838
	badBytes, err := json.Marshal(map[string]any{model.ZTAPIUnsolicitedSearch: tampered})
	require.NoError(t, err)
	badRow := row
	badRow.UsageJSON = string(badBytes)
	require.False(t, quotedCost(badRow, &costSource, "Qianxing", nil, 14).present)

	// Verify ReadReport end-to-end projects UsageJSON & ChargedQuota into operating PnL.
	require.NoError(t, db.Create(&model.User{Id: 801, Username: "customer_801", AffCode: "c801", Role: 1, Quota: int(5_000_000 - chargedQuota)}).Error)
	require.NoError(t, db.Create(&[]model.BalanceLedger{
		{ID: 1, UserID: 801, Delta: 5_000_000, BalanceAfter: 5_000_000, SourceType: model.BalanceLedgerSourceAdmin, IdempotencyKey: "paid-801", CreatedAt: t0},
		{ID: 2, UserID: 801, Delta: -302_965, BalanceBefore: 5_000_000, BalanceAfter: 4_697_035, SourceType: model.BalanceLedgerSourceUsageReservation, IdempotencyKey: "hold-801", RequestID: "req-801", CreatedAt: t0},
		{ID: 3, UserID: 801, Delta: 302_965 - chargedQuota, BalanceBefore: 4_697_035, BalanceAfter: 5_000_000 - chargedQuota, SourceType: model.BalanceLedgerSourceUsageSettlement, IdempotencyKey: "settle-801", RequestID: "req-801", CreatedAt: t0},
	}).Error)
	require.NoError(t, db.Create(&model.AdminAdjustmentFunding{LedgerID: 1, FundingClass: model.FundingOfflinePaid}).Error)
	require.NoError(t, db.Create(&model.ZTAPIRequestSettlement{
		ID: 32170, OperationID: "op-801", UserID: 801, RequestID: "req-801", PublicModel: "zt-claude-opus-5.6",
		Status: model.ZTAPISettlementSettled, ReservedQuota: 302_965, ChargedQuota: chargedQuota, FinalAttempt: 1,
		CreatedAt: t0, PriceSnapshotJSON: frozen, ChargeDimensionsJSON: dims, UsageJSON: string(usageBytes),
	}).Error)
	require.NoError(t, db.Create(&model.ZTAPIRequestAttempt{SettlementID: 32170, Attempt: 1, ChannelID: 14, CreatedAt: t0}).Error)

	w, err := NewWindow("all", "", "", now)
	require.NoError(t, err)
	rep, err := ReadReport(context.Background(), db, w)
	require.NoError(t, err)
	require.Equal(t, 1, rep.Totals.QuoteCount)
	require.NotNil(t, rep.Totals.QuotedCostU)
	require.Equal(t, expectedCost.StringFixed(6), rep.Totals.QuotedCostU.StringFixed(6))
}
