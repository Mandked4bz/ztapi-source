package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestZTAPIYunxinKimiK3CacheV6AndHistoricalV5(t *testing.T) {
	old, err := BuildZTAPIYunxinBTierPriceSource20261210("kimi-k3", 32, 1)
	require.NoError(t, err)
	old.ID, old.Version = 1928, 5
	next, err := BuildZTAPIYunxinKimiK3CacheSource20261219(1)
	require.NoError(t, err)
	next.ID = 98765
	oldPreview, err := BuildZTAPIModelPricePreview(&old)
	require.NoError(t, err)
	newPreview, err := BuildZTAPIModelPricePreview(&next)
	require.NoError(t, err)
	require.Equal(t, []string{"cache_read", "input_tokens", "output_tokens"}, oldPreview.BillingDimensions)
	require.Equal(t, []string{"cache_read", "cache_write_1h", "cache_write_5m", "input_tokens", "output_tokens"}, newPreview.BillingDimensions)
	require.Equal(t, map[string]string{"cache_read": "0.2745098039", "cache_write_1h": "5.4901960784", "cache_write_5m": "2.7450980392", "input_tokens": "2.7450980392", "output_tokens": "13.7254901961"}, newPreview.SaleUSD)
	require.Equal(t, "14.6000000000", next.CacheWrite5mPerMillion)
	require.Equal(t, "29.2000000000", next.CacheWrite1hPerMillion)
	for _, dim := range oldPreview.BillingDimensions {
		require.Equal(t, oldPreview.SaleUSD[dim], newPreview.SaleUSD[dim])
		require.Equal(t, oldPreview.CostUSD[dim], newPreview.CostUSD[dim])
	}
	for _, src := range []ZTAPIModelPriceSource{old, next} {
		preview, err := BuildZTAPIModelPricePreview(&src)
		require.NoError(t, err)
		require.NoError(t, ztapiPreviewKeepsMinimumMargin(preview))
		cfg := ZTAPIModelConfig{ID: 32, SourceModel: "kimi-k3"}
		_, err = applyZTAPIDefaultPricingRatios(&cfg)
		require.NoError(t, err)
		require.NoError(t, applyZTAPICommercialPreview(&cfg, preview))
		snapshot := ZTAPIModelPublicationSnapshot{
			ModelConfigID: 32, SourceModel: "kimi-k3", PublicName: "zt-kimi-k3",
			ProviderFamily: ZTAPIProviderMoonshot, Protocol: ZTAPIProtocolOpenAICompatible,
			AllowedChannelIDs: "[2]", PriceSourceID: src.ID, PricePolicy: src.PricePolicy,
			SaleMultiplier: src.SaleMultiplier, TokenPriceRulesJSON: src.TokenPriceRulesJSON,
			InputPricePerMillion: cfg.InputPricePerMillion, OutputPricePerMillion: cfg.OutputPricePerMillion,
			CacheReadRatio: cfg.CacheReadRatio, CacheCreationRatio: cfg.CacheCreationRatio,
			CacheCreation5mRatio: cfg.CacheCreation5mRatio, CacheCreation1hRatio: cfg.CacheCreation1hRatio,
		}
		require.NoError(t, ztapiValidateYunxinBTierSnapshot20261210(&src, &snapshot))
	}
	tampered := next
	tampered.CacheWrite1hPerMillion = "0"
	require.Error(t, ValidateZTAPIModelPriceSource(&tampered))
	tampered = next
	tampered.Version = 5
	require.Error(t, ValidateZTAPIModelPriceSource(&tampered))
	tampered = old
	tampered.Version = 6
	require.Error(t, ValidateZTAPIModelPriceSource(&tampered))
}
