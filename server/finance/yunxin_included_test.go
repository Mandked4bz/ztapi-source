package finance

import (
	"encoding/json"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestYunxinCacheReadFrozenEstimate(t *testing.T) {
	src, err := model.BuildZTAPIYunxinBTierPriceSource20261210("kimi-k3.1-pro", 161, 1)
	require.NoError(t, err)
	src.ID, src.Version = 1929, 1
	snap, err := json.Marshal(map[string]any{"Modality": "text", "SourceModel": src.SourceModel, "PublicName": "zt-" + src.SourceModel, "PricePolicy": src.PricePolicy, "PublicationID": src.ModelConfigID, "PriceSourceID": src.ID, "PriceSourceVersion": src.Version, "TokenPriceRulesJSON": src.TokenPriceRulesJSON, "AllowedChannelIDs": []int{2}})
	require.NoError(t, err)
	const dims = `[{"dimension":"input_tokens","units":"3255"},{"dimension":"output_tokens","units":"102"}]`
	const proof = `{"yunxin_included_write":{"source_id":1929,"config_id":161,"tier":"tier_0","included_tokens":3072,"cost_cny":"0.03595323"}}`

	s := fixture()
	s.Channels = []Channel{{ID: 2, Name: "Yunxin", BaseURL: yunxinPoolURL}}
	s.Attempts[0].ChannelID = 2
	s.Settlements[0].CreatedAt = s.Attempts[0].CreatedAt
	src.CreatedAt = s.Settlements[0].CreatedAt.Unix()
	s.XcloudPriceSources = []model.ZTAPIModelPriceSource{src}
	s.Settlements[0].PublicModel = "zt-kimi-k3.1-pro"
	s.Settlements[0].PriceSnapshotJSON = string(snap)
	s.Settlements[0].ChargeDimensionsJSON = dims
	s.Settlements[0].UsageJSON = proof
	r := calculate(t, s, facts()[:1])
	require.Nil(t, r.ActualCost)
	require.Len(t, r.Estimates, 1)
	require.True(t, r.Estimates[0].Complete)
	require.True(t, r.Estimates[0].IsEstimate)
	require.Equal(t, fixed(decimal.RequireFromString("0.005422809954751")), r.Estimates[0].CostUSDT)
}
