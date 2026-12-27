package operating

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestYunxinKimiK3OmittedWritesDoNotInventCost(t *testing.T) {
	src, err := model.BuildZTAPIYunxinKimiK3CacheSource20261219(1)
	require.NoError(t, err)
	src.ID = 1986
	for _, tc := range []struct{ dims, expectedU string }{
		{`[{"dimension":"input_tokens","units":"3255"},{"dimension":"output_tokens","units":"128"}]`, "0.008577224736048"},
		{`[{"dimension":"input_tokens","units":"3315"},{"dimension":"output_tokens","units":"771"}]`, "0.015789140271493"},
	} {
		row := model.ZTAPIRequestSettlement{ChargeDimensionsJSON: tc.dims, PriceSnapshotJSON: `{"SourceModel":"kimi-k3","Modality":"text","PriceSourceID":1986,"AllowedChannelIDs":[2]}`}
		quote := quotedCost(row, &src, "Yunxin", nil, 2)
		require.True(t, quote.present)
		require.False(t, quote.upper)
		require.Equal(t, tc.expectedU, quote.value.StringFixed(15))
		require.Greater(t, quote.value.Cmp(decimal.Zero), 0)
	}
}

func TestYunxinCacheOperatingRechecksQuote(t *testing.T) {
	src, err := model.BuildZTAPIYunxinBTierPriceSource20261210("kimi-k3.1-pro", 161, 1)
	require.NoError(t, err)
	src.ID, src.Version = 1929, 1
	snap, err := json.Marshal(map[string]any{"Modality": "text", "SourceModel": src.SourceModel, "PublicName": "zt-" + src.SourceModel, "PricePolicy": src.PricePolicy, "PublicationID": src.ModelConfigID, "PriceSourceID": src.ID, "PriceSourceVersion": src.Version, "TokenPriceRulesJSON": src.TokenPriceRulesJSON, "AllowedChannelIDs": []int{2}})
	require.NoError(t, err)
	const dims = `[{"dimension":"input_tokens","units":"3255"},{"dimension":"output_tokens","units":"102"}]`
	const proof = `{"yunxin_included_write":{"source_id":1929,"config_id":161,"tier":"tier_0","included_tokens":3072,"cost_cny":"0.03595323"}}`

	row := model.ZTAPIRequestSettlement{PriceSnapshotJSON: string(snap), ChargeDimensionsJSON: dims, UsageJSON: proof}
	q := quotedCost(row, &src, "Yunxin", nil, 2)
	require.True(t, q.present)
	require.False(t, q.upper)
	require.Equal(t, "0.005422809954751", q.value.StringFixed(15))
	src.Version++
	require.False(t, quotedCost(row, &src, "Yunxin", nil, 2).present)
}
